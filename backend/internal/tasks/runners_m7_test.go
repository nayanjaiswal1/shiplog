package tasks

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

func TestEnsureLocalRunner(t *testing.T) {
	e := setup(t)
	token1, inst1, err := e.s.EnsureLocalRunner(e.ctx, "local")
	if err != nil || !strings.HasPrefix(token1, runnerapi.TokenPrefix) || inst1 == "" {
		t.Fatalf("first: %q %q %v", token1, inst1, err)
	}
	// An install runner an admin made under the same name is not touched.
	dbtest.Exec(t, e.pool, `INSERT INTO runners (workspace_id, name, instance, token_hash, created_by) VALUES (NULL, 'local', 'adm1n', 'h', $1)`, e.alice)
	if _, _, err := e.s.EnsureLocalRunner(e.ctx, ""); err == nil {
		t.Fatal("empty name accepted")
	}
	token2, inst2, err := e.s.EnsureLocalRunner(e.ctx, "local")
	if err != nil || inst2 != inst1 || token2 == token1 {
		t.Fatalf("second: %q %q %v", token2, inst2, err)
	}
	if _, err := e.s.authenticate(e.ctx, token1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old token still works: %v", err)
	}
	c, err := e.s.authenticate(e.ctx, token2)
	if err != nil || c.WorkspaceID != "" || c.Instance != inst1 {
		t.Fatalf("new token: %+v %v", c, err)
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM runners WHERE workspace_id IS NULL AND created_by IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("runners: %d %v", n, err)
	}
	var hash string
	if err := e.pool.QueryRow(e.ctx, `SELECT token_hash FROM runners WHERE instance = 'adm1n'`).Scan(&hash); err != nil || hash != "h" {
		t.Fatalf("admin's runner: %q %v", hash, err)
	}
}

func TestPollStoresChecks(t *testing.T) {
	e := setup(t)
	_, token := e.runner(t, e.owner, "a")
	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	poll := func(checks string) (int, string) {
		body := `{"runner_version":"t","preview_url":"https://{host}.p.example.com","max_tasks":1,"since":0,"checks":` + checks + `}`
		req, _ := http.NewRequest("POST", srv.URL+runnerapi.PathPoll, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(runnerapi.VersionHeader, "1")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	list := func() runnerapi.Checks {
		page, err := e.s.ListRunners(e.ctx, e.owner, e.alice, pagination.Params{Limit: 10})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("list: %+v %v", page, err)
		}
		return page.Items[0].Checks
	}
	if got := list(); got != (runnerapi.Checks{}) {
		t.Fatalf("before any poll: %+v", got)
	}
	if code, body := poll(`{"isolation":{"status":"failed","detail":"pods reach 10.0.0.1"},"data":{"status":"skipped","detail":""}}`); code != 200 {
		t.Fatalf("poll: %d %s", code, body)
	}
	want := runnerapi.Checks{Isolation: runnerapi.CheckResult{Status: "failed", Detail: "pods reach 10.0.0.1"}, Data: runnerapi.CheckResult{Status: "skipped"}}
	if got := list(); got != want {
		t.Fatalf("stored %+v", got)
	}
	for _, bad := range []string{
		`{"isolation":{"status":"great"}}`,
		`{"isolation":{"status":"failed","detail":"` + strings.Repeat("x", runnerapi.MaxCheckDetail+1) + `"}}`,
	} {
		if code, body := poll(bad); code != 400 || !strings.Contains(body, "checks") {
			t.Errorf("%.40s: %d %s", bad, code, body)
		}
	}
	if got := list(); got != want {
		t.Fatalf("a refused poll changed the checks: %+v", got)
	}
}
