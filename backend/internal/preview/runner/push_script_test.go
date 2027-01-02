package runner

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The workspace and push scripts against local repositories with plain
// git (contracts §9): the replay onto a base with an export-ignored file,
// a deterministic re-push, a moved branch, no change, and hooks or an
// fsmonitor in the workspace that never run.

type gitEnv struct {
	t      *testing.T
	dir    string // scratch
	env    []string
	origin string // bare repository
	base   string // its main commit
	ws     string // the agent workspace

	mu      sync.Mutex
	bundle  []byte
	revoked []string
}

func needTools(t *testing.T) {
	for _, tool := range []string{"git", "sh", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
}

func newGitEnv(t *testing.T) *gitEnv {
	needTools(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	g := &gitEnv{t: t, dir: dir, env: append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_DATE=1700000000 +0000", "GIT_COMMITTER_DATE=1700000000 +0000")}
	g.origin = filepath.ToSlash(filepath.Join(dir, "origin.git"))
	g.git("", "init", "-q", "--bare", "-b", "main", g.origin)
	g.git(g.origin, "config", "uploadpack.allowAnySHA1InWant", "true")

	// main: app.txt, and secret.txt that the archive leaves out.
	src := filepath.Join(dir, "src")
	g.git("", "init", "-q", "-b", "main", src)
	g.write(src, "app.txt", "one\n")
	g.write(src, "secret.txt", "kept out of the archive\n")
	g.write(src, ".gitattributes", "secret.txt export-ignore\n")
	g.git(src, "add", "-A")
	g.git(src, "-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "main")
	g.git(src, "push", "-q", g.origin, "main")
	g.base = strings.TrimSpace(g.git(src, "rev-parse", "HEAD"))

	// The workspace is the archive: no secret.txt, no .git.
	g.ws = filepath.Join(dir, "ws")
	g.write(g.ws, "app.txt", "one\n")
	g.write(g.ws, ".gitattributes", "secret.txt export-ignore\n")
	return g
}

func (g *gitEnv) write(dir, name, body string) {
	g.t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gitEnv) git(dir string, args ...string) string {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, g.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// ws runs gitScript in the workspace, as the runner does in the agent
// container.
func (g *gitEnv) ws_(args ...string) (int, string, string) {
	g.t.Helper()
	cmd := exec.Command("sh", append([]string{"-c", gitScript, "shiplog-git", filepath.ToSlash(g.ws)}, args...)...)
	cmd.Env = g.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		g.t.Fatal(err)
	}
	return code, out.String(), errb.String()
}

// save commits the workspace and makes its bundle, as a push does.
func (g *gitEnv) save(pushID string) string {
	g.t.Helper()
	code, out, errs := g.ws_("commit", g.base, "shiplog: work before push "+pushID)
	if code != 0 {
		g.t.Fatalf("commit: %d %s", code, errs)
	}
	rep, err := parseWork([]byte(out), false)
	if err != nil {
		g.t.Fatal(err)
	}
	code, bundle, errs := g.ws_("bundle", g.base)
	if code != 0 {
		g.t.Fatalf("bundle: %d %s", code, errs)
	}
	g.mu.Lock()
	g.bundle = []byte(bundle)
	g.mu.Unlock()
	return rep.Head
}

// push runs the push script with the token only in its environment;
// extra adds variables such as NEW_BRANCH=1.
func (g *gitEnv) push(branch string, extra ...string) (int, string, string) {
	g.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/bundle":
			_, _ = w.Write(g.bundle)
		case r.Method == http.MethodDelete && r.URL.Path == "/revoke":
			g.revoked = append(g.revoked, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cmd := exec.Command("sh", "-c", pushScript)
	cmd.Env = append(slicesClone(g.env), "BUNDLE_URL="+srv.URL+"/bundle", "REMOTE="+g.origin, "BRANCH="+branch,
		"BASE_COMMIT="+g.base, "PUSH_USER=x-access-token", "REVOKE_URL="+srv.URL+"/revoke", "PUSH_TOKEN="+pushToken,
		"TMPDIR="+filepath.ToSlash(g.dir))
	cmd.Env = append(cmd.Env, extra...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		g.t.Fatal(err)
	}
	if strings.Contains(out.String()+errb.String(), pushToken) {
		g.t.Fatalf("the push script printed the token:\n%s\n%s", out.String(), errb.String())
	}
	return code, out.String(), errb.String()
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

func (g *gitEnv) remoteHead(branch string) string {
	g.t.Helper()
	f := strings.Fields(g.git("", "ls-remote", g.origin, "refs/heads/"+branch))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func TestPushScript(t *testing.T) {
	g := newGitEnv(t)
	const branch = "shiplog/1-title"

	if code, _, errs := g.ws_("init", g.base); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	// The agent plants a hook and an fsmonitor, edits and commits by itself.
	marker := filepath.ToSlash(filepath.Join(g.dir, "ran"))
	hook := "#!/bin/sh\necho ran > " + marker + "\n"
	g.write(g.ws, ".git/hooks/pre-commit", hook)
	g.write(g.ws, ".git/hooks/post-commit", hook)
	g.write(g.dir, "monitor.sh", hook)
	g.git(g.ws, "config", "core.fsmonitor", filepath.ToSlash(filepath.Join(g.dir, "monitor.sh")))
	g.write(g.ws, "app.txt", "one\ntwo\n")
	g.git(g.ws, "add", "app.txt")
	g.git(g.ws, "-c", "core.hooksPath=/dev/null", "-c", "user.name=agent", "-c", "user.email=agent@example.com", "commit", "-q", "-m", "agent: two")
	if err := os.Remove(filepath.Join(g.dir, "ran")); err == nil {
		t.Log("the agent's own commit ran its fsmonitor; that is the agent's business")
	}
	g.write(g.ws, "new.txt", "left over\n")

	work := g.save("1")
	if _, err := os.Stat(filepath.Join(g.dir, "ran")); err == nil {
		t.Fatal("a workspace hook or fsmonitor ran in the shiplog commit")
	}

	// First push: replayed onto main, secret.txt kept, the token revoked.
	code, out, errs := g.push(branch, "NEW_BRANCH=1")
	if code != 0 {
		t.Fatalf("push: %d\n%s\n%s", code, out, errs)
	}
	head := g.remoteHead(branch)
	if want := "shiplog-pushed " + head + " " + work; lastLine(out) != want {
		t.Fatalf("last line %q, want %q", lastLine(out), want)
	}
	files := strings.Fields(g.git(g.origin, "ls-tree", "-r", "--name-only", head))
	if strings.Join(files, ",") != ".gitattributes,app.txt,new.txt,secret.txt" {
		t.Fatalf("pushed files %v", files)
	}
	if msgs := g.git(g.origin, "log", "--format=%s|%an", g.base+".."+head); msgs != "shiplog: work before push 1|shiplog\nagent: two|agent\n" {
		t.Fatalf("pushed commits %q", msgs)
	}
	g.mu.Lock()
	revoked := slicesClone(g.revoked)
	g.mu.Unlock()
	if len(revoked) != 1 || revoked[0] != "Bearer "+pushToken {
		t.Fatalf("revoke calls %q", revoked)
	}

	// The same work again, even as a first push whose report was lost: the
	// same commits, nothing to force.
	if code, out, errs := g.push(branch, "NEW_BRANCH=1"); code != 0 || lastLine(out) != "shiplog-pushed "+head+" "+work {
		t.Fatalf("re-push: %d %q %s", code, out, errs)
	}

	// More work: a fast-forward.
	g.write(g.ws, "more.txt", "more\n")
	work2 := g.save("2")
	code, out, errs = g.push(branch)
	head2 := g.remoteHead(branch)
	if code != 0 || head2 == head || lastLine(out) != "shiplog-pushed "+head2+" "+work2 {
		t.Fatalf("second push: %d %q %s", code, out, errs)
	}
	g.git(g.origin, "merge-base", "--is-ancestor", head, head2)

	// Someone else moved the branch: never forced.
	other := filepath.Join(g.dir, "other")
	g.git("", "clone", "-q", "-b", branch, g.origin, other)
	g.write(other, "theirs.txt", "theirs\n")
	g.git(other, "add", "-A")
	g.git(other, "-c", "user.name=them", "-c", "user.email=them@example.com", "commit", "-q", "-m", "theirs")
	g.git(other, "push", "-q", "origin", branch)
	moved := g.remoteHead(branch)
	g.write(g.ws, "after.txt", "after\n")
	g.save("3")
	if code, _, errs := g.push(branch); code != pushExitRejected || !strings.Contains(lastLine(errs), "never force-pushes") {
		t.Fatalf("moved branch: %d %s", code, errs)
	}
	if g.remoteHead(branch) != moved {
		t.Fatal("the moved branch was overwritten")
	}
}

func TestPushScriptEmpty(t *testing.T) {
	g := newGitEnv(t)
	g.save("1")
	code, _, errs := g.push("shiplog/1-empty")
	if code != pushExitEmpty || !strings.HasPrefix(lastLine(errs), "Nothing to push") {
		t.Fatalf("empty: %d %s", code, errs)
	}
	if g.remoteHead("shiplog/1-empty") != "" {
		t.Fatal("an empty push made a branch")
	}
}

// A rewritten history (the tag moved or a new root) is refused.
func TestPushScriptRewritten(t *testing.T) {
	g := newGitEnv(t)
	g.save("1")
	g.write(g.ws, "x.txt", "x\n")
	g.git(g.ws, "add", "-A")
	g.git(g.ws, "-c", "user.name=agent", "-c", "user.email=agent@example.com", "commit", "-q", "-m", "x")
	g.git(g.ws, "tag", "-f", "shiplog-base", "HEAD")
	g.git(g.ws, "checkout", "-q", "--orphan", "fresh")
	g.git(g.ws, "-c", "user.name=agent", "-c", "user.email=agent@example.com", "commit", "-q", "-m", "fresh root")
	g.save("2")
	if code, _, errs := g.push("shiplog/1-x"); code != 1 || !strings.Contains(errs, "rewritten") {
		t.Fatalf("rewritten: %d %s", code, errs)
	}
}

// A workspace that has commits but no shiplog-base tag is refused, not
// taken as the base.
func TestGitScriptForeignRepo(t *testing.T) {
	g := newGitEnv(t)
	g.git(g.ws, "init", "-q", "-b", "main")
	g.git(g.ws, "add", "-A")
	g.git(g.ws, "-c", "user.name=agent", "-c", "user.email=agent@example.com", "commit", "-q", "-m", "own")
	if code, _, errs := g.ws_("commit", g.base, "m"); code != 1 || !strings.Contains(errs, "no shiplog-base tag") {
		t.Fatalf("foreign repo: %d %s", code, errs)
	}
}

// A first push never moves a branch that exists: not the base branch whose
// tip is the base commit (a plain fast-forward otherwise), nor another.
func TestPushScriptNewBranchExists(t *testing.T) {
	g := newGitEnv(t)
	if code, _, errs := g.ws_("init", g.base); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	g.write(g.ws, "app.txt", "one\ntwo\n")
	g.save("1")
	for _, branch := range []string{"main", "other"} {
		if branch == "other" {
			g.git("", "--git-dir="+g.origin, "branch", "other", g.base)
		}
		code, _, errs := g.push(branch, "NEW_BRANCH=1")
		if code != pushExitRejected || !strings.Contains(lastLine(errs), "already exists") {
			t.Fatalf("%s: %d %s", branch, code, errs)
		}
		if g.remoteHead(branch) != g.base {
			t.Fatalf("%s was moved", branch)
		}
	}
	// A new branch is made.
	if code, _, errs := g.push("shiplog/1-new", "NEW_BRANCH=1"); code != 0 {
		t.Fatalf("new branch: %d %s", code, errs)
	}
}
