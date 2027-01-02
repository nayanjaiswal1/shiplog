package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Pull is GET /repos/{o}/{r}/pulls/{n}, with the head and base refs.
type Pull struct {
	Number   int        `json:"number"`
	HTMLURL  string     `json:"html_url"`
	Title    string     `json:"title"`
	State    string     `json:"state"` // "open" or "closed"
	Draft    bool       `json:"draft"`
	MergedAt *time.Time `json:"merged_at"`
	Labels   []Label    `json:"labels"`
	Head     PullRef    `json:"head"`
	Base     PullRef    `json:"base"`
}

// PullRef is the head or base of a pull request. Repo is nil when the head
// repo (a fork) was deleted.
type PullRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

// NewPull is the body of POST /repos/{o}/{r}/pulls.
type NewPull struct {
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
	Draft bool   `json:"draft"`
}

// CreatePull opens a pull request in repo ("owner/name"). An open one from
// the same head to the same base answers ErrInvalid ("already exists").
func (c *Client) CreatePull(ctx context.Context, repo string, in NewPull) (Pull, error) {
	var p Pull
	if err := c.Send(ctx, http.MethodPost, "/repos/"+repo+"/pulls", in, &p); err != nil {
		return Pull{}, fmt.Errorf("github: create pull in %s: %w", repo, err)
	}
	return p, nil
}

// OpenPullFrom returns the open pull request of repo from head (a branch of
// repo) to base; ErrNotFound when there is none.
func (c *Client) OpenPullFrom(ctx context.Context, repo, head, base string) (Pull, error) {
	owner, _, _ := strings.Cut(repo, "/")
	q := url.Values{"state": {"open"}, "head": {owner + ":" + head}, "base": {base}, "per_page": {"1"}}
	var ps []Pull
	if _, err := c.Get(ctx, "/repos/"+repo+"/pulls?"+q.Encode(), "", &ps); err != nil {
		return Pull{}, fmt.Errorf("github: pulls of %s from %s: %w", repo, head, err)
	}
	if len(ps) == 0 {
		return Pull{}, fmt.Errorf("github: no open pull in %s from %s to %s: %w", repo, head, base, ErrNotFound)
	}
	return ps[0], nil
}

// PullByNumber reads one pull request; ErrNotFound when there is none.
func (c *Client) PullByNumber(ctx context.Context, repo string, n int) (Pull, error) {
	var p Pull
	if _, err := c.Get(ctx, "/repos/"+repo+"/pulls/"+strconv.Itoa(n), "", &p); err != nil {
		return Pull{}, fmt.Errorf("github: pull %s#%d: %w", repo, n, err)
	}
	return p, nil
}

// OpenPulls lists repo's open pull requests, newest first, at most max. With
// etag set and the first page unchanged it returns notModified and no pulls.
//
// ponytail: only the first page's ETag is checked, so a PR closed on a later
// page goes unseen until the first page changes; webhooks report it anyway.
// Compare every page's ETag if the check alone has to be exact.
func (c *Client) OpenPulls(ctx context.Context, repo, etag string, max int) (pulls []Pull, newETag string, notModified bool, err error) {
	path := "/repos/" + repo + "/pulls?state=open&sort=created&direction=desc&per_page=" + strconv.Itoa(min(max, 100))
	pulls = []Pull{}
	for page := 0; path != "" && len(pulls) < max; page++ {
		var ps []Pull
		tag := ""
		if page == 0 {
			tag = etag
		}
		res, err := c.Get(ctx, path, tag, &ps)
		if err != nil {
			return nil, "", false, fmt.Errorf("github: open pulls of %s: %w", repo, err)
		}
		if page == 0 {
			if res.NotModified {
				return []Pull{}, etag, true, nil
			}
			newETag = res.ETag
		}
		pulls = append(pulls, ps...)
		path = res.Next
	}
	if len(pulls) > max {
		pulls = pulls[:max]
	}
	return pulls, newETag, false, nil
}

// EditIssueComment sets the body of comment id; ErrNotFound when it is gone.
func (c *Client) EditIssueComment(ctx context.Context, repo string, id int64, body string) error {
	var out struct{}
	if err := c.Send(ctx, http.MethodPatch, "/repos/"+repo+"/issues/comments/"+strconv.FormatInt(id, 10), map[string]string{"body": body}, &out); err != nil {
		return fmt.Errorf("github: edit comment %d in %s: %w", id, repo, err)
	}
	return nil
}

// CreateIssueComment comments on issue or pull request n and returns the
// comment's id.
func (c *Client) CreateIssueComment(ctx context.Context, repo string, n int, body string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	if err := c.Send(ctx, http.MethodPost, "/repos/"+repo+"/issues/"+strconv.Itoa(n)+"/comments", map[string]string{"body": body}, &out); err != nil {
		return 0, fmt.Errorf("github: comment on %s#%d: %w", repo, n, err)
	}
	return out.ID, nil
}

// FindBotComment returns the id of the first comment on issue or pull
// request n written by a bot and containing marker, reading at most
// maxPages pages of 100; 0 when there is none. Only bot comments count, so a
// person quoting the marker cannot take the comment over.
func (c *Client) FindBotComment(ctx context.Context, repo string, n int, marker string, maxPages int) (int64, error) {
	path := "/repos/" + repo + "/issues/" + strconv.Itoa(n) + "/comments?per_page=100"
	for page := 0; path != "" && page < maxPages; page++ {
		var cs []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
			User struct {
				Type string `json:"type"`
			} `json:"user"`
		}
		res, err := c.Get(ctx, path, "", &cs)
		if err != nil {
			return 0, fmt.Errorf("github: comments of %s#%d: %w", repo, n, err)
		}
		for _, cm := range cs {
			if cm.User.Type == "Bot" && strings.Contains(cm.Body, marker) {
				return cm.ID, nil
			}
		}
		path = res.Next
	}
	return 0, nil
}
