package ghsync_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/agent"
	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/releasenotes"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// fakeReleases is GitHub's releases API for acme/app, keyed by tag.
type fakeReleases struct {
	mu      sync.Mutex
	byTag   map[string]map[string]any
	patches int
}

func (f *fakeReleases) routes(mux *http.ServeMux) {
	write := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /repos/acme/app/releases", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		tag, _ := in["tag_name"].(string)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.byTag[tag] != nil {
			write(w, http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed", "errors": []any{map[string]any{"code": "already_exists"}}})
			return
		}
		rel := map[string]any{"id": len(f.byTag) + 1, "body": in["body"], "html_url": "https://github.com/acme/app/releases/tag/" + tag}
		f.byTag[tag] = rel
		write(w, http.StatusCreated, rel)
	})
	mux.HandleFunc("GET /repos/acme/app/releases/tags/{tag}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if rel := f.byTag[r.PathValue("tag")]; rel != nil {
			write(w, http.StatusOK, rel)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("PATCH /repos/acme/app/releases/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, rel := range f.byTag {
			if strconv.Itoa(rel["id"].(int)) == r.PathValue("id") {
				rel["body"] = in["body"]
				f.patches++
				write(w, http.StatusOK, rel)
				return
			}
		}
		http.NotFound(w, r)
	})
}

func (f *fakeReleases) setBody(tag, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byTag[tag]["body"] = body
}

func (f *fakeReleases) body(tag string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, _ := f.byTag[tag]["body"].(string)
	return s
}

// fakeModel answers Complete with reply(prompt).
type fakeModel struct{ reply func(prompt string) string }

func (m fakeModel) Name() string            { return "fake:model" }
func (m fakeModel) New() agent.Conversation { return nil }
func (m fakeModel) Complete(_ context.Context, _, prompt string) (string, error) {
	return m.reply(prompt), nil
}

func TestReleaseNotes(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	var calls, instCalls atomic.Int32
	var v3 atomic.Bool
	rels := &fakeReleases{byTag: map[string]map[string]any{}}
	gh := fakeGitHub(t, &calls, &instCalls, fakeOpts{v3: &v3, routes: rels.routes})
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
	if err != nil {
		t.Fatal(err)
	}
	store := projects.NewStore(pool)
	if err := store.Save(ctx, cur.ID, manifest.Project{Slug: "app", Name: "App", Repos: []string{"acme/app"}}, false); err != nil {
		t.Fatal(err)
	}
	ws.RefreshAccess(ctx, cur.ID, uid)
	p, err := store.Get(ctx, cur.ID, uid, "app")
	if err != nil {
		t.Fatal(err)
	}
	repo := p.Repos[0]
	syncer := ghsync.New(pool, ws, store)
	queued := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND key = $2`, releasenotes.Kind, repo.ID+"/v0.3.0").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The tags of a repo's first sync are history: no notes jobs.
	if _, err := syncer.Run(ctx, p, uid); err != nil {
		t.Fatal(err)
	}
	var jobsN int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1`, releasenotes.Kind).Scan(&jobsN); err != nil || jobsN != 0 {
		t.Fatalf("first sync queued %d notes jobs, %v", jobsN, err)
	}
	// A tag that appears later queues one.
	v3.Store(true)
	if _, err := syncer.Run(ctx, p, uid); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 1 {
		t.Fatalf("new tag queued %d notes jobs", n)
	}

	var reply func(string) string
	notes := releasenotes.New(releasenotes.Config{
		Pool: pool, Workspaces: ws, Projects: store, Reports: report.New(pool), WebURL: "https://github.com",
		Provider: func(context.Context, string) (agent.Provider, error) { return fakeModel{reply: reply}, nil },
		Syncing:  syncer.Syncing,
	})

	// Deterministic notes: the same facts give the same bytes, stored once.
	n1, err := notes.Generate(ctx, p, repo, "v0.2.0", uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## v0.2.0\n\n3 merged pull requests since v0.1.0 ([v0.1.0...v0.2.0](https://github.com/acme/app/compare/v0.1.0...v0.2.0)).",
		"### Changed\n\n- **auth:** single sign-on ([#2](https://github.com/acme/app/pull/2)) by @dev\n",
		"### Fixed\n\n- **billing:** round totals ([#3](https://github.com/acme/app/pull/3)), closes #10 by @dev\n",
		"### Other\n\n- Restyle the page ([#4](https://github.com/acme/app/pull/4)) by @dev\n",
		"### Gaps\n\n", "### Contributors\n\n@dev\n", core.NotesMarker,
	} {
		if !strings.Contains(n1.Body, want) {
			t.Fatalf("notes lack %q:\n%s", want, n1.Body)
		}
	}
	if n1.PrevTag != "v0.1.0" || n1.Source != "generated" || n1.CreatedBy != "dev" {
		t.Fatalf("note = %+v", n1)
	}
	n2, err := notes.Generate(ctx, p, repo, "v0.2.0", uid)
	if err != nil || n2.ID != n1.ID || n2.Body != n1.Body {
		t.Fatalf("regenerate stored a new version: %d vs %d, %v", n2.ID, n1.ID, err)
	}
	if _, err := notes.Generate(ctx, p, repo, "v0.1.0", uid); !errors.Is(err, report.ErrInput) {
		t.Fatalf("first tag: %v", err)
	}

	// Publish creates the release, then updates it in place.
	if n1, err = notes.Publish(ctx, p, n1, uid); err != nil || n1.ReleaseURL == "" || n1.PublishedAt == nil {
		t.Fatalf("publish: %+v, %v", n1, err)
	}
	if rels.body("v0.2.0") != n1.Body {
		t.Fatal("release body differs from the notes")
	}
	if _, err := notes.Publish(ctx, p, n1, uid); err != nil || rels.patches != 1 {
		t.Fatalf("republish: patches = %d, %v", rels.patches, err)
	}
	// A release a person wrote is left alone unless the project allows it.
	rels.setBody("v0.2.0", "Hand-written notes.")
	n1, err = notes.Publish(ctx, p, n1, uid)
	if !errors.Is(err, releasenotes.ErrHumanRelease) || !releasenotes.Permanent(err) || n1.PublishError == "" ||
		rels.body("v0.2.0") != "Hand-written notes." {
		t.Fatalf("human release: %v, %q", err, n1.PublishError)
	}
	if err := notes.SaveSettings(ctx, p.ID, releasenotes.Settings{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if n1, err = notes.Publish(ctx, p, n1, uid); err != nil || n1.PublishError != "" || rels.body("v0.2.0") != n1.Body {
		t.Fatalf("overwrite: %v, %q", err, n1.PublishError)
	}

	// AI polish keeps every link; a fenced reply is unwrapped. One that
	// drops a link is refused.
	reply = func(prompt string) string {
		return "```markdown\nA release about sign-on and totals.\n\n" + prompt + "\n```"
	}
	ai, err := notes.Polish(ctx, n1, uid)
	if err != nil || ai.Source != "ai" || ai.Model != "fake:model" || !strings.HasPrefix(ai.Body, "A release about") ||
		!strings.HasSuffix(ai.Body, core.NotesMarker+"\n") || strings.Count(ai.Body, core.NotesMarker) != 1 {
		t.Fatalf("polish: %+v, %v", ai, err)
	}
	reply = func(prompt string) string {
		return strings.ReplaceAll(prompt, "([#4](https://github.com/acme/app/pull/4))", "")
	}
	if _, err := notes.Polish(ctx, n1, uid); !errors.Is(err, releasenotes.ErrBadPolish) {
		t.Fatalf("polish without a link: %v", err)
	}
	list, next, err := notes.List(ctx, repo, "v0.2.0", 0)
	if err != nil || len(list) != 2 || list[0].ID != ai.ID || next != 0 {
		t.Fatalf("history = %+v, next = %d, %v", list, next, err)
	}

	// The queued job writes the new tag's notes and, when the project
	// publishes on tag, its release. Without the App it has no token: the
	// notes are kept and the reason is recorded.
	if err := notes.SaveSettings(ctx, p.ID, releasenotes.Settings{PublishOnTag: true}); err != nil {
		t.Fatal(err)
	}
	q := jobs.New(pool, 2)
	syncer.Register(q)
	notes.Register(q)
	qctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { q.Run(qctx); close(done) }()
	for deadline := time.Now().Add(30 * time.Second); queued() > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("notes job did not finish")
		}
	}
	stop()
	<-done
	list, _, err = notes.List(ctx, repo, "v0.3.0", 0)
	if err != nil || len(list) != 1 || !strings.Contains(list[0].Body, "No merged pull requests since v0.2.0") ||
		list[0].PublishError != releasenotes.UserMessage(workspaces.ErrNoInstallation, "v0.3.0") {
		t.Fatalf("job notes = %+v, %v", list, err)
	}
}
