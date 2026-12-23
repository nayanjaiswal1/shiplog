package ghprovider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider/gitprovidertest"
)

const (
	owner = "acme"
	name  = "web"
	inst  = 42
)

// fakeGitHub serves the endpoints ghprovider calls for one repo, acme/web.
// Labels are served upper-cased and unsorted so normalization is exercised.
type fakeGitHub struct {
	t      *testing.T
	mu     sync.Mutex
	prs    map[int]gitprovider.PR
	cmts   map[int]map[int64]string // PR -> id -> body
	others map[int64]bool           // comments written by people
	tokens map[string]string        // token -> permission level
	mints  []map[string]string      // permissions of each token request
	ttl    time.Duration
	denied bool
	ver    int
	nextID int64
	nextPR int
}

func newFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server) {
	f := &fakeGitHub{t: t, prs: map[int]gitprovider.PR{}, cmts: map[int]map[int64]string{}, others: map[int64]bool{},
		tokens: map[string]string{}, ttl: time.Hour, nextID: 1000, nextPR: 1}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", f.mint)
	base := "/repos/" + owner + "/" + name
	mux.HandleFunc("POST "+base+"/pulls", f.auth("write", f.createPull))
	mux.HandleFunc("GET "+base+"/pulls", f.auth("read", f.listPulls))
	mux.HandleFunc("GET "+base+"/pulls/{n}", f.auth("read", f.getPull))
	mux.HandleFunc("PATCH "+base+"/issues/comments/{id}", f.auth("write", f.editComment))
	mux.HandleFunc("GET "+base+"/issues/{n}/comments", f.auth("write", f.listComments))
	mux.HandleFunc("POST "+base+"/issues/{n}/comments", f.auth("write", f.createComment))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGitHub) mint(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		f.t.Errorf("token request: %v", err)
	}
	if r.PathValue("id") != strconv.Itoa(inst) {
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	if !slices.Equal(in.Repositories, []string{name}) || len(in.Permissions) != 1 {
		f.t.Errorf("token request names %v with %v; want only repo %q and one permission", in.Repositories, in.Permissions, name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mints = append(f.mints, in.Permissions)
	level := ""
	for _, l := range in.Permissions {
		level = l
	}
	if f.denied && level == "write" {
		writeJSON(w, 422, map[string]string{"message": "The permissions requested are not granted to this installation."})
		return
	}
	tok := fmt.Sprintf("ghs_%d", len(f.mints))
	f.tokens[tok] = level
	writeJSON(w, 201, map[string]any{"token": tok, "expires_at": time.Now().Add(f.ttl).UTC().Format(time.RFC3339)})
}

// auth lets a request through when its token has at least level.
func (f *fakeGitHub) auth(level string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		got, ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		f.mu.Unlock()
		if !ok || (level == "write" && got != "write") {
			writeJSON(w, 403, map[string]string{"message": "Resource not accessible by integration"})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		h(w, r)
	}
}

func (f *fakeGitHub) wire(p gitprovider.PR) map[string]any {
	repo := map[string]any{"full_name": owner + "/" + name}
	var head any = repo
	if p.Fork {
		head = map[string]any{"full_name": "someone/" + name}
	}
	labels := []map[string]string{}
	for _, l := range slices.Backward(p.Labels) {
		labels = append(labels, map[string]string{"name": strings.ToUpper(l)})
	}
	var merged any
	state := "open"
	if p.State != gitprovider.PROpen {
		state = "closed"
	}
	if p.State == gitprovider.PRMerged {
		merged = "2026-12-01T10:00:00Z"
	}
	return map[string]any{"number": p.Number, "html_url": p.URL, "title": p.Title, "state": state, "draft": p.Draft,
		"merged_at": merged, "labels": labels, "head": map[string]any{"ref": p.HeadRef, "sha": p.HeadSHA, "repo": head},
		"base": map[string]any{"ref": p.BaseRef, "sha": strings.Repeat("b", 40), "repo": repo}}
}

func (f *fakeGitHub) addPR(p gitprovider.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[p.Number] = p
	f.nextPR = max(f.nextPR, p.Number+1)
	f.ver++
}

func (f *fakeGitHub) createPull(w http.ResponseWriter, r *http.Request) {
	var in github.NewPull
	_ = json.NewDecoder(r.Body).Decode(&in)
	for _, p := range f.prs {
		if p.HeadRef == in.Head && p.BaseRef == in.Base && p.State == gitprovider.PROpen && !p.Fork {
			writeJSON(w, 422, map[string]any{"message": "Validation Failed",
				"errors": []map[string]string{{"message": "A pull request already exists for " + owner + ":" + in.Head + "."}}})
			return
		}
	}
	p := gitprovider.PR{Number: f.nextPR, URL: "https://github.com/acme/web/pull/" + strconv.Itoa(f.nextPR), Title: in.Title,
		State: gitprovider.PROpen, Draft: in.Draft, HeadRef: in.Head, HeadSHA: strings.Repeat("c", 40), BaseRef: in.Base}
	f.prs[p.Number] = p
	f.nextPR++
	f.ver++
	writeJSON(w, 201, f.wire(p))
}

func (f *fakeGitHub) listPulls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("state") != "open" {
		f.t.Errorf("pulls listed with state %q", q.Get("state"))
	}
	if head := q.Get("head"); head != "" {
		out := []any{}
		for _, p := range f.prs {
			if owner+":"+p.HeadRef == head && p.BaseRef == q.Get("base") && p.State == gitprovider.PROpen && !p.Fork {
				out = append(out, f.wire(p))
			}
		}
		writeJSON(w, 200, out)
		return
	}
	etag := `W/"v` + strconv.Itoa(f.ver) + `"`
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	var open []gitprovider.PR
	for _, p := range f.prs {
		if p.State == gitprovider.PROpen {
			open = append(open, p)
		}
	}
	slices.SortFunc(open, func(a, b gitprovider.PR) int { return b.Number - a.Number })
	per, _ := strconv.Atoi(q.Get("per_page"))
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	lo, hi := min((page-1)*per, len(open)), min(page*per, len(open))
	if hi < len(open) {
		next := *r.URL
		q.Set("page", strconv.Itoa(page+1))
		next.RawQuery = q.Encode()
		w.Header().Set("Link", `<http://`+r.Host+next.String()+`>; rel="next"`)
	}
	w.Header().Set("ETag", etag)
	out := []any{}
	for _, p := range open[lo:hi] {
		out = append(out, f.wire(p))
	}
	writeJSON(w, 200, out)
}

func (f *fakeGitHub) getPull(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.PathValue("n"))
	p, ok := f.prs[n]
	if !ok {
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, 200, f.wire(p))
}

func (f *fakeGitHub) findComment(id int64) (int, bool) {
	for n, cs := range f.cmts {
		if _, ok := cs[id]; ok {
			return n, true
		}
	}
	return 0, false
}

func (f *fakeGitHub) editComment(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, ok := f.findComment(id)
	if !ok {
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	var in struct{ Body string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.cmts[n][id] = in.Body
	writeJSON(w, 200, map[string]any{"id": id})
}

func (f *fakeGitHub) listComments(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.PathValue("n"))
	ids := slices.Sorted(func(yield func(int64) bool) {
		for id := range f.cmts[n] {
			if !yield(id) {
				return
			}
		}
	})
	out := []any{}
	for _, id := range ids {
		typ := "Bot"
		if f.others[id] {
			typ = "User"
		}
		out = append(out, map[string]any{"id": id, "body": f.cmts[n][id], "user": map[string]string{"type": typ}})
	}
	writeJSON(w, 200, out)
}

func (f *fakeGitHub) createComment(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.PathValue("n"))
	if _, ok := f.prs[n]; !ok {
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	var in struct{ Body string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	if f.cmts[n] == nil {
		f.cmts[n] = map[int64]string{}
	}
	f.nextID++
	f.cmts[n][f.nextID] = in.Body
	writeJSON(w, 201, map[string]any{"id": f.nextID})
}

func testApp(t *testing.T, base string) *github.App {
	t.Helper()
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

func TestContract(t *testing.T) {
	gitprovidertest.Run(t, func(t *testing.T) gitprovidertest.Env {
		f, srv := newFakeGitHub(t)
		return gitprovidertest.Env{
			Provider: New(testApp(t, srv.URL), inst, "https://github.com"),
			Repo:     owner + "/" + name,
			AddPR:    f.addPR,
			Deny:     func() { f.mu.Lock(); f.denied = true; f.mu.Unlock() },
			DeleteComment: func(n int, id int64) {
				f.mu.Lock()
				delete(f.cmts[n], id)
				f.mu.Unlock()
			},
			Comments: func(n int) map[int64]string {
				f.mu.Lock()
				defer f.mu.Unlock()
				return maps.Clone(f.cmts[n])
			},
		}
	})
}

func TestTokensAndRemote(t *testing.T) {
	ctx := context.Background()
	f, srv := newFakeGitHub(t)
	app := testApp(t, srv.URL)
	p := New(app, inst, "https://github.com/")
	tok, err := p.PushToken(ctx, "acme/web")
	if err != nil {
		t.Fatal(err)
	}
	if tok.Username != "x-access-token" || tok.Remote != "https://github.com/acme/web.git" || tok.RevokeURL != srv.URL+"/installation/token" {
		t.Fatalf("push token %+v", tok)
	}
	// Push tokens are never cached; PR tokens are, per level.
	_, _ = p.PushToken(ctx, "acme/web")
	f.addPR(gitprovider.PR{Number: 5, State: gitprovider.PROpen, HeadRef: "x", BaseRef: "main"})
	for range 2 {
		if _, err := p.GetPR(ctx, "acme/web", 5); err != nil {
			t.Fatal(err)
		}
		if _, err := p.UpsertComment(ctx, "acme/web", 5, 0, "<!-- m -->", "<!-- m -->"); err != nil {
			t.Fatal(err)
		}
	}
	want := []map[string]string{{"contents": "write"}, {"contents": "write"}, {"pull_requests": "read"}, {"pull_requests": "write"}}
	if !slices.EqualFunc(f.mints, want, func(a, b map[string]string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }) {
		t.Fatalf("token requests %v, want %v", f.mints, want)
	}
	// A token within 5 minutes of expiry is replaced.
	f.mu.Lock()
	f.ttl = 4 * time.Minute
	f.mu.Unlock()
	q := New(app, inst, "https://github.com")
	for range 2 {
		if _, err := q.GetPR(ctx, "acme/web", 5); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.mints) != 6 {
		t.Fatalf("%d token requests, want 6 (short-lived token reused)", len(f.mints))
	}

	if _, err := New(app, 7, "https://github.com").GetPR(ctx, "acme/web", 5); !errors.Is(err, gitprovider.ErrNotFound) {
		t.Errorf("unknown installation: %v", err)
	}
	if _, err := p.GetPR(ctx, "../etc", 5); err == nil {
		t.Error("bad repo accepted")
	}
}

func TestCommentIgnoresPeopleQuotingTheMarker(t *testing.T) {
	ctx := context.Background()
	f, srv := newFakeGitHub(t)
	p := New(testApp(t, srv.URL), inst, "https://github.com")
	f.addPR(gitprovider.PR{Number: 3, State: gitprovider.PROpen, HeadRef: "x", BaseRef: "main"})
	f.mu.Lock()
	f.cmts[3] = map[int64]string{1: "quoting <!-- m -->"}
	f.others[1] = true
	f.mu.Unlock()
	id, err := p.UpsertComment(ctx, "acme/web", 3, 0, "<!-- m -->", "ours <!-- m -->")
	if err != nil || id == 1 || f.cmts[3][1] != "quoting <!-- m -->" {
		t.Fatalf("took over a person's comment: %d %v %v", id, err, f.cmts[3])
	}
}

func TestListPagesAndBound(t *testing.T) {
	ctx := context.Background()
	f, srv := newFakeGitHub(t)
	p := New(testApp(t, srv.URL), inst, "https://github.com")
	for n := 1; n <= gitprovider.MaxOpenPRs+5; n++ {
		f.addPR(gitprovider.PR{Number: n, State: gitprovider.PROpen, HeadRef: "b" + strconv.Itoa(n), BaseRef: "main"})
	}
	prs, _, _, err := p.ListOpenPRs(ctx, "acme/web", "")
	if err != nil || len(prs) != gitprovider.MaxOpenPRs || prs[0].Number != gitprovider.MaxOpenPRs+5 || prs[len(prs)-1].Number != 6 {
		t.Fatalf("listed %d: %v", len(prs), err)
	}
}

func TestFactory(t *testing.T) {
	ctx := context.Background()
	_, srv := newFakeGitHub(t)
	app := testApp(t, srv.URL)
	lookup := func(_ context.Context, ws string) (int64, error) {
		switch ws {
		case "none":
			return 0, nil
		case "broken":
			return 0, errors.New("db down")
		}
		return inst, nil
	}
	if _, err := NewFactory(nil, lookup, "https://github.com")(ctx, "w"); !errors.Is(err, gitprovider.ErrNoApp) {
		t.Errorf("nil app: %v", err)
	}
	fac := NewFactory(app, lookup, "https://github.com")
	if _, err := fac(ctx, "none"); !errors.Is(err, gitprovider.ErrNoApp) {
		t.Errorf("no installation: %v", err)
	}
	if _, err := fac(ctx, "broken"); err == nil || errors.Is(err, gitprovider.ErrNoApp) {
		t.Errorf("lookup failure: %v", err)
	}
	a, _ := fac(ctx, "w")
	b, _ := fac(ctx, "w2")
	if a == nil || a != b {
		t.Error("same installation got two providers (tokens not shared)")
	}
}

func TestToPRDeletedForkIsFork(t *testing.T) {
	var pr github.Pull
	if err := json.Unmarshal([]byte(`{"number":2,"state":"open","head":{"ref":"x","repo":null},"base":{"ref":"main","repo":{"full_name":"Acme/Web"}}}`), &pr); err != nil {
		t.Fatal(err)
	}
	if got := toPR("Acme/Web", pr); !got.Fork || got.Repo != "acme/web" || got.Labels == nil {
		t.Fatalf("%+v", got)
	}
}

func TestCloneTokenReadsOnly(t *testing.T) {
	f, srv := newFakeGitHub(t)
	p := New(testApp(t, srv.URL), inst, "https://github.com")
	tok, err := p.CloneToken(context.Background(), "acme/web")
	if err != nil {
		t.Fatal(err)
	}
	if tok.Remote != "https://github.com/acme/web.git" || tok.Username != "x-access-token" {
		t.Fatalf("clone token %+v", tok)
	}
	if len(f.mints) != 1 || fmt.Sprint(f.mints[0]) != fmt.Sprint(map[string]string{"contents": "read"}) {
		t.Fatalf("token requests %v, want one contents:read", f.mints)
	}
}
