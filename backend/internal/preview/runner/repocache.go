package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 6 (contracts §3.6): one bare repo per project and repo under
// DataDir/repos. Only new objects travel on a fetch; the task's code
// archive is made with git archive, so everything after it is unchanged.
// The clone token reaches git only through its environment.

const (
	fetchTimeout = 10 * time.Minute // one bare cache git command
	maxGitErr    = 4 << 10
)

var repoRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/[a-z0-9_.-]{1,100}$`)

// repoCache holds the bare repos; at most budget bytes in all, the least
// recently used repo removed above it.
type repoCache struct {
	dir    string
	budget int64

	mu    sync.Mutex
	locks map[string]*sync.Mutex // repo dir → its lock
}

func newRepoCache(dataDir string, budget int64) (*repoCache, error) {
	dir := filepath.Join(dataDir, "repos")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("repo cache: %w", err)
	}
	return &repoCache{dir: dir, budget: budget, locks: map[string]*sync.Mutex{}}, nil
}

// repoDir is <dir>/<project>/<owner>__<name>.git; an error for a project
// or repo that cannot be a path.
func (c *repoCache) repoDir(project, repo string) (string, error) {
	_, name, _ := strings.Cut(repo, "/")
	if !validID(project) || !repoRe.MatchString(repo) || name == "." || name == ".." {
		return "", fmt.Errorf("repo cache: bad project %q or repo %q", project, repo)
	}
	return filepath.Join(c.dir, project, strings.Replace(repo, "/", "__", 1)+".git"), nil
}

func (c *repoCache) lock(dir string) func() {
	c.mu.Lock()
	l := c.locks[dir]
	if l == nil {
		l = &sync.Mutex{}
		c.locks[dir] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// fetch brings ref (a commit or refs/heads/<branch>) into the repo's bare
// cache with tok and returns the commit it names.
func (c *repoCache) fetch(ctx context.Context, tok runnerapi.CloneToken, project, repo, ref string) (string, error) {
	if err := checkCloneToken(tok); err != nil {
		return "", err
	}
	dir, err := c.repoDir(project, repo)
	if err != nil {
		return "", err
	}
	unlock := c.lock(dir)
	defer unlock()
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("repo cache: %w", err)
		}
		if err := c.git(ctx, dir, nil, nil, "init", "--bare", "--quiet"); err != nil {
			_ = os.RemoveAll(dir)
			return "", fmt.Errorf("repo cache: init: %w", err)
		}
	}
	if err := c.git(ctx, dir, &tok, nil, "fetch", "--quiet", "--depth=1", "--no-tags", tok.Remote, ref); err != nil {
		return "", fmt.Errorf("repo cache: fetch: %w", err)
	}
	var out bytes.Buffer
	if err := c.git(ctx, dir, nil, &out, "rev-parse", "--verify", "FETCH_HEAD^{commit}"); err != nil {
		return "", fmt.Errorf("repo cache: %w", err)
	}
	commit := strings.TrimSpace(out.String())
	if !commitRe.MatchString(commit) {
		return "", fmt.Errorf("repo cache: git named %q", commit)
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now) // used now: the last to go
	return commit, nil
}

// archive writes the commit (already fetched) as a gzip tar with one top
// folder, as GitHub's archive has.
func (c *repoCache) archive(ctx context.Context, project, repo, commit string, w io.Writer) error {
	dir, err := c.repoDir(project, repo)
	if err != nil {
		return err
	}
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("repo cache: bad commit %q", commit)
	}
	unlock := c.lock(dir)
	defer unlock()
	_, name, _ := strings.Cut(repo, "/")
	gz := gzip.NewWriter(w)
	if err := c.git(ctx, dir, nil, gz, "archive", "--format=tar", "--prefix="+name+"-"+commit[:7]+"/", commit); err != nil {
		return fmt.Errorf("repo cache: archive: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("repo cache: archive: %w", err)
	}
	return nil
}

// git runs git in dir with a minimal, hardened environment: no system or
// user config (a fresh empty HOME), no prompts, https only, no hooks. The
// token, when given, is only in the environment; errors never carry it.
func (c *repoCache) git(ctx context.Context, dir string, tok *runnerapi.CloneToken, stdout io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	home, err := os.MkdirTemp(filepath.Dir(c.dir), "git-home-")
	if err != nil {
		return fmt.Errorf("git home: %w", err)
	}
	defer os.RemoveAll(home)
	cfg := [][2]string{{"protocol.allow", "never"}, {"protocol.https.allow", "always"}, {"core.hooksPath", os.DevNull}}
	secret := ""
	if tok != nil {
		secret = "Basic " + base64.StdEncoding.EncodeToString([]byte(tok.Username+":"+tok.Token))
		cfg = append(cfg, [2]string{"http.extraHeader", "Authorization: " + secret})
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home,
		"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_COUNT=" + strconv.Itoa(len(cfg))}
	if v := os.Getenv("SYSTEMROOT"); v != "" {
		env = append(env, "SYSTEMROOT="+v) // Windows (tests): git cannot start without it
	}
	for i, kv := range cfg {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = dir, env
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &limitWriter{w: &stderr, n: maxGitErr}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if tok != nil {
			for _, s := range []string{secret, strings.TrimPrefix(secret, "Basic "), tok.Token} {
				msg = strings.ReplaceAll(msg, s, "[redacted]")
			}
		}
		return fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return nil
}

// limitWriter keeps the first n bytes and drops the rest.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

// trim removes the least recently used repos while the cache is above its
// budget; keep is never removed (the one just used).
func (c *repoCache) trim(keep string) {
	type repo struct {
		dir  string
		size int64
		used time.Time
	}
	var all []repo
	var total int64
	projects, _ := os.ReadDir(c.dir)
	for _, p := range projects {
		repos, _ := os.ReadDir(filepath.Join(c.dir, p.Name()))
		for _, d := range repos {
			dir := filepath.Join(c.dir, p.Name(), d.Name())
			fi, err := os.Stat(dir)
			if err != nil {
				continue
			}
			var size int64
			_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					if i, err := e.Info(); err == nil {
						size += i.Size()
					}
				}
				return nil
			})
			all = append(all, repo{dir, size, fi.ModTime()})
			total += size
		}
	}
	slices.SortFunc(all, func(a, b repo) int { return a.used.Compare(b.used) })
	for _, r := range all {
		if total <= c.budget {
			return
		}
		if r.dir == keep {
			continue
		}
		unlock := c.lock(r.dir)
		err := os.RemoveAll(r.dir)
		unlock()
		if err == nil {
			total -= r.size
		}
	}
}

func checkCloneToken(tok runnerapi.CloneToken) error {
	if tok.Token == "" || strings.ContainsAny(tok.Token, " \t\r\n\"\\") || tok.Username == "" || strings.ContainsAny(tok.Username, ":\r\n\"\\") {
		return errors.New("the API sent an unusable clone token")
	}
	u, err := url.Parse(tok.Remote)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || strings.ContainsAny(tok.Remote, " \t\r\n\"") {
		return fmt.Errorf("the API sent a clone URL that is not plain https: %q", tok.Remote)
	}
	return nil
}

// cloneFetch fetches ref of the project's repo into the bare cache with a
// fresh clone token. noApp reports the API's 409 no_app.
func (r *Runner) cloneFetch(ctx context.Context, project, repo, ref string) (commit string, noApp bool, err error) {
	tok, err := r.opt.API.CloneToken(ctx, runnerapi.CloneTokenRequest{Project: project, Repo: repo})
	if err != nil {
		var se *StatusError
		return "", errors.As(err, &se) && se.Code == 409 && se.Reason == "no_app", err
	}
	commit, err = r.repos.fetch(ctx, tok, project, repo, ref)
	if err == nil {
		dir, _ := r.repos.repoDir(project, repo)
		r.repos.trim(dir)
	}
	return commit, false, err
}

// openCode is how the task's code archive is fetched: from the bare repo
// cache when it is on and the task is not a fork PR, else (and on any
// failure there, with an info event) from PathCode.
func (r *Runner) openCode(t task, ts *taskState) func(context.Context, string) (io.ReadCloser, error) {
	return func(ctx context.Context, id string) (io.ReadCloser, error) {
		if r.repos == nil {
			return r.opt.API.Code(ctx, id)
		}
		why := "a fork PR"
		if !t.Fork {
			rc, reason := r.cachedCode(ctx, t)
			if rc != nil {
				return rc, nil
			}
			why = reason
		}
		if err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: ts.state, Detail: ts.detail, Events: []runnerapi.Event{{
			At: time.Now().UTC(), Level: "info", Message: "Code downloaded from GitHub's archive (no repo cache: " + why + ")"}}}); err != nil && ctx.Err() == nil {
			r.log.Warn("report the code source", "task", t.ID, "error", err)
		}
		return r.opt.API.Code(ctx, id)
	}
}

// cachedCode streams the task's commit from the bare cache; nil and the
// reason when it cannot.
func (r *Runner) cachedCode(ctx context.Context, t task) (io.ReadCloser, string) {
	commit, noApp, err := r.cloneFetch(ctx, t.Project, t.Repo, t.Commit)
	switch {
	case noApp:
		return nil, "the workspace has no GitHub App"
	case err != nil:
		r.log.Warn("repo cache fetch", "task", t.ID, "error", err)
		return nil, "the fetch failed"
	case commit != t.Commit:
		r.log.Warn("repo cache fetch named another commit", "task", t.ID, "commit", commit)
		return nil, "the fetch failed"
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(r.repos.archive(ctx, t.Project, t.Repo, t.Commit, pw)) }()
	return pr, ""
}
