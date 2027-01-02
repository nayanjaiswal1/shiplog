package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/setup"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
)

func TestWebhooksReachable(t *testing.T) {
	for u, want := range map[string]bool{
		"https://shiplog.example.com": true,
		"http://shiplog.example.com":  false,
		"http://localhost:3000":       false,
		"https://localhost":           false,
		"https://127.0.0.1:3000":      false,
	} {
		if got := webhooksReachable(u); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}

// setupEnv points config.Load at a fresh schema of the test database, in
// setup mode, and returns the store of that schema, migrated when migrate.
func setupEnv(t *testing.T, migrate bool) *setup.Store {
	t.Helper()
	var m fs.FS
	if migrate {
		m = migrations.FS
	}
	pool := dbtest.New(t, m)
	var schema string
	if err := pool.QueryRow(context.Background(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("k", 32)
	for k, v := range map[string]string{
		"SHIPLOG_DATABASE_URL": os.Getenv(dbtest.EnvURL) + "&search_path=" + schema,
		"SHIPLOG_JWT_SECRET":   strings.Repeat("j", 32), "SHIPLOG_COOKIE_SECRET": strings.Repeat("c", 32),
		"SHIPLOG_ENCRYPTION_KEY": key, "SHIPLOG_ADDR": "127.0.0.1:0", "SHIPLOG_SETUP_TOKEN": strings.Repeat("t", 32),
		"SHIPLOG_DEV": "", "SHIPLOG_GITHUB_CLIENT_ID": "", "SHIPLOG_GITHUB_CLIENT_SECRET": "", "SHIPLOG_INSTALL_ADMINS": "5",
		"SHIPLOG_SYNC_WORKERS": "0", "SHIPLOG_AGENT_WORKER": "0", "SHIPLOG_PR_CHECK_INTERVAL": "0",
		"SHIPLOG_GITHUB_APP_ID": "", "SHIPLOG_GITHUB_APP_SLUG": "", "SHIPLOG_GITHUB_APP_PRIVATE_KEY": "", "SHIPLOG_GITHUB_APP_WEBHOOK_SECRET": "",
	} {
		t.Setenv(k, v)
	}
	vault, err := secrets.New(key, "")
	if err != nil {
		t.Fatal(err)
	}
	return setup.NewStore(pool, vault)
}

// setupOpen reports whether GET /api/setup at url answers with setup open.
func setupOpen(url string) bool {
	resp, err := http.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct{ Data setup.Status }
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&body) == nil && body.Data.SetupOpen
}

func testApp(t *testing.T) setup.StoredApp {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return setup.StoredApp{
		AppID: 42, Slug: "shiplog-abc123", HTMLURL: "https://github.com/apps/shiplog-abc123", OwnerLogin: "alice", OwnerID: 7,
		OwnerType: "User", ClientID: "Iv1.x", ClientSecret: "cs", WebhookSecret: "ws",
		PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})),
	}
}

// TestRestartIntoStoredApp: a server in setup mode picks up the App stored
// while it runs, stops, and the next start reads it into the config.
func TestRestartIntoStoredApp(t *testing.T) {
	store := setupEnv(t, false)
	setupPoll = 50 * time.Millisecond
	// A known port, so the test can wait until serve is in setup mode: an
	// App stored between the migrations and the config read would start it
	// in ready mode, with nothing to notice.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	t.Setenv("SHIPLOG_ADDR", addr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		restart bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		restart, err := serve(ctx, false)
		done <- result{restart, err}
	}()
	// The first start migrates; insert once it answers in setup mode.
	deadline := time.Now().Add(30 * time.Second)
	for !setupOpen("http://" + addr + "/api/setup") {
		if time.Now().After(deadline) {
			t.Fatal("serve never answered in setup mode")
		}
		select {
		case r := <-done:
			t.Fatalf("serve ended before the App was stored: %+v", r)
		case <-time.After(50 * time.Millisecond):
		}
	}
	app := testApp(t)
	if _, err := store.Insert(ctx, app); err != nil {
		t.Fatalf("insert: %v", err)
	}
	select {
	case r := <-done:
		if !r.restart || r.err != nil {
			t.Fatalf("serve: %+v", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("setup mode did not notice the stored App")
	}

	a, err := newApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	c := a.cfg
	if a.setup.Source != setup.SourceStored || a.setup.SetupMode || c.GitHubClientID != "Iv1.x" || c.GitHubClientSecret != "cs" ||
		c.GitHubAppID != 42 || c.GitHubAppSlug != "shiplog-abc123" || c.GitHubAppPrivateKey != app.PrivateKey ||
		c.GitHubAppWebhookSecret != "ws" || !c.OAuthEnabled() || !c.AppEnabled() || !slices.Equal(c.InstallAdmins, []int64{5, 7}) {
		t.Fatalf("stored App not applied: source %s, cfg %+v", a.setup.Source, c)
	}
	if a.oauth == nil || a.webhook == nil || a.wsAPI.App.Slug != "shiplog-abc123" {
		t.Fatal("sign-in, webhooks or the install link are off")
	}
	h := a.routes()
	for path, want := range map[string]string{"/api/setup": `"mode":"ready"`, "/api/setup/checks": "", "/api/setup/github/callback": ""} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		switch {
		case path == "/api/setup" && (w.Code != 200 || !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), `"github":"stored"`)):
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		case path == "/api/setup/checks" && w.Code != 401:
			t.Errorf("checks without a session: %d", w.Code)
		case path == "/api/setup/github/callback" && w.Header().Get("Location") != "/setup?error=state":
			t.Errorf("callback: %d %s", w.Code, w.Header().Get("Location"))
		}
	}
}

func TestResolveGitHub(t *testing.T) {
	store := setupEnv(t, true)
	ctx := context.Background()
	cfg := &config.Config{}
	if src, app, err := resolveGitHub(ctx, cfg, store); src != setup.SourceMissing || app != nil || err != nil {
		t.Fatalf("empty: %s %v %v", src, app, err)
	}
	stored := testApp(t)
	stored.OwnerType = "Organization"
	if _, err := store.Insert(ctx, stored); err != nil {
		t.Fatal(err)
	}
	// The environment wins: the stored App is ignored.
	env := &config.Config{GitHubClientID: "env-id", GitHubClientSecret: "env-secret"}
	if src, app, err := resolveGitHub(ctx, env, store); src != setup.SourceEnv || app != nil || err != nil ||
		env.GitHubClientID != "env-id" || env.GitHubAppID != 0 {
		t.Fatalf("env: %s %+v", src, env)
	}
	// An organization's App makes nobody an install admin.
	if src, _, err := resolveGitHub(ctx, cfg, store); src != setup.SourceStored || err != nil || cfg.GitHubAppID != 42 || len(cfg.InstallAdmins) != 0 {
		t.Fatalf("stored: %s %+v %v", src, cfg, err)
	}
}
