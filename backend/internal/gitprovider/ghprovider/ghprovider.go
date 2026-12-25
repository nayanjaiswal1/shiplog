// Package ghprovider is the GitHub gitprovider.Provider: it acts as a
// workspace's GitHub App installation with tokens scoped to one repo and one
// permission. Contract: openspec/changes/m5/contracts.md §4.
package ghprovider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

// tokenMargin is how long before expiry a cached PR token is replaced.
const tokenMargin = 5 * time.Minute

// commentPages bounds the search for a lost comment by its marker.
const commentPages = 10

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type provider struct {
	app    *github.App
	inst   int64
	webURL string

	mu     sync.Mutex
	tokens map[string]cachedToken // "repo level"
	now    func() time.Time
}

type cachedToken struct {
	value   string
	expires time.Time
}

// New returns the provider acting as installationID; webURL is GitHub's web
// address (https://github.com), the base of git remotes.
func New(app *github.App, installationID int64, webURL string) gitprovider.Provider {
	return newProvider(app, installationID, webURL)
}

func newProvider(app *github.App, inst int64, webURL string) *provider {
	return &provider{app: app, inst: inst, webURL: strings.TrimRight(webURL, "/"), tokens: map[string]cachedToken{}, now: time.Now}
}

// NewFactory returns the factory finding a workspace's installation with
// installation; ErrNoApp when app is nil or the workspace has none (0).
// Providers are kept per installation so their PR tokens are reused.
//
// ponytail: one provider per installation for the life of the process, a
// few small maps each; evict on uninstall if installations churn by the
// thousand.
func NewFactory(app *github.App, installation func(ctx context.Context, workspaceID string) (int64, error), webURL string) gitprovider.Factory {
	var mu sync.Mutex
	byInst := map[int64]*provider{}
	return func(ctx context.Context, workspaceID string) (gitprovider.Provider, error) {
		if app == nil {
			return nil, gitprovider.ErrNoApp
		}
		id, err := installation(ctx, workspaceID)
		if err != nil {
			return nil, fmt.Errorf("ghprovider: installation of workspace %s: %w", workspaceID, err)
		}
		if id == 0 {
			return nil, gitprovider.ErrNoApp
		}
		mu.Lock()
		defer mu.Unlock()
		p := byInst[id]
		if p == nil {
			p = newProvider(app, id, webURL)
			byInst[id] = p
		}
		return p, nil
	}
}

func checkRepo(repo string) error {
	owner, name, _ := strings.Cut(repo, "/")
	if !repoRe.MatchString(repo) || strings.Trim(owner, ".") == "" || strings.Trim(name, ".") == "" {
		return fmt.Errorf("ghprovider: repo %q is not owner/name", repo)
	}
	return nil
}

// mapErr turns the client's errors into gitprovider's, keeping both.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, github.ErrNotFound):
		return fmt.Errorf("%w: %w", gitprovider.ErrNotFound, err)
	case errors.Is(err, github.ErrForbidden):
		return fmt.Errorf("%w: %w", gitprovider.ErrPermission, err)
	}
	return err
}

// PushToken implements gitprovider.Provider. The token is never cached: the
// runner revokes it after the push.
func (p *provider) PushToken(ctx context.Context, repo string) (gitprovider.PushToken, error) {
	return p.repoToken(ctx, repo, "write")
}

// CloneToken implements gitprovider.Provider: contents read, this repo only,
// never cached.
func (p *provider) CloneToken(ctx context.Context, repo string) (gitprovider.PushToken, error) {
	return p.repoToken(ctx, repo, "read")
}

func (p *provider) repoToken(ctx context.Context, repo, level string) (gitprovider.PushToken, error) {
	if err := checkRepo(repo); err != nil {
		return gitprovider.PushToken{}, err
	}
	tok, exp, err := p.app.ScopedToken(ctx, p.inst, repo, map[string]string{"contents": level})
	if err != nil {
		return gitprovider.PushToken{}, fmt.Errorf("ghprovider: contents %s token: %w", level, err)
	}
	return gitprovider.PushToken{Token: tok, ExpiresAt: exp, Username: "x-access-token",
		Remote: p.webURL + "/" + repo + ".git", RevokeURL: p.app.BaseURL() + "/installation/token"}, nil
}

// client returns an API client whose token reaches only repo's pull
// requests, at level "read" or "write".
func (p *provider) client(ctx context.Context, repo, level string) (*github.Client, error) {
	key := repo + " " + level
	p.mu.Lock()
	t, ok := p.tokens[key]
	p.mu.Unlock()
	if !ok || !p.now().Add(tokenMargin).Before(t.expires) {
		tok, exp, err := p.app.ScopedToken(ctx, p.inst, repo, map[string]string{"pull_requests": level})
		if err != nil {
			return nil, fmt.Errorf("ghprovider: %s token: %w", level, err)
		}
		t = cachedToken{value: tok, expires: exp}
		p.mu.Lock()
		p.tokens[key] = t
		p.mu.Unlock()
	}
	return github.New(p.app.BaseURL(), t.value), nil
}

// OpenPR implements gitprovider.Provider.
func (p *provider) OpenPR(ctx context.Context, in gitprovider.PRInput) (gitprovider.PR, error) {
	if err := checkRepo(in.Repo); err != nil {
		return gitprovider.PR{}, err
	}
	if n := utf8.RuneCountInString(in.Title); n == 0 || n > 256 || len(in.Body) > 65536 || in.Head == "" || in.Base == "" {
		return gitprovider.PR{}, errors.New("ghprovider: open pr: head, base and a title of 1 to 256 characters are required, body at most 65536 bytes")
	}
	c, err := p.client(ctx, in.Repo, "write")
	if err != nil {
		return gitprovider.PR{}, err
	}
	pr, err := c.CreatePull(ctx, in.Repo, github.NewPull{Title: in.Title, Head: in.Head, Base: in.Base, Body: in.Body, Draft: in.Draft})
	if errors.Is(err, github.ErrInvalid) && strings.Contains(err.Error(), "already exists") {
		pr, err = c.OpenPullFrom(ctx, in.Repo, in.Head, in.Base)
	}
	if err != nil {
		return gitprovider.PR{}, fmt.Errorf("ghprovider: open pr: %w", mapErr(err))
	}
	return toPR(in.Repo, pr), nil
}

// GetPR implements gitprovider.Provider.
func (p *provider) GetPR(ctx context.Context, repo string, number int) (gitprovider.PR, error) {
	if err := checkRepo(repo); err != nil {
		return gitprovider.PR{}, err
	}
	if number <= 0 {
		return gitprovider.PR{}, fmt.Errorf("ghprovider: pr %s#%d: %w", repo, number, gitprovider.ErrNotFound)
	}
	c, err := p.client(ctx, repo, "read")
	if err != nil {
		return gitprovider.PR{}, err
	}
	pr, err := c.PullByNumber(ctx, repo, number)
	if err != nil {
		return gitprovider.PR{}, fmt.Errorf("ghprovider: get pr: %w", mapErr(err))
	}
	return toPR(repo, pr), nil
}

// ListOpenPRs implements gitprovider.Provider.
func (p *provider) ListOpenPRs(ctx context.Context, repo, etag string) ([]gitprovider.PR, string, bool, error) {
	if err := checkRepo(repo); err != nil {
		return nil, "", false, err
	}
	c, err := p.client(ctx, repo, "read")
	if err != nil {
		return nil, "", false, err
	}
	pulls, newETag, notModified, err := c.OpenPulls(ctx, repo, etag, gitprovider.MaxOpenPRs)
	if err != nil {
		return nil, "", false, fmt.Errorf("ghprovider: list prs: %w", mapErr(err))
	}
	out := make([]gitprovider.PR, 0, len(pulls))
	for _, pr := range pulls {
		out = append(out, toPR(repo, pr))
	}
	return out, newETag, notModified, nil
}

// UpsertComment implements gitprovider.Provider.
func (p *provider) UpsertComment(ctx context.Context, repo string, number int, id int64, marker, body string) (int64, error) {
	if err := checkRepo(repo); err != nil {
		return 0, err
	}
	if number <= 0 || marker == "" || !strings.Contains(body, marker) || len(body) > 65536 {
		return 0, errors.New("ghprovider: comment: a pr number and a body of at most 65536 bytes holding the marker are required")
	}
	c, err := p.client(ctx, repo, "write")
	if err != nil {
		return 0, err
	}
	if id > 0 {
		err := c.EditIssueComment(ctx, repo, id, body)
		if !errors.Is(err, github.ErrNotFound) {
			if err != nil {
				return 0, fmt.Errorf("ghprovider: comment: %w", mapErr(err))
			}
			return id, nil
		}
	}
	found, err := c.FindBotComment(ctx, repo, number, marker, commentPages)
	if err != nil {
		return 0, fmt.Errorf("ghprovider: comment: %w", mapErr(err))
	}
	if found > 0 {
		if err := c.EditIssueComment(ctx, repo, found, body); err != nil {
			return 0, fmt.Errorf("ghprovider: comment: %w", mapErr(err))
		}
		return found, nil
	}
	created, err := c.CreateIssueComment(ctx, repo, number, body)
	if err != nil {
		return 0, fmt.Errorf("ghprovider: comment: %w", mapErr(err))
	}
	return created, nil
}

func toPR(repo string, pr github.Pull) gitprovider.PR {
	state := gitprovider.PROpen
	switch {
	case pr.MergedAt != nil:
		state = gitprovider.PRMerged
	case pr.State == "closed":
		state = gitprovider.PRClosed
	}
	base := repo
	if pr.Base.Repo != nil && pr.Base.Repo.FullName != "" {
		base = pr.Base.Repo.FullName
	}
	labels := make([]string, 0, len(pr.Labels))
	for _, l := range pr.Labels {
		labels = append(labels, strings.ToLower(l.Name))
	}
	slices.Sort(labels)
	return gitprovider.PR{
		Repo: strings.ToLower(repo), Number: pr.Number, URL: pr.HTMLURL, Title: pr.Title, State: state, Draft: pr.Draft,
		HeadRef: pr.Head.Ref, HeadSHA: strings.ToLower(pr.Head.SHA), BaseRef: pr.Base.Ref,
		Fork:   pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, base),
		Labels: labels,
	}
}
