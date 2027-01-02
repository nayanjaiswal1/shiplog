package ghsync_test

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

var day = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(d int) string { return day.AddDate(0, 0, d).Format(time.RFC3339) }

// fakeOpts extend fakeGitHub.
type fakeOpts struct {
	v3     *atomic.Bool             // when true, v0.3.0 (day 8, no PRs) is tagged too
	routes func(mux *http.ServeMux) // extra endpoints
}

// fakeGitHub serves one repo, acme/app: v0.1.0 on day 2 and v0.2.0 on day 6.
func fakeGitHub(t *testing.T, calls, instCalls *atomic.Int32, opts fakeOpts) *httptest.Server {
	pr := func(n int, title, body string, merged int, sha string) map[string]any {
		m := map[string]any{"number": n, "title": title, "body": body, "user": map[string]any{"login": "dev"},
			"labels": []any{}, "merge_commit_sha": sha, "html_url": fmt.Sprintf("https://github.com/acme/app/pull/%d", n),
			"updated_at": at(merged), "merged_at": nil}
		if merged > 0 {
			m["merged_at"] = at(merged)
		}
		return m
	}
	files := map[string][]map[string]any{
		"1": {{"filename": "auth/login.go", "status": "added"}},
		"2": {{"filename": "auth/sso.go", "status": "added"}, {"filename": "auth/sso_test.go", "status": "added"}},
		"3": {{"filename": "billing/round.go", "status": "modified"}},
		"4": {{"filename": "web/page.tsx", "status": "modified"}},
	}
	commit := func(sha, msg string, d int) map[string]any {
		return map[string]any{"sha": sha, "commit": map[string]any{"message": msg, "committer": map[string]any{"date": at(d)}}}
	}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"id": 42, "login": "dev"})
	})
	mux.HandleFunc("GET /repos/acme/app", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"full_name": "acme/app", "default_branch": "main"})
	})
	mux.HandleFunc("GET /repos/acme/app/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"pulls-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"pulls-v1"`)
		write(w, []any{
			pr(5, "wip", "", 0, ""), // closed without merging: ignored
			pr(4, "Restyle the page", "", 5, "m4"),
			pr(3, "fix(billing): round totals", "Fixes #10", 4, "m3"),
			pr(2, "feat(auth): single sign-on", "", 3, "m2"),
			pr(1, "feat(auth): login", "", 1, "m1"),
		})
	})
	mux.HandleFunc("GET /repos/acme/app/pulls/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		write(w, files[r.PathValue("n")])
	})
	mux.HandleFunc("GET /repos/acme/app/tags", func(w http.ResponseWriter, r *http.Request) {
		tags := []any{
			map[string]any{"name": "v0.2.0", "commit": map[string]any{"sha": "t2"}},
			map[string]any{"name": "v0.1.0", "commit": map[string]any{"sha": "t1"}},
			map[string]any{"name": "nightly", "commit": map[string]any{"sha": "zz"}},
		}
		if opts.v3 != nil && opts.v3.Load() {
			tags = append([]any{map[string]any{"name": "v0.3.0", "commit": map[string]any{"sha": "t3"}}}, tags...)
		}
		write(w, tags)
	})
	mux.HandleFunc("GET /repos/acme/app/commits/{sha}", func(w http.ResponseWriter, r *http.Request) {
		write(w, commit(r.PathValue("sha"), "release", map[string]int{"t1": 2, "t2": 6, "t3": 8}[r.PathValue("sha")]))
	})
	mux.HandleFunc("GET /repos/acme/app/compare/{spec}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("spec") == "v0.2.0...v0.3.0" {
			write(w, map[string]any{"total_commits": 1, "commits": []any{commit("c7", "docs: typo", 7)}})
			return
		}
		if r.PathValue("spec") != "v0.1.0...v0.2.0" {
			http.NotFound(w, r)
			return
		}
		write(w, map[string]any{"total_commits": 3, "commits": []any{
			commit("m2", "feat(auth): single sign-on (#2)", 3),
			commit("x3", "fix(billing): round totals (#3)", 4), // squash: linked by number
			commit("m4", "Restyle the page", 5),
		}})
	})
	mux.HandleFunc("GET /repos/acme/app/issues", func(w http.ResponseWriter, r *http.Request) {
		write(w, []any{
			map[string]any{"number": 10, "title": "Totals off by a paisa", "state": "open", "labels": []any{},
				"updated_at": at(4), "html_url": "https://github.com/acme/app/issues/10"},
			map[string]any{"number": 3, "title": "pr", "state": "closed", "labels": []any{}, "updated_at": at(4),
				"html_url": "x", "pull_request": map[string]any{"url": "x"}},
		})
	})
	mux.HandleFunc("GET /repos/acme/app/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("head_sha") != "t2" {
			write(w, map[string]any{"workflow_runs": []any{}})
			return
		}
		write(w, map[string]any{"workflow_runs": []any{map[string]any{
			"id": 7, "name": "CI", "head_sha": "t2", "status": "completed", "conclusion": "failure",
			"html_url": "https://github.com/acme/app/actions/runs/7", "created_at": at(6)}}})
	})
	if opts.routes != nil {
		opts.routes(mux)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch auth := r.Header.Get("Authorization"); {
		case strings.HasPrefix(r.URL.Path, "/app/installations/9/access_tokens") && strings.HasPrefix(auth, "Bearer ey"):
			write(w, map[string]any{"token": "inst-token", "expires_at": time.Now().Add(time.Hour)})
			return
		case auth == "Bearer inst-token":
			instCalls.Add(1)
		case auth != "Bearer gh-token":
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSyncThenCompare(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	var calls, instCalls atomic.Int32
	gh := fakeGitHub(t, &calls, &instCalls, fakeOpts{})
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	us := users.New(pool, vault, gh.URL)
	uid, err := us.UpsertFromToken(ctx, "gh-token")
	if err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(pool, us, nil)
	cur, err := ws.Resolve(ctx, uid)
	if err != nil || !cur.Personal || cur.Role != workspaces.RoleOwner {
		t.Fatalf("personal workspace = %+v, %v", cur, err)
	}
	store := projects.NewStore(pool)
	if err := store.Save(ctx, cur.ID, manifest.Project{Slug: "app", Name: "App", Repos: []string{"acme/app"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, cur.ID, uid, "app"); err != projects.ErrNotFound {
		t.Fatalf("Get before GitHub access was checked: %v", err)
	}
	ws.RefreshAccess(ctx, cur.ID, uid)
	p, err := store.Get(ctx, cur.ID, uid, "app")
	if err != nil {
		t.Fatal(err)
	}
	syncer := ghsync.New(pool, ws, store)
	st, err := syncer.Run(ctx, p, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.PRs != 4 || st.Tags != 2 || st.Issues != 1 || st.Runs != 1 {
		t.Fatalf("stats = %+v", st)
	}

	vs, unreleased, err := report.New(pool).Versions(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].Name != "v0.2.0" || vs[0].PRs != 3 || vs[1].PRs != 0 || unreleased != 0 || vs[0].Date.IsZero() {
		t.Fatalf("versions = %+v unreleased = %d", vs, unreleased)
	}

	res, err := report.New(pool).Compare(ctx, p, "v0.1.0", "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	features := map[int]string{}
	for _, f := range res.Features {
		for cat, refs := range map[string][]core.ChangeRef{"new": f.New, "changed": f.Changed, "fixed": f.Fixed, "other": f.Other} {
			for _, r := range refs {
				got[r.Number] = cat
				features[r.Number] = f.Feature
			}
		}
	}
	// #2 extends auth, which #1 shipped before the first tag; #3 is a fix;
	// #4 has no conventional type ("Restyle" is not a known verb).
	if got[2] != "changed" || got[3] != "fixed" || len(res.Unclassified) != 1 || res.Unclassified[0].Number != 4 {
		t.Fatalf("categories = %v unclassified = %+v", got, res.Unclassified)
	}
	if features[2] != "auth" || got[1] != "" {
		t.Fatalf("features = %v (PR #1 is in v0.1.0, not this range)", features)
	}
	kinds := map[string]bool{}
	for _, g := range res.Gaps {
		kinds[g.Kind] = true
	}
	if kinds["feature_without_tests"] {
		t.Errorf("auth has sso_test.go, yet got feature_without_tests")
	}
	for _, k := range []string{"ci_failing_at_tag", "issue_open_after_fix", "feature_without_docs", "pr_without_type"} {
		if !kinds[k] {
			t.Errorf("missing gap %s in %+v", k, res.Gaps)
		}
	}

	// An unchanged repo re-syncs on conditional requests: no PR refetch.
	before := calls.Load()
	st, err = syncer.Run(ctx, p, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.PRs != 0 || st.Tags != 0 {
		t.Fatalf("second sync refetched: %+v", st)
	}
	if n := calls.Load() - before; n > 6 {
		t.Fatalf("second sync made %d requests", n)
	}

	// Another user cannot see the project.
	other, err := pool.Exec(ctx, `INSERT INTO users (github_id, login, github_token_enc) VALUES (7, 'eve', '\x00')`)
	if err != nil || other.RowsAffected() != 1 {
		t.Fatal(err)
	}
	var eve string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE login = 'eve'`).Scan(&eve); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, cur.ID, eve, "app"); err != projects.ErrNotFound {
		t.Fatalf("other user's Get: %v", err)
	}

	// Linked to a GitHub App installation, the workspace syncs with the
	// installation's token instead of the user's.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	app, err := github.NewApp(gh.URL, 1, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, pool, `UPDATE workspaces SET github_installation_id = 9 WHERE id = $1`, cur.ID)
	liveWS := workspaces.New(pool, us, app)
	syncer = ghsync.New(pool, liveWS, store)
	if _, err := syncer.Run(ctx, p, uid); err != nil {
		t.Fatal(err)
	}
	if instCalls.Load() == 0 {
		t.Fatal("sync did not use the installation token")
	}

	// Live updates: a signed webhook for a merged PR records the delivery and
	// queues one refresh of the repo's PRs; a redelivery is ignored. Workers
	// run it with the installation's token.
	hook := &ghsync.Webhook{Pool: pool, Secret: "s3cret", WS: liveWS}
	body := `{"action":"closed","installation":{"id":9},"repository":{"full_name":"Acme/App"},"pull_request":{"merged":true}}`
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(body))
	deliver := func(sig string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/github/webhook", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-GitHub-Delivery", "d-1")
		req.Header.Set("X-Hub-Signature-256", sig)
		w := httptest.NewRecorder()
		hook.ServeHTTP(w, req)
		return w.Code
	}
	if code := deliver("sha256=00"); code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d", code)
	}
	for range 2 {
		if code := deliver("sha256=" + hex.EncodeToString(mac.Sum(nil))); code != http.StatusAccepted {
			t.Fatalf("delivery: %d", code)
		}
	}
	var deliveries, queued int
	if err := pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM github_deliveries), (SELECT count(*) FROM jobs WHERE kind = $1 AND key = '9/acme/app/pulls')`,
		ghsync.KindRepo).Scan(&deliveries, &queued); err != nil || deliveries != 1 || queued != 1 {
		t.Fatalf("deliveries = %d, queued = %d, %v", deliveries, queued, err)
	}
	// A PR event also queues the PR's preview sync, once per PR, in the
	// delivery's transaction; a redelivery queues nothing more. The tasks
	// package runs it (tested there).
	opened := `{"action":"opened","installation":{"id":9},"repository":{"full_name":"Acme/App"},"pull_request":{"number":5}}`
	omac := hmac.New(sha256.New, []byte("s3cret"))
	omac.Write([]byte(opened))
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, "/api/github/webhook", strings.NewReader(opened))
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-GitHub-Delivery", "d-2")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(omac.Sum(nil)))
		w := httptest.NewRecorder()
		hook.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted {
			t.Fatalf("opened delivery: %d", w.Code)
		}
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM jobs WHERE kind = $1 AND key = 'acme/app#5'`, ghsync.KindPRPreview).Scan(&payload); err != nil ||
		payload != `{"repo": "acme/app", "number": 5, "installation_id": 9}` {
		t.Fatalf("pr preview job %s %v", payload, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1`, ghsync.KindPRPreview).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("pr preview jobs = %d, %v", queued, err)
	}
	dbtest.Exec(t, pool, `DELETE FROM jobs WHERE kind = $1`, ghsync.KindPRPreview)
	q := jobs.New(pool, 2)
	syncer.Register(q)
	drain := func() {
		qctx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { q.Run(qctx); close(done) }()
		defer func() { stop(); <-done }()
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			var left int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&left); err != nil || left == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("jobs did not finish")
			}
		}
	}
	before = instCalls.Load()
	drain()
	var live bool
	if err := pool.QueryRow(ctx,
		`SELECT event_at IS NOT NULL AND live_synced_at IS NOT NULL AND live_error = '' FROM repos WHERE id = $1`, p.Repos[0].ID,
	).Scan(&live); err != nil || !live || instCalls.Load() == before {
		t.Fatalf("webhook sync: live = %v, %v", live, err)
	}

	// A manual sync is a queued job too: one at a time per project.
	runID, err := syncer.Start(ctx, p, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncer.Start(ctx, p, uid); !errors.Is(err, ghsync.ErrRunning) {
		t.Fatalf("second Start: %v", err)
	}
	drain()
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM sync_runs WHERE id = $1`, runID).Scan(&status); err != nil || status != "succeeded" {
		t.Fatalf("queued sync: %q, %v", status, err)
	}
}
