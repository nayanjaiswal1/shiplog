package runner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const repoTokenVal = "ghs_private-repo-token"

func kitToken(remote string) runnerapi.RepoToken {
	return runnerapi.RepoToken{Repo: "Acme/kit", CloneToken: runnerapi.CloneToken{Token: repoTokenVal, Username: "x-access-token", Remote: remote}}
}

func withPrivateRepo(c *config.Config) {
	withPrepare(c)
	c.Prepare.PrivateRepos = []string{"Acme/kit"}
}

// The base branch's prepare gets the repo tokens in its environment, and a
// result holding one is refused.
func TestPrivateRepos(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrivateRepo)
	api.repoTok = func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(runnerapi.RepoTokens{Tokens: []runnerapi.RepoToken{kitToken("https://github.com/acme/kit.git")}})
	}
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	j := job(t, rt, taskID, "prepare-")
	if j.SecretEnv["KIT"] != secretVal || j.SecretEnv["GIT_CONFIG_COUNT"] != "4" || j.SecretEnv["GOPRIVATE"] != "github.com/Acme/kit" ||
		j.SecretEnv["GIT_CONFIG_KEY_0"] != "http.https://github.com/Acme/kit.extraHeader" {
		t.Fatalf("prepare env %v", j.SecretEnv)
	}
	if strings.Contains(j.Run, repoTokenVal) {
		t.Fatal("token in the command")
	}
	for _, left := range []string{repoTokenVal, basicAuth(kitToken("").CloneToken)} {
		if res := postUpload(t, r, taskID, prepared(t, "x "+left)); res.Code != http.StatusUnprocessableEntity {
			t.Fatalf("upload holding the token: %d", res.Code)
		}
	}
	// Plain settings such as GIT_CONFIG_COUNT=4 are not secrets.
	if res := postUpload(t, r, taskID, prepared(t, "4 github.com/Acme/kit")); res.Code != http.StatusNoContent {
		t.Fatalf("clean upload: %d", res.Code)
	}
	setJob(rt, j.Name, runtime.JobStatus{Failed: true, Message: "fatal: " + repoTokenVal})
	if d := waitState(t, api, taskID, "failed").Detail; strings.Contains(d, repoTokenVal) {
		t.Fatalf("detail not redacted: %q", d)
	}
}

// Another branch's prepare never asks for a token.
func TestPrivateReposBaseBranchOnly(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrivateRepo)
	api.repoTok = func(http.ResponseWriter) { t.Error("token asked for a feature branch") }
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "feature", commit, 2)}})
	if j := job(t, rt, taskID, "prepare-"); len(j.SecretEnv) != 0 {
		t.Fatalf("feature branch env %v", j.SecretEnv)
	}
}

// A refusal fails the task with the API's reason and frees the image lock.
func TestPrivateReposRefused(t *testing.T) {
	r, api, _, _, _ := dataRunner(t, withPrivateRepo)
	api.repoTok = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"install the App"}`))
	}
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	if d := waitState(t, api, taskID, "failed").Detail; !strings.Contains(d, "install the App") {
		t.Fatalf("detail %q", d)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.locks) != 0 {
		t.Fatalf("locks kept: %v", r.locks)
	}
}

// Real git sends the token to its own repo, by either address, and to no
// other repo on the host.
func TestRepoEnvWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	var mu sync.Mutex
	auth := map[string]string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth[strings.TrimSuffix(r.URL.Path, "/info/refs")] = r.Header.Get("Authorization")
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	env, err := repoEnv([]runnerapi.RepoToken{kitToken(srv.URL + "/acme/kit.git")})
	if err != nil {
		t.Fatal(err)
	}
	cmdEnv := append(os.Environ(), "GIT_SSL_NO_VERIFY=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_SSH_COMMAND=false")
	for k, v := range env {
		cmdEnv = append(cmdEnv, k+"="+v)
	}
	want := "Basic " + basicAuth(kitToken("").CloneToken)
	for _, tc := range []struct{ remote, path, auth string }{
		{srv.URL + "/Acme/kit", "/Acme/kit", want},
		{srv.URL + "/Acme/kit.git", "/Acme/kit.git", want},
		{"ssh://git@" + host + "/Acme/kit.git", "/Acme/kit.git", want},
		{srv.URL + "/Acme/kit-other", "/Acme/kit-other", ""},
		{srv.URL + "/other/kit", "/other/kit", ""},
	} {
		mu.Lock()
		clear(auth)
		mu.Unlock()
		cmd := exec.Command("git", "ls-remote", tc.remote)
		cmd.Env = cmdEnv
		out, _ := cmd.CombinedOutput() // always "not found"
		mu.Lock()
		got, asked := auth[tc.path]
		mu.Unlock()
		if !asked || got != tc.auth {
			t.Errorf("%s: asked %v, auth %q, want %q\n%s", tc.remote, asked, got, tc.auth, out)
		}
	}
}
