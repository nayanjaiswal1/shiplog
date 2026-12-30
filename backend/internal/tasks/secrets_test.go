package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider/gitprovidertest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

const secretsConfig = `version: 1
prepare:
  run: go mod download
  secrets: [KIT_TOKEN]
services:
  web:
    run: x
    port: 1
    public: true
    env:
      API: ${secrets.API_KEY}
`

func TestProjectSecretsAPI(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	open := e.create(t, e.owner, e.alice, "")
	closed := e.create(t, e.owner, e.alice, "")
	dbtest.Exec(t, e.pool, `UPDATE tasks SET state = 'closed' WHERE id = $1`, closed)

	if got, err := e.s.ListSecrets(e.ctx, e.owner, e.alice, "app"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list: %#v %v", got, err)
	}
	// Members read the list but cannot change it.
	if err := e.s.PutSecret(e.ctx, e.member, e.bob, "app", "A", "v"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member put: %v", err)
	}
	if err := e.s.DeleteSecret(e.ctx, e.member, e.bob, "app", "A"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member delete: %v", err)
	}
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "zzz", "A", "v"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}

	gen, closedGen := generation(t, e, open), generation(t, e, closed)
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "API_KEY", "first"); err != nil {
		t.Fatal(err)
	}
	afterPut := generation(t, e, open)
	if afterPut <= gen || generation(t, e, closed) != closedGen {
		t.Fatalf("put generations: open %d -> %d, closed %d -> %d", gen, afterPut, closedGen, generation(t, e, closed))
	}
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "API_KEY", "second"); err != nil {
		t.Fatal(err)
	}
	var enc string
	if err := e.pool.QueryRow(e.ctx, `SELECT value_enc FROM project_secrets WHERE name = 'API_KEY'`).Scan(&enc); err != nil ||
		strings.Contains(enc, "second") {
		t.Fatalf("value stored in the clear or missing: %q %v", enc, err)
	}

	// bob is a member but cannot read acme/app on GitHub, so the project is hidden.
	if _, err := e.s.ListSecrets(e.ctx, e.member, e.bob, "app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden project list: %v", err)
	}
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	got, err := e.s.ListSecrets(e.ctx, e.member, e.bob, "app")
	if err != nil || len(got) != 1 || got[0].Name != "API_KEY" || got[0].UpdatedBy == nil || got[0].UpdatedBy.Login != "alice" {
		t.Fatalf("member list: %+v %v", got, err)
	}
	// Another workspace's project of the same slug holds nothing of this one.
	other := workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
	if got, err := e.s.ListSecrets(e.ctx, other, e.carol, "app"); err != nil || len(got) != 0 {
		t.Fatalf("other workspace list: %+v %v", got, err)
	}
	if err := e.s.DeleteSecret(e.ctx, other, e.carol, "app", "API_KEY"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace delete: %v", err)
	}

	// At MaxSecrets a new name is refused; replacing one still works.
	dbtest.Exec(t, e.pool, `INSERT INTO project_secrets (project_id, name, value_enc)
		SELECT project_id, 'S' || n, value_enc FROM project_secrets, generate_series(1, $1 - 1) n WHERE name = 'API_KEY'`,
		runnerapi.MaxSecrets)
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "ONE_MORE", "v"); !errors.Is(err, ErrTooManySecrets) {
		t.Fatalf("over the limit: %v", err)
	}
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "S1", "w"); err != nil {
		t.Fatalf("replace at the limit: %v", err)
	}

	gen = generation(t, e, open)
	if err := e.s.DeleteSecret(e.ctx, e.owner, e.alice, "app", "S1"); err != nil {
		t.Fatal(err)
	}
	if generation(t, e, open) <= gen {
		t.Fatal("delete did not bump the generation")
	}
	if err := e.s.DeleteSecret(e.ctx, e.owner, e.alice, "app", "S1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// approved makes the runner's task report body and an owner approve it.
func (e *env) approved(t *testing.T, c caller, taskID, body string) string {
	t.Helper()
	cfg := config(body)
	if err := e.s.Report(e.ctx, c, taskID, runnerapi.StateReport{State: "needs_approval", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Approve(e.ctx, e.owner, e.alice, "app", cfg.SHA256); err != nil {
		t.Fatal(err)
	}
	return cfg.SHA256
}

func TestRunnerSecrets(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "API_KEY", "api-value"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.PutSecret(e.ctx, e.owner, e.alice, "app", "UNNAMED", "not for runners"); err != nil {
		t.Fatal(err)
	}
	ask := func(c caller, sha string, names ...string) (runnerapi.SecretsResponse, error) {
		return e.s.RunnerSecrets(e.ctx, c, id, runnerapi.SecretsRequest{ConfigSHA256: sha, Names: names})
	}

	// Seen but not approved.
	unapproved := config(secretsConfig)
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "needs_approval", Config: unapproved}); err != nil {
		t.Fatal(err)
	}
	var conflict errConflict
	if _, err := ask(a, unapproved.SHA256, "API_KEY"); !errors.As(err, &conflict) {
		t.Fatalf("unapproved config: %v", err)
	}
	sha := e.approved(t, a, id, secretsConfig)
	if _, err := ask(b, sha, "API_KEY"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner: %v", err)
	}

	var bad errBadReport
	for name, names := range map[string][]string{
		"none":         {},
		"bad name":     {"lower"},
		"twice":        {"API_KEY", "API_KEY"},
		"not in conf":  {"API_KEY", "UNNAMED"},
		"too many":     make([]string, runnerapi.MaxSecrets+1),
		"empty string": {""},
	} {
		if _, err := ask(a, sha, names...); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ask(a, sha, "UNNAMED"); err == nil || !strings.Contains(err.Error(), "UNNAMED") {
		t.Fatalf("name outside the config must be named: %v", err)
	}
	if _, err := ask(a, "XYZ", "API_KEY"); !errors.As(err, &bad) {
		t.Fatalf("bad sha: %v", err)
	}

	got, err := ask(a, sha, "KIT_TOKEN", "API_KEY")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Values) != 1 || got.Values["API_KEY"] != "api-value" || len(got.Missing) != 1 || got.Missing[0] != "KIT_TOKEN" {
		t.Fatalf("values: %+v", got)
	}

	// Another workspace's project with the same slug and approved config
	// does not leak its secrets to this task.
	other := workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
	if err := e.s.PutSecret(e.ctx, other, e.carol, "app", "KIT_TOKEN", "carol's"); err != nil {
		t.Fatal(err)
	}
	if got, err := ask(a, sha, "KIT_TOKEN"); err != nil || len(got.Values) != 0 || len(got.Missing) != 1 {
		t.Fatalf("other workspace's secret: %+v %v", got, err)
	}

	// A deleted task gets nothing.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := ask(a, sha, "API_KEY"); !errors.As(err, &conflict) {
		t.Fatalf("deleted task: %v", err)
	}
}

func TestRunnerRepoTokens(t *testing.T) {
	const yml = "version: 1\nprepare:\n  run: x\n  private_repos: [Acme/Kit]\nservices:\n  web: {run: x, port: 1, public: true}\n"
	e := setup(t)
	a, token := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	ask := func(c caller, sha string) (runnerapi.RepoTokens, error) {
		return e.s.RunnerRepoTokens(e.ctx, c, id, runnerapi.RepoTokensRequest{ConfigSHA256: sha})
	}
	var conflict errConflict
	refused := func(name, want string, err error) {
		t.Helper()
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	unapproved := config(yml)
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "needs_approval", Config: unapproved}); err != nil {
		t.Fatal(err)
	}
	fake := e.withGit(t)
	_, err := ask(a, unapproved.SHA256)
	refused("unapproved", "not approved", err)

	sha := e.approved(t, a, id, yml)
	if _, err := ask(b, sha); !errors.Is(err, ErrNotFound) {
		t.Errorf("other runner: %v", err)
	}
	// The installation is another account's: its own repo named kit must
	// not stand in for acme's.
	dbtest.Exec(t, e.pool, `UPDATE workspaces SET github_account = 'mallory' WHERE id = $1`, e.team)
	_, err = ask(a, sha)
	refused("other account", "cannot read Acme/Kit", err)
	dbtest.Exec(t, e.pool, `UPDATE workspaces SET github_account = 'acme' WHERE id = $1`, e.team)
	_, err = ask(a, sha)
	refused("not in the installation", "cannot read Acme/Kit", err)
	if len(fake.Tokens()) != 0 {
		t.Fatalf("tokens minted: %v", fake.Tokens())
	}

	fake = gitprovidertest.NewFake("acme/kit")
	e.s.opts.Git = func(context.Context, string) (gitprovider.Provider, error) { return fake, nil }
	got, err := ask(a, sha)
	if err != nil || len(got.Tokens) != 1 || got.Tokens[0].Repo != "Acme/Kit" || !strings.HasPrefix(got.Tokens[0].Token, "fake-read-token-") {
		t.Fatalf("tokens: %+v %v", got, err)
	}

	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+strings.Replace(runnerapi.PathRepoTokens, "{id}", id, 1), strings.NewReader(`{"config_sha256":"`+sha+`"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("http: %d", resp.StatusCode)
	}

	dbtest.Exec(t, e.pool, `UPDATE tasks SET pr_fork = true WHERE id = $1`, id)
	_, err = ask(a, sha)
	refused("fork", "fork PR", err)
	dbtest.Exec(t, e.pool, `UPDATE tasks SET pr_fork = false WHERE id = $1`, id)
	e.s.opts.Git = func(context.Context, string) (gitprovider.Provider, error) { return nil, gitprovider.ErrNoApp }
	_, err = ask(a, sha)
	refused("no app", "GitHub App", err)
}

func TestRunnerSecretsNoProject(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	sha := e.approved(t, a, id, secretsConfig)
	dbtest.Exec(t, e.pool, `DELETE FROM projects WHERE workspace_id = $1`, e.team)
	var conflict errConflict
	if _, err := e.s.RunnerSecrets(e.ctx, a, id, runnerapi.SecretsRequest{ConfigSHA256: sha, Names: []string{"API_KEY"}}); !errors.As(err, &conflict) {
		t.Fatalf("task without a project: %v", err)
	}
	task := e.poll(t, a, 1).Tasks[0]
	if task.Project != "" || task.BaseBranch != "" || task.Ref != "main" {
		t.Fatalf("orphaned task in poll: %+v", task)
	}
}

func TestPollFillsRefProjectAndBaseBranch(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	e.create(t, e.owner, e.alice, "")
	var projectID string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM projects WHERE workspace_id = $1`, e.team).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if task := e.poll(t, a, 1).Tasks[0]; task.Ref != "main" || task.Project != projectID || task.BaseBranch != "" {
		t.Fatalf("before sync: %+v", task)
	}
	dbtest.Exec(t, e.pool, `UPDATE repos SET default_branch = 'main' WHERE project_id = $1`, projectID)
	if task := e.poll(t, a, 1).Tasks[0]; task.BaseBranch != "main" {
		t.Fatalf("base branch %q", task.BaseBranch)
	}
}

func TestRunnerSecretsHTTP(t *testing.T) {
	e := setup(t)
	a, token := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	sha := e.approved(t, a, id, secretsConfig)
	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	call := func(body string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+strings.Replace(runnerapi.PathSecrets, "{id}", id, 1), bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if status, body := call(`{"config_sha256":"` + sha + `","names":["API_KEY"],"x":1}`); status != 400 {
		t.Fatalf("unknown field: %d %s", status, body)
	}
	if status, body := call(`{"config_sha256":"` + strings.Repeat("0", 64) + `","names":["API_KEY"]}`); status != 409 {
		t.Fatalf("unapproved: %d %s", status, body)
	}
	status, body := call(`{"config_sha256":"` + sha + `","names":["API_KEY"]}`)
	if status != 200 || !strings.Contains(body, `"values":{}`) || !strings.Contains(body, `"missing":["API_KEY"]`) {
		t.Fatalf("empty answer must not hold nulls: %d %s", status, body)
	}
	var resp runnerapi.SecretsResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
}

func TestSecretValueProblem(t *testing.T) {
	for v, ok := range map[string]bool{
		"x": true, strings.Repeat("a", runnerapi.MaxSecretValue): true, "multi\nline é": true,
		"": false, strings.Repeat("a", runnerapi.MaxSecretValue+1): false, "a\x00b": false, "\xff": false,
	} {
		if (secretValueProblem(v) == "") != ok {
			t.Errorf("secretValueProblem(%.20q) ok = %v", v, !ok)
		}
	}
}
