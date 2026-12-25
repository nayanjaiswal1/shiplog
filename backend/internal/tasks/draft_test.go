package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	previewconfig "github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

func TestDraftPromptExampleParses(t *testing.T) {
	_, ex, ok := strings.Cut(draftPrompt, "## Example\n\n```yaml\n")
	if !ok {
		t.Fatal("draft_prompt.md has no example")
	}
	ex, _, _ = strings.Cut(ex, "```")
	if _, err := previewconfig.Parse([]byte(ex)); err != nil {
		t.Fatalf("the prompt's example does not parse: %v", err)
	}
}

func TestStripFence(t *testing.T) {
	for in, want := range map[string]string{
		"version: 1":                             "version: 1\n",
		"```yaml\nversion: 1\n```":               "version: 1\n",
		"  ```\nversion: 1\nservices: {}\n```\n": "version: 1\nservices: {}\n",
		"```yaml\nversion: 1":                    "```yaml\nversion: 1\n", // not closed: left for the parser
		"a: '```'":                               "a: '```'\n",
	} {
		if got := stripFence(in); got != want {
			t.Errorf("stripFence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDraftFiles(t *testing.T) {
	for p, want := range map[string]bool{
		"README.md": true, "package.json": true, "web/package.json": true, "apps/web/package.json": true,
		"a/b/c/package.json": false, ".env": false, "api/.env": false, ".env.local": false, ".env.example": true,
		"prisma/schema.prisma": true, "db/schema.prisma": false, ".shiplog/preview.yml": true, "docker-compose.dev.yaml": true,
		"main.go": false, "Dockerfile.dev": true, "src/secrets.json": false,
	} {
		if got := draftWanted(p); got != want {
			t.Errorf("draftWanted(%q) = %v", p, got)
		}
	}
	tree := []github.TreeFile{
		{Path: "web/package.json", Size: 10}, {Path: "huge/README.md", Size: draftFileMax + 1},
		{Path: "package.json", Size: 10}, {Path: ".env", Size: 5}, {Path: ".shiplog/preview.yml", Size: 10},
	}
	if got := draftFiles(tree); !slices.Equal(got, []string{".shiplog/preview.yml", "package.json", "web/package.json"}) {
		t.Fatalf("picked %v", got)
	}
	var many []github.TreeFile
	for i := range 20 {
		many = append(many, github.TreeFile{Path: strings.Repeat("d", i+1) + "/README.md", Size: draftFileMax})
	}
	got := draftFiles(many)
	if len(got) != DraftMaxFiles/draftFileMax {
		t.Fatalf("total cap: %d files", len(got))
	}
}

func TestNewFileURL(t *testing.T) {
	u := newFileURL("https://github.com/", "acme/app", "feat/x y", "version: 1\n")
	if u != "https://github.com/acme/app/new/feat/x%20y?filename=.shiplog%2Fpreview.yml&value=version%3A+1%0A" {
		t.Fatalf("url %s", u)
	}
	if newFileURL("https://github.com", "acme/app", "main", strings.Repeat("x", draftURLMax)) != "" || newFileURL("", "acme/app", "main", "x") != "" {
		t.Fatal("over the cap or without an origin must be empty")
	}
}

// scriptAgent is a coding agent whose Complete answers from a script.
type scriptAgent struct {
	fakeAgent
	mu      sync.Mutex
	answers []string
	err     error
	reqs    []coding.CompleteRequest
}

func (a *scriptAgent) Complete(_ context.Context, key string, req coding.CompleteRequest) (coding.CompleteResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !strings.HasPrefix(key, "sk-") {
		return coding.CompleteResult{}, errors.New("not the key value")
	}
	a.reqs = append(a.reqs, req)
	if a.err != nil {
		return coding.CompleteResult{}, a.err
	}
	text := a.answers[0]
	a.answers = a.answers[1:]
	return coding.CompleteResult{Text: text, Model: req.Model, InputTokens: 100, OutputTokens: 50}, nil
}

const goodDraft = "```yaml\nversion: 1\nservices:\n  web:\n    run: npm run dev\n    port: 3000\n    public: true\n    env:\n      KEY: ${secrets.API_KEY}\ndata:\n  postgres: { version: 17 }\n```"

// draftEnv is setup with a GitHub that serves a tree and files of
// acme/app at mainSHA, and a scripted Claude and Codex.
func draftEnv(t *testing.T) (*env, *scriptAgent, *scriptAgent) {
	t.Helper()
	e := setup(t)
	files := map[string]string{"package.json": `{"scripts":{"dev":"next dev"}}`, "README.md": "# App"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/acme/app/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]any{"sha": mainSHA, "type": "commit"}})
		case r.URL.Path == "/repos/acme/app/git/trees/"+mainSHA:
			_, _ = io.WriteString(w, `{"truncated":false,"tree":[{"path":"package.json","type":"blob","size":30},
				{"path":"README.md","type":"blob","size":5},{"path":".env","type":"blob","size":9},{"path":"src","type":"tree"}]}`)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/contents/") && r.URL.Query().Get("ref") == mainSHA:
			p := strings.TrimPrefix(r.URL.Path, "/repos/acme/app/contents/")
			body, ok := files[p]
			if !ok {
				t.Errorf("draft read %s", p)
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	us := users.New(e.pool, vault, srv.URL)
	claude, codex := &scriptAgent{}, &scriptAgent{fakeAgent: fakeAgent{name: "codex"}}
	e.s = New(e.pool, vault, workspaces.New(e.pool, us, nil), projects.NewStore(e.pool),
		map[string]coding.Agent{"claude": claude, "codex": codex},
		Options{Instance: testInstance, MaxQueued: 20, GitHubWebURL: "https://github.com"})
	return e, claude, codex
}

func (e *env) draft(cur workspaces.Current, user, keyID, model string) (Draft, error) {
	return e.s.DraftConfig(e.ctx, cur, user, "app", DraftRequest{Repo: "acme/app", Ref: "main", KeyID: keyID, Model: model})
}

func TestDraftConfig(t *testing.T) {
	e, claude, _ := draftEnv(t)
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	claude.answers = []string{"version: 2\nservices: {}", goodDraft}
	d, err := e.draft(e.member, e.bob, k.ID, "")
	if err == nil {
		t.Fatal("bob cannot see acme/app yet")
	}
	d, err = e.draft(e.owner, e.alice, k.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Repo != "acme/app" || d.Commit != mainSHA || d.Agent != "claude" || d.Model != draftDefaultClaude || d.CreatedBy.Login != "alice" ||
		!strings.HasPrefix(d.Body, "version: 1\n") || strings.Contains(d.Body, "```") {
		t.Fatalf("draft %+v", d)
	}
	s := d.Summary
	if len(s.Services) != 1 || s.Services[0] != (DraftService{Name: "web", Run: "npm run dev", Port: 3000, Public: true}) ||
		!slices.Equal(s.Data, []string{"postgres 17"}) || !slices.Equal(s.Secrets, []string{"API_KEY"}) || s.Prepare == nil || s.Checks == nil {
		t.Fatalf("summary %+v", s)
	}
	if u, _ := url.Parse(d.NewFileURL); u == nil || u.Path != "/acme/app/new/main" || u.Query().Get("value") != d.Body {
		t.Fatalf("new file url %q", d.NewFileURL)
	}
	// The second call carries the parser's errors; both carry the files, never .env.
	if len(claude.reqs) != 2 || !strings.Contains(claude.reqs[1].Prompt, "version: must be 1") ||
		!strings.Contains(claude.reqs[0].Prompt, `"next dev"`) || claude.reqs[0].MaxTokens != DraftMaxOutput || claude.reqs[0].System != draftPrompt {
		t.Fatalf("requests %+v", claude.reqs)
	}
	var reqs, in, out int64
	if err := e.pool.QueryRow(e.ctx, `SELECT requests, input_tokens, output_tokens FROM agent_usage WHERE key_id = $1 AND task_id IS NULL AND user_id = $2`,
		k.ID, e.alice).Scan(&reqs, &in, &out); err != nil || reqs != 2 || in != 200 || out != 100 {
		t.Fatalf("usage %d %d %d %v", reqs, in, out, err)
	}
	got, err := e.s.GetDraft(e.ctx, e.owner, e.alice, "app", "Acme/App")
	if err != nil || got.Body != d.Body || got.Summary.Services[0].Name != "web" || got.NewFileURL != d.NewFileURL {
		t.Fatalf("stored %+v %v", got, err)
	}
	if _, err := e.s.GetDraft(e.ctx, e.otherOwner(), e.carol, "app", "acme/app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace's project: %v", err)
	}
	page, err := e.s.KeyUsage(e.ctx, e.owner, e.alice, k.ID, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 1 || page.Items[0].Kind != "draft" || page.Items[0].Task != nil || page.Items[0].Requests != 2 {
		t.Fatalf("usage page %+v %v", page.Items, err)
	}
	// A new draft replaces the stored one.
	claude.answers = []string{strings.Replace(goodDraft, "3000", "4000", 1)}
	if _, err := e.draft(e.owner, e.alice, k.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.GetDraft(e.ctx, e.owner, e.alice, "app", "acme/app"); got.Summary.Services[0].Port != 4000 {
		t.Fatalf("replaced %+v", got.Summary)
	}
}

func TestDraftInvalidTwice(t *testing.T) {
	e, claude, _ := draftEnv(t)
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	claude.answers = []string{"nope: 1", "still: wrong"}
	_, err := e.draft(e.owner, e.alice, k.ID, "my-model")
	w := httptest.NewRecorder()
	writeErr(w, err)
	var body struct{ Error, Code, Detail string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusUnprocessableEntity || body.Code != "draft_invalid" || !strings.Contains(body.Detail, `unknown key "still"`) {
		t.Fatalf("answer %d %s", w.Code, w.Body)
	}
	var reqs int64
	if err := e.pool.QueryRow(e.ctx, `SELECT sum(requests) FROM agent_usage WHERE key_id = $1 AND task_id IS NULL AND model = 'my-model'`, k.ID).Scan(&reqs); err != nil || reqs != 2 {
		t.Fatalf("usage of failed drafts %d %v", reqs, err)
	}
	if _, err := e.s.GetDraft(e.ctx, e.owner, e.alice, "app", "acme/app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an invalid draft was stored: %v", err)
	}
}

func TestDraftKeyRules(t *testing.T) {
	e, claude, codex := draftEnv(t)
	oai, err := e.s.CreateKey(e.ctx, e.owner, e.alice, KeyInput{Name: "openai", Provider: "codex", Workspace: true, Value: "sk-proj-" + strings.Repeat("y", 20)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.draft(e.owner, e.alice, oai.ID, ""); fieldOf(err) != "model" {
		t.Fatalf("codex without a model: %v", err)
	}
	codex.answers = []string{goodDraft}
	if d, err := e.draft(e.owner, e.alice, oai.ID, "gpt-x"); err != nil || d.Agent != "codex" || d.Model != "gpt-x" {
		t.Fatalf("codex draft: %+v %v", d, err)
	}

	limited := e.key(t, e.owner, e.alice, "limited", true, func(in *KeyInput) {
		in.Limits = AgentKeyLimits{DayTokens: 150, Models: []string{"claude-a", "claude-b"}}
	})
	if _, err := e.draft(e.owner, e.alice, limited.ID, "claude-c"); fieldOf(err) != "model" {
		t.Fatalf("model outside the key's list: %v", err)
	}
	claude.answers = []string{goodDraft}
	if d, err := e.draft(e.owner, e.alice, limited.ID, ""); err != nil || d.Model != "claude-a" {
		t.Fatalf("first listed model: %+v %v", d, err)
	}
	// 150 tokens used: the day limit refuses the next draft.
	if _, err := e.draft(e.owner, e.alice, limited.ID, ""); !errors.Is(err, errKeyLimit) {
		t.Fatalf("day limit: %v", err)
	}
	if status, code := httpCode(errKeyLimit); status != http.StatusConflict || code != "key_limit" {
		t.Fatalf("key_limit answer %d %s", status, code)
	}

	paused := e.key(t, e.owner, e.alice, "paused", true, nil)
	if _, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, paused.ID, KeyPatch{Paused: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.draft(e.owner, e.alice, paused.ID, ""); !errors.Is(err, errKeyPaused) {
		t.Fatalf("paused key: %v", err)
	}
	// Someone else's personal key, and a key of another workspace.
	bobs := e.key(t, e.member, e.bob, "bobs", false, nil)
	carols := e.key(t, e.otherOwner(), e.carol, "carols", true, nil)
	for _, id := range []string{bobs.ID, carols.ID} {
		if _, err := e.draft(e.owner, e.alice, id, ""); fieldOf(err) != "key_id" {
			t.Fatalf("key %s: %v", id, err)
		}
	}

	refused := e.key(t, e.owner, e.alice, "refused", true, nil)
	claude.err = coding.ErrKeyRefused
	if _, err := e.draft(e.owner, e.alice, refused.ID, ""); fieldOf(err) != "key_id" {
		t.Fatalf("refused key: %v", err)
	} else if msg, _ := UserMessage(err); msg != "key_id: Anthropic refused this key." {
		t.Fatalf("refused message %q", msg)
	}
	claude.err = errors.New("overloaded")
	if _, err := e.draft(e.owner, e.alice, refused.ID, ""); !strings.Contains(err.Error(), "provider") {
		t.Fatalf("provider failure: %v", err)
	} else if status, code := httpCode(err); status != http.StatusBadGateway || code != "provider" {
		t.Fatalf("provider answer %d %s", status, code)
	}
}

func TestDraftRateLimit(t *testing.T) {
	e, claude, _ := draftEnv(t)
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	claude.err = errors.New("down")
	for i := range draftPerHour {
		if _, err := e.draft(e.owner, e.alice, k.ID, ""); errors.Is(err, errDraftRate) {
			t.Fatalf("draft %d refused", i)
		}
	}
	if _, err := e.draft(e.owner, e.alice, k.ID, ""); !errors.Is(err, errDraftRate) {
		t.Fatalf("draft %d: %v", draftPerHour+1, err)
	}
}
