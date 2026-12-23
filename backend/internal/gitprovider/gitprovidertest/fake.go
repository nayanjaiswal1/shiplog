// Package gitprovidertest holds Fake, an in-memory gitprovider.Provider for
// tests of code that uses one, and (milestone 5, ghprovider piece) Run, the
// contract every Provider passes.
package gitprovidertest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

// Fake is an in-memory host, safe for concurrent use. Tests seed PRs with
// AddPR and read what was written with Comments and Tokens.
type Fake struct {
	mu       sync.Mutex
	prs      map[string]*gitprovider.PR // "repo#number"
	comments map[string]map[int64]string
	tokens   []string // repos tokens were minted for, in order
	nextPR   int
	nextID   int64
	etag     int
	// Repos the fake knows; a call for another one gets ErrNotFound.
	repos map[string]bool
	// Denied repos get ErrPermission from PushToken, OpenPR and UpsertComment.
	denied map[string]bool
	err    error
}

// NewFake returns a host holding repos (owner/name, lower case).
func NewFake(repos ...string) *Fake {
	f := &Fake{prs: map[string]*gitprovider.PR{}, comments: map[string]map[int64]string{}, repos: map[string]bool{},
		denied: map[string]bool{}, nextPR: 1, nextID: 1}
	for _, r := range repos {
		f.repos[r] = true
	}
	return f
}

// Deny makes writes to repo fail with ErrPermission.
func (f *Fake) Deny(repo string) { f.mu.Lock(); f.denied[repo] = true; f.mu.Unlock() }

// FailWith makes every call return err (nil: work again).
func (f *Fake) FailWith(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

// AddPR stores or replaces a PR as if opened or changed on the host.
func (f *Fake) AddPR(pr gitprovider.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr.Labels == nil {
		pr.Labels = []string{}
	}
	f.prs[key(pr.Repo, pr.Number)] = &pr
	if pr.Number >= f.nextPR {
		f.nextPR = pr.Number + 1
	}
	f.etag++
}

// Comments returns the PR's comments by id.
func (f *Fake) Comments(repo string, number int) map[int64]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int64]string{}
	for id, b := range f.comments[key(repo, number)] {
		out[id] = b
	}
	return out
}

// DeleteComment removes a comment, as a person on the host could.
func (f *Fake) DeleteComment(repo string, number int, id int64) {
	f.mu.Lock()
	delete(f.comments[key(repo, number)], id)
	f.mu.Unlock()
}

// Tokens lists the repos push and clone tokens were minted for.
func (f *Fake) Tokens() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.tokens) }

func key(repo string, n int) string { return repo + "#" + strconv.Itoa(n) }

func (f *Fake) check(repo string, write bool) error {
	switch {
	case f.err != nil:
		return f.err
	case !f.repos[repo]:
		return fmt.Errorf("fake %s: %w", repo, gitprovider.ErrNotFound)
	case write && f.denied[repo]:
		return fmt.Errorf("fake %s: %w", repo, gitprovider.ErrPermission)
	}
	return nil
}

// PushToken implements gitprovider.Provider.
func (f *Fake) PushToken(_ context.Context, repo string) (gitprovider.PushToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(repo, true); err != nil {
		return gitprovider.PushToken{}, err
	}
	f.tokens = append(f.tokens, repo)
	return gitprovider.PushToken{
		Token: "fake-token-" + strconv.Itoa(len(f.tokens)), ExpiresAt: time.Now().Add(time.Hour), Username: "x-access-token",
		Remote: "https://git.example.com/" + repo + ".git", RevokeURL: "https://api.example.com/installation/token",
	}, nil
}

// CloneToken implements gitprovider.Provider; a denied repo can still be
// read.
func (f *Fake) CloneToken(_ context.Context, repo string) (gitprovider.PushToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(repo, false); err != nil {
		return gitprovider.PushToken{}, err
	}
	f.tokens = append(f.tokens, repo)
	return gitprovider.PushToken{
		Token: "fake-read-token-" + strconv.Itoa(len(f.tokens)), ExpiresAt: time.Now().Add(time.Hour), Username: "x-access-token",
		Remote: "https://git.example.com/" + repo + ".git", RevokeURL: "https://api.example.com/installation/token",
	}, nil
}

// OpenPR implements gitprovider.Provider.
func (f *Fake) OpenPR(_ context.Context, in gitprovider.PRInput) (gitprovider.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(in.Repo, true); err != nil {
		return gitprovider.PR{}, err
	}
	if in.Title == "" || len(in.Title) > 256 || len(in.Body) > 65536 || in.Head == "" || in.Base == "" {
		return gitprovider.PR{}, fmt.Errorf("fake open pr: invalid input")
	}
	for _, p := range f.prs {
		if p.Repo == in.Repo && p.HeadRef == in.Head && p.BaseRef == in.Base && p.State == gitprovider.PROpen && !p.Fork {
			return *p, nil
		}
	}
	pr := gitprovider.PR{Repo: in.Repo, Number: f.nextPR, URL: "https://git.example.com/" + in.Repo + "/pull/" + strconv.Itoa(f.nextPR),
		Title: in.Title, State: gitprovider.PROpen, Draft: in.Draft, HeadRef: in.Head, HeadSHA: strings.Repeat("0", 40),
		BaseRef: in.Base, Labels: []string{}}
	f.nextPR++
	f.etag++
	f.prs[key(in.Repo, pr.Number)] = &pr
	return pr, nil
}

// GetPR implements gitprovider.Provider.
func (f *Fake) GetPR(_ context.Context, repo string, number int) (gitprovider.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(repo, false); err != nil {
		return gitprovider.PR{}, err
	}
	p, ok := f.prs[key(repo, number)]
	if !ok {
		return gitprovider.PR{}, fmt.Errorf("fake pr %s#%d: %w", repo, number, gitprovider.ErrNotFound)
	}
	return *p, nil
}

// ListOpenPRs implements gitprovider.Provider. The ETag changes whenever
// any PR of the fake changes.
func (f *Fake) ListOpenPRs(_ context.Context, repo, etag string) ([]gitprovider.PR, string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(repo, false); err != nil {
		return nil, "", false, err
	}
	cur := `"` + strconv.Itoa(f.etag) + `"`
	if etag == cur {
		return nil, cur, true, nil
	}
	out := []gitprovider.PR{}
	for _, p := range f.prs {
		if p.Repo == repo && p.State == gitprovider.PROpen {
			out = append(out, *p)
		}
	}
	slices.SortFunc(out, func(a, b gitprovider.PR) int { return b.Number - a.Number })
	if len(out) > gitprovider.MaxOpenPRs {
		out = out[:gitprovider.MaxOpenPRs]
	}
	return out, cur, false, nil
}

// UpsertComment implements gitprovider.Provider.
func (f *Fake) UpsertComment(_ context.Context, repo string, number int, id int64, marker, body string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(repo, true); err != nil {
		return 0, err
	}
	if marker == "" || !strings.Contains(body, marker) {
		return 0, fmt.Errorf("fake comment: body lacks the marker")
	}
	k := key(repo, number)
	if _, ok := f.prs[k]; !ok {
		return 0, fmt.Errorf("fake pr %s: %w", k, gitprovider.ErrNotFound)
	}
	cs := f.comments[k]
	if cs == nil {
		cs = map[int64]string{}
		f.comments[k] = cs
	}
	if _, ok := cs[id]; !ok {
		id = 0
		for cid, b := range cs {
			if strings.Contains(b, marker) {
				id = cid
				break
			}
		}
	}
	if id == 0 {
		id = f.nextID
		f.nextID++
	}
	cs[id] = body
	return id, nil
}

var _ gitprovider.Provider = (*Fake)(nil)
