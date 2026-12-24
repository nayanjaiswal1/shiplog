package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

var token = strings.Repeat("t", MinTokenLen)

func newStore(t *testing.T) (*pgxpool.Pool, *Store, *secrets.Vault) {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	return pool, NewStore(pool, vault), vault
}

func manifestCall(h *Handler, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.HandleManifest(w, httptest.NewRequest("POST", "/api/setup/github/manifest", bytes.NewBufferString(body)))
	return w
}

func TestManifest(t *testing.T) {
	h := &Handler{SetupMode: true, Token: token, PublicURL: "http://localhost:3000", GitHubWebURL: "https://github.com"}
	for name, c := range map[string]struct {
		h      *Handler
		body   string
		status int
		want   string
	}{
		"ready mode":  {&Handler{Token: token}, `{"token":"` + token + `"}`, 409, `"setup_closed"`},
		"no token":    {&Handler{SetupMode: true}, `{"token":""}`, 409, `"setup_closed"`},
		"bad token":   {h, `{"token":"` + token + `x"}`, 403, `"bad_token"`},
		"empty token": {h, `{"token":""}`, 403, `"bad_token"`},
		"bad org":     {h, `{"token":"` + token + `","org":"-acme"}`, 422, `"org"`},
	} {
		if w := manifestCall(c.h, c.body); w.Code != c.status || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}

	decode := func(w *httptest.ResponseRecorder) (ManifestResponse, map[string]any) {
		t.Helper()
		var typed struct{ Data ManifestResponse }
		var raw struct {
			Data struct{ Manifest map[string]any }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &typed) != nil || json.Unmarshal(w.Body.Bytes(), &raw) != nil {
			t.Fatalf("manifest: %d %s", w.Code, w.Body)
		}
		return typed.Data, raw.Data.Manifest
	}
	// Loopback: an inactive webhook (GitHub needs a URL when active is
	// left out, as it defaults to true), and no events.
	w := manifestCall(h, `{"token":"`+token+`"}`)
	resp, raw := decode(w)
	cookie := w.Result().Cookies()[0]
	if cookie.Name != StateCookie || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(cookie.Value) || !cookie.HttpOnly ||
		cookie.Path != "/api/setup" || cookie.MaxAge != 3600 || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure {
		t.Fatalf("cookie %+v", cookie)
	}
	if resp.PostURL != "https://github.com/settings/apps/new?state="+cookie.Value {
		t.Fatalf("post_url %s", resp.PostURL)
	}
	m := resp.Manifest
	hook, _ := raw["hook_attributes"].(map[string]any)
	if active, ok := hook["active"].(bool); !ok || active || hook["url"] != "http://localhost:3000/api/github/webhook" ||
		m.DefaultEvents == nil || len(m.DefaultEvents) != 0 {
		t.Fatalf("loopback manifest has a webhook: %s", w.Body)
	}
	if !regexp.MustCompile(`^shiplog-[a-z0-9]{6}$`).MatchString(m.Name) || m.Public || !m.SetupOnUpdate ||
		m.RedirectURL != "http://localhost:3000/api/setup/github/callback" || m.SetupURL != "http://localhost:3000/github/setup" ||
		len(m.CallbackURLs) != 1 || m.CallbackURLs[0] != "http://localhost:3000/api/auth/github/callback" ||
		m.DefaultPermissions["contents"] != "write" || m.DefaultPermissions["members"] != "read" || len(m.DefaultPermissions) != 7 {
		t.Fatalf("manifest %+v", m)
	}

	// https: a webhook with its events; an org's settings page.
	hs := &Handler{SetupMode: true, Token: token, PublicURL: "https://shiplog.example.com", Webhooks: true, SecureCookies: true, GitHubWebURL: "https://github.com"}
	w = manifestCall(hs, `{"token":"`+token+`","org":"acme"}`)
	resp, _ = decode(w)
	if !w.Result().Cookies()[0].Secure || !strings.HasPrefix(resp.PostURL, "https://github.com/organizations/acme/settings/apps/new?state=") {
		t.Fatalf("org post_url %s", resp.PostURL)
	}
	if hook := resp.Manifest.HookAttributes; hook == nil || hook.URL != "https://shiplog.example.com/api/github/webhook" || !hook.Active ||
		len(resp.Manifest.DefaultEvents) != 10 {
		t.Fatalf("https manifest %+v", resp.Manifest)
	}
}

// fakeConversion is GitHub's manifest conversion; webhook_secret is null.
func fakeConversion(t *testing.T, status int) (*httptest.Server, *int) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/app-manifests/c0de/conversions" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"id":42,"slug":"shiplog-abc123","html_url":"https://github.com/apps/shiplog-abc123",
			"owner":{"login":"alice","id":7,"type":"User"},"client_id":"Iv1.x","client_secret":"cs","webhook_secret":null,"pem":"PEM"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func callback(h *Handler, cookie, state string) string {
	r := httptest.NewRequest("GET", "/api/setup/github/callback?code=c0de&state="+state, nil)
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: StateCookie, Value: cookie})
	}
	w := httptest.NewRecorder()
	h.HandleCallback(w, r)
	if w.Code != http.StatusSeeOther {
		return "status " + w.Result().Status
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		return "cookie not cleared"
	}
	return w.Header().Get("Location")
}

func TestCallback(t *testing.T) {
	_, store, _ := newStore(t)
	gh, calls := fakeConversion(t, http.StatusCreated)
	restarts := 0
	h := &Handler{Store: store, SetupMode: true, Token: token, GitHubAPIURL: gh.URL, Restart: func() { restarts++ }}
	for _, c := range [][2]string{{"", "s1"}, {"s1", "s2"}, {"s1", ""}} {
		if got := callback(h, c[0], c[1]); got != "/setup?error=state" {
			t.Errorf("cookie %q state %q: %s", c[0], c[1], got)
		}
	}
	if *calls != 0 {
		t.Fatal("GitHub called without a matching state")
	}
	if got := callback(h, "s1", "s1"); got != "/setup?done=1" || restarts != 1 {
		t.Fatalf("callback: %s, %d restarts", got, restarts)
	}
	app, err := store.Load(context.Background())
	if err != nil || app == nil || app.AppID != 42 || app.ClientSecret != "cs" || app.PrivateKey != "PEM" || app.OwnerID != 7 ||
		!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(app.WebhookSecret) {
		t.Fatalf("stored %+v %v", app, err)
	}
	if got := callback(h, "s2", "s2"); got != "/setup?error=exists" || restarts != 1 {
		t.Fatalf("second callback: %s", got)
	}
	h.SetupMode = false
	if got := callback(h, "s3", "s3"); got != "/setup?error=closed" {
		t.Fatalf("ready mode: %s", got)
	}

	_, store2, _ := newStore(t)
	bad, _ := fakeConversion(t, http.StatusUnprocessableEntity)
	h2 := &Handler{Store: store2, SetupMode: true, Token: token, GitHubAPIURL: bad.URL}
	if got := callback(h2, "s", "s"); got != "/setup?error=conversion" {
		t.Fatalf("refused conversion: %s", got)
	}
	if ok, err := store2.Exists(context.Background()); ok || err != nil {
		t.Fatalf("a refused conversion stored a row: %v", err)
	}
}

func TestChecks(t *testing.T) {
	pool, store, vault := newStore(t)
	ctx := context.Background()
	var alice string
	if err := pool.QueryRow(ctx, `INSERT INTO users (github_id, login, github_token_enc) VALUES (1, 'alice', '\x00') RETURNING id::text`).Scan(&alice); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(pool, nil, nil)
	team, err := ws.Create(ctx, alice, "team")
	if err != nil {
		t.Fatal(err)
	}
	cur := workspaces.Current{ID: team, Role: workspaces.RoleOwner}
	h := &Handler{Store: store, Workspaces: ws, Tasks: tasks.New(pool, vault, ws, nil, nil, tasks.Options{}),
		TaskMemoryMiB: 4096, GitHubWebURL: "https://github.com"}
	statuses := func() string {
		t.Helper()
		c, err := h.Checks(ctx, cur, alice)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range c.Items {
			out = append(out, it.ID+"="+it.Status)
		}
		if c.Ready != (strings.Count(strings.Join(out, " "), "=ok") == 6) {
			t.Fatalf("ready %v for %v", c.Ready, out)
		}
		return strings.Join(out, " ")
	}

	if got := statuses(); got != "github_app=failed app_installed=failed runner=failed isolation=pending memory=pending agent_key=failed" {
		t.Fatalf("no runner: %s", got)
	}

	// An online runner whose network blocking failed, with too little memory.
	dbtest.Exec(t, pool, `INSERT INTO runners (workspace_id, name, instance, token_hash, last_seen_at, max_memory_mib, checks)
		VALUES ($1, 'r', 'r1', 'h1', now(), 2048, '{"isolation":{"status":"failed","detail":"pods reach 10.0.0.1"}}')`, team)
	c, err := h.Checks(ctx, cur, alice)
	if err != nil {
		t.Fatal(err)
	}
	if it := c.Items[3]; it.ID != "isolation" || it.Status != CheckFailed || it.Detail != "pods reach 10.0.0.1" {
		t.Fatalf("isolation %+v", it)
	}
	if it := c.Items[4]; it.Status != CheckFailed || it.Detail != "A task needs 4096 MiB; the runner offers 2048 MiB." {
		t.Fatalf("memory %+v", it)
	}
	if c.Items[2].Status != CheckOK || c.Ready {
		t.Fatalf("runner %+v", c)
	}

	// The install link goes to owners and admins only, as on the workspace page.
	h.AppSlug = "shiplog-abc123"
	for _, tc := range []struct {
		role, action string
	}{{workspaces.RoleOwner, "https://github.com/apps/shiplog-abc123/installations/new?state=" + team}, {workspaces.RoleMember, ""}} {
		c, err := h.Checks(ctx, workspaces.Current{ID: team, Role: tc.role}, alice)
		if err != nil {
			t.Fatal(err)
		}
		if it := c.Items[1]; it.ID != "app_installed" || it.Action != tc.action {
			t.Fatalf("%s: app_installed %+v", tc.role, it)
		}
	}

	// All ok: a better runner (isolation ok, no memory limit) is chosen.
	h.AppEnabled, h.AppSlug = true, "shiplog-abc123"
	dbtest.Exec(t, pool, `UPDATE workspaces SET github_installation_id = 9 WHERE id = $1`, team)
	dbtest.Exec(t, pool, `INSERT INTO runners (workspace_id, name, instance, token_hash, last_seen_at, max_memory_mib, checks)
		VALUES (NULL, 'local', 'r2', 'h2', now(), 0, '{"isolation":{"status":"ok","detail":""}}')`)
	dbtest.Exec(t, pool, `INSERT INTO agent_keys (workspace_id, user_id, provider, name, value_enc, last4) VALUES ($1, $2, 'claude', 'k', 'x', 'abcd')`, team, alice)
	if got := statuses(); got != "github_app=ok app_installed=ok runner=ok isolation=ok memory=ok agent_key=ok" {
		t.Fatalf("all ok: %s", got)
	}
	// A workspace that refuses install runners falls back to its own.
	dbtest.Exec(t, pool, `UPDATE workspaces SET install_runners = false WHERE id = $1`, team)
	if got := statuses(); !strings.Contains(got, "isolation=failed") {
		t.Fatalf("install runners off: %s", got)
	}
}

// The conversion code is checked before it reaches GitHub, and a failed
// conversion logs neither the code nor anything GitHub answered (security
// §5.2 item 11). Not parallel: it swaps the default logger.
func TestCallbackLogsNoSecret(t *testing.T) {
	var logs bytes.Buffer
	defer func(l *slog.Logger) { slog.SetDefault(l) }(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	const code = "c0de-0123456789abcdef"
	calls := 0
	answers := map[string]func(w http.ResponseWriter){
		"refused": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"bad code ` + code + `"}`))
		},
		"fields missing": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":42,"client_secret":"cs-leak","pem":"PEM-leak","webhook_secret":"wh-leak"}`))
		},
		"not json": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`pem PEM-leak`))
		},
	}
	var answer func(w http.ResponseWriter)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; answer(w) }))
	defer gh.Close()
	run := func(api, c string) string {
		t.Helper()
		h := &Handler{SetupMode: true, Token: token, GitHubAPIURL: api}
		r := httptest.NewRequest("GET", "/api/setup/github/callback?state=s&code="+url.QueryEscape(c), nil)
		r.AddCookie(&http.Cookie{Name: StateCookie, Value: "s"})
		w := httptest.NewRecorder()
		h.HandleCallback(w, r)
		return w.Header().Get("Location")
	}

	for _, bad := range []string{"", "../conversions", "a/b", strings.Repeat("a", 201), "a b"} {
		answer = answers["refused"]
		if got := run(gh.URL, bad); got != "/setup?error=conversion" || calls != 0 {
			t.Fatalf("code %q: %s, %d GitHub calls", bad, got, calls)
		}
	}
	for name, a := range answers {
		answer = a
		if got := run(gh.URL, code); got != "/setup?error=conversion" {
			t.Fatalf("%s: %s", name, got)
		}
	}
	// GitHub unreachable: the client's error names the URL, code included.
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if got := run(dead.URL, code); got != "/setup?error=conversion" {
		t.Fatalf("unreachable: %s", got)
	}
	out := logs.String()
	if strings.Count(out, "setup: app manifest conversion") != len(answers)+1 {
		t.Fatalf("conversion failures not logged:\n%s", out)
	}
	for _, secret := range []string{code, "cs-leak", "PEM-leak", "wh-leak"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log holds %q:\n%s", secret, out)
		}
	}
}
