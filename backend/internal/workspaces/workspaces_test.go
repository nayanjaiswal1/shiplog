package workspaces_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// fakeGitHub: alice (org admin of acme) reads acme/app and acme/secret; bob
// (plain acme member) reads acme/app only; carol is outside acme. The App is
// installed on acme as installation 5.
func fakeGitHub(t *testing.T) *httptest.Server {
	people := map[string]map[string]any{
		"alice": {"id": 1, "login": "alice"}, "bob": {"id": 2, "login": "bob"}, "carol": {"id": 3, "login": "carol"},
	}
	reads := map[string][]string{"alice": {"app", "secret"}, "bob": {"app"}, "inst": {"app", "secret"}}
	orgRole := map[string]string{"alice": "admin", "bob": "member"}
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-")
		switch {
		case r.URL.Path == "/user":
			write(w, people[who])
		case strings.HasPrefix(r.URL.Path, "/users/"):
			if u, ok := people[strings.TrimPrefix(r.URL.Path, "/users/")]; ok {
				write(w, u)
				return
			}
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/"):
			name := strings.TrimPrefix(r.URL.Path, "/repos/acme/")
			for _, n := range reads[who] {
				if n == name {
					write(w, map[string]any{"full_name": "acme/" + name})
					return
				}
			}
			http.NotFound(w, r)
		case r.URL.Path == "/user/memberships/orgs/acme":
			if role, ok := orgRole[who]; ok {
				write(w, map[string]any{"state": "active", "role": role})
				return
			}
			http.NotFound(w, r)
		case r.URL.Path == "/app/installations/5":
			write(w, map[string]any{"id": 5, "account": map[string]any{"id": 100, "login": "acme", "type": "Organization"}})
		case r.URL.Path == "/app/installations/5/access_tokens" && r.Method == http.MethodPost:
			write(w, map[string]any{"token": "tok-inst", "expires_at": time.Now().Add(time.Hour)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newApp(t *testing.T, base string) *github.App {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	app, err := github.NewApp(base, 1, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func TestTeamWorkspaceMirrorsGitHubAccess(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	gh := fakeGitHub(t)
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	us := users.New(pool, vault, gh.URL)
	ws := workspaces.New(pool, us, newApp(t, gh.URL))
	store := projects.NewStore(pool)
	ids := map[string]string{}
	for _, login := range []string{"alice", "bob", "carol"} {
		if ids[login], err = us.UpsertFromToken(ctx, "tok-"+login); err != nil {
			t.Fatal(err)
		}
	}
	alice, bob, carol := ids["alice"], ids["bob"], ids["carol"]

	// Only an org admin can claim the installation; anyone can craft the URL.
	for _, u := range []string{bob, carol} {
		if _, err := ws.LinkInstallation(ctx, u, 5, ""); !errors.Is(err, workspaces.ErrNotInstallAdmin) {
			t.Fatalf("non-admin link: %v", err)
		}
	}
	team, err := ws.LinkInstallation(ctx, alice, 5, "")
	if err != nil {
		t.Fatal(err)
	}
	cur, err := ws.Resolve(ctx, alice)
	if err != nil || cur.ID != team || cur.Role != workspaces.RoleOwner || cur.Personal {
		t.Fatalf("alice after install = %+v, %v", cur, err)
	}
	if again, err := ws.LinkInstallation(ctx, alice, 5, ""); err != nil || again != team {
		t.Fatalf("relink = %s, %v; want the same workspace", again, err)
	}

	for _, p := range []manifest.Project{{Slug: "app", Name: "App", Repos: []string{"acme/app"}}, {Slug: "secret", Name: "Secret", Repos: []string{"acme/secret"}}} {
		problems, err := ws.CheckRepos(ctx, cur, alice, p.Repos)
		if err != nil || len(problems) > 0 {
			t.Fatalf("check %v: %v %v", p.Repos, problems, err)
		}
		if err := store.Save(ctx, team, p, false); err != nil {
			t.Fatal(err)
		}
	}

	// Bob joins by invite and sees only what he can read on GitHub.
	if _, err := ws.InviteMember(ctx, cur, alice, "bob", workspaces.RoleMember); err != nil {
		t.Fatal(err)
	}
	if invites, err := ws.MyInvites(ctx, bob); err != nil || len(invites) != 1 || invites[0].WorkspaceID != team || invites[0].InvitedBy != "alice" {
		t.Fatalf("bob's invites = %+v, %v", invites, err)
	}
	if err := ws.AcceptInvite(ctx, carol, team); !errors.Is(err, workspaces.ErrNotFound) {
		t.Fatalf("carol took bob's invite: %v", err)
	}
	if err := ws.AcceptInvite(ctx, bob, team); err != nil {
		t.Fatal(err)
	}
	bobWS, err := ws.Resolve(ctx, bob)
	if err != nil || bobWS.ID != team || bobWS.Role != workspaces.RoleMember || bobWS.CanManage() {
		t.Fatalf("bob = %+v, %v", bobWS, err)
	}
	visible := func(user string) []string {
		ws.RefreshAccess(ctx, team, user)
		items, _, err := store.List(ctx, team, user, "")
		if err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, p := range items {
			slugs = append(slugs, p.Slug)
		}
		return slugs
	}
	if got := strings.Join(visible(alice), ","); got != "app,secret" {
		t.Fatalf("alice sees %q", got)
	}
	if got := strings.Join(visible(bob), ","); got != "app" {
		t.Fatalf("bob sees %q", got)
	}
	if _, err := store.Get(ctx, team, bob, "secret"); !errors.Is(err, projects.ErrNotFound) {
		t.Fatalf("bob Get secret: %v", err)
	}
	// Carol is not a member: nothing, even though she names the workspace.
	if got := visible(carol); len(got) != 0 {
		t.Fatalf("carol sees %v", got)
	}

	// The last owner can neither step down nor leave.
	if err := ws.SetRole(ctx, cur, alice, workspaces.RoleAdmin); !errors.Is(err, workspaces.ErrLastOwner) {
		t.Fatalf("demote last owner: %v", err)
	}
	if err := ws.RemoveMember(ctx, cur, alice, alice); !errors.Is(err, workspaces.ErrLastOwner) {
		t.Fatalf("last owner leaves: %v", err)
	}
	if err := ws.RemoveMember(ctx, bobWS, bob, alice); !errors.Is(err, workspaces.ErrForbidden) {
		t.Fatalf("member removes owner: %v", err)
	}

	// Removing a member kills their MCP tokens for that workspace.
	raw, _, err := us.CreateMCPToken(ctx, bob, team, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if subject, err := us.AuthenticateMCP(ctx, raw); err != nil || subject != bob+"/"+team {
		t.Fatalf("subject = %q, %v", subject, err)
	}
	if err := ws.RemoveMember(ctx, cur, alice, bob); err != nil {
		t.Fatal(err)
	}
	if _, err := us.AuthenticateMCP(ctx, raw); !errors.Is(err, mcp.ErrInvalidToken) {
		t.Fatalf("removed member's token: %v", err)
	}
	if back, err := ws.Resolve(ctx, bob); err != nil || !back.Personal {
		t.Fatalf("bob falls back to personal: %+v, %v", back, err)
	}

	// An uninstalled App unlinks the workspace and keeps its projects.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return ws.InstallationEvent(ctx, tx, "deleted", 5) }); err != nil {
		t.Fatal(err)
	}
	if s, err := ws.Get(ctx, alice, team); err != nil || s.Installed || len(visible(alice)) != 2 {
		t.Fatalf("after uninstall: %+v, %v", s, err)
	}
}

func TestMigrationMovesUserDataIntoPersonalWorkspaces(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, nil)
	cfg := db.MigrateConfig{Table: "schema_migrations", LockID: 1}
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() < "004" {
			b, err := fs.ReadFile(migrations.FS, e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before[e.Name()] = &fstest.MapFile{Data: b}
		}
	}
	cfg.FS = before
	if err := db.Migrate(ctx, pool, cfg); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, pool, `INSERT INTO users (id, github_id, login, github_token_enc) VALUES ('00000000-0000-0000-0000-000000000001', 1, 'old', '\x00')`)
	dbtest.Exec(t, pool, `INSERT INTO projects (owner_id, slug, name) VALUES ('00000000-0000-0000-0000-000000000001', 'legacy', 'Legacy')`)
	dbtest.Exec(t, pool, `INSERT INTO mcp_tokens (user_id, name, token_hash) VALUES ('00000000-0000-0000-0000-000000000001', 'cli', 'h')`)

	cfg.FS = migrations.FS
	if err := db.Migrate(ctx, pool, cfg); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := pool.QueryRow(ctx,
		`SELECT w.name = 'old' AND m.role = 'owner' AND u.active_workspace_id = w.id
		    AND (SELECT workspace_id FROM projects WHERE slug = 'legacy') = w.id
		    AND (SELECT workspace_id FROM mcp_tokens WHERE name = 'cli') = w.id
		 FROM users u JOIN workspaces w ON w.personal_owner = u.id
		 JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = u.id`).Scan(&ok); err != nil || !ok {
		t.Fatalf("backfill ok = %v, %v", ok, err)
	}
}
