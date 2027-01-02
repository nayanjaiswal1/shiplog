// Package github is a small REST client for the endpoints shiplog reads. It
// follows Link pagination, sends conditional requests (ETag) and waits out
// rate limits instead of failing half way.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound is returned for 404 (missing, or no access with this token).
var ErrNotFound = errors.New("github: not found")

// ErrUnauthorized is returned for 401 (token revoked or expired).
var ErrUnauthorized = errors.New("github: token rejected")

// ErrForbidden is returned for a 403 that is not a rate limit (missing
// permission or scope).
var ErrForbidden = errors.New("github: forbidden")

// ErrInvalid is returned for 422 (the request broke a validation rule, such
// as creating a release for a tag that already has one).
var ErrInvalid = errors.New("github: validation failed")

// maxRateWait bounds how long one request waits for a rate-limit reset.
const maxRateWait = 20 * time.Minute

// Client calls the GitHub REST API with one token (a user's, an
// installation's, or an App JWT).
type Client struct {
	base  string
	token string
	http  *http.Client
}

// New returns a client for base (https://api.github.com, or a test server).
func New(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 60 * time.Second}}
}

// Response is the part of a reply callers need beyond the body.
type Response struct {
	ETag        string
	NotModified bool
	Next        string // absolute URL of the next page, "" on the last
}

// Get fetches path (relative "/repos/..." or an absolute Next URL) into out.
// When etag is set and the resource is unchanged, it returns NotModified and
// leaves out untouched (a 304 costs no rate limit).
func (c *Client) Get(ctx context.Context, path, etag string, out any) (Response, error) {
	return c.do(ctx, http.MethodGet, path, etag, nil, out)
}

// Post sends an empty POST to path and decodes the reply into out.
func (c *Client) Post(ctx context.Context, path string, out any) error {
	_, err := c.do(ctx, http.MethodPost, path, "", nil, out)
	return err
}

// Send sends in as the JSON body of a POST or PATCH to path and decodes the
// reply into out.
func (c *Client) Send(ctx context.Context, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("github: encode %s body: %w", method, err)
	}
	_, err = c.do(ctx, method, path, "", body, out)
	return err
}

func (c *Client) do(ctx context.Context, method, path, etag string, body []byte, out any) (Response, error) {
	url := path
	if strings.HasPrefix(path, "/") {
		url = c.base + path
	}
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, rd)
		if err != nil {
			return Response{}, fmt.Errorf("github: build request: %w", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("Authorization", "Bearer "+c.token)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			if attempt < 3 && ctx.Err() == nil {
				if err := sleep(ctx, backoff(attempt)); err != nil {
					return Response{}, err
				}
				continue
			}
			return Response{}, fmt.Errorf("github: %s %s: %w", method, redactURL(url), err)
		}
		wait, retry := retryAfter(resp, attempt)
		if retry {
			_ = drain(resp)
			if wait > maxRateWait {
				return Response{}, fmt.Errorf("github: rate limited until %s", time.Now().Add(wait).Format(time.RFC3339))
			}
			slog.Info("github: waiting for rate limit", "seconds", int(wait.Seconds()))
			if err := sleep(ctx, wait); err != nil {
				return Response{}, err
			}
			continue
		}
		return decode(resp, method, url, out)
	}
}

func decode(resp *http.Response, method, url string, out any) (Response, error) {
	defer drain(resp) //nolint:errcheck
	r := Response{ETag: resp.Header.Get("ETag"), Next: nextLink(resp.Header.Get("Link"))}
	if resp.StatusCode == http.StatusNotModified {
		r.NotModified = true
		return r, nil
	}
	if err := statusError(resp, method, url); err != nil {
		return r, err
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return r, fmt.Errorf("github: decode %s: %w", redactURL(url), err)
	}
	return r, nil
}

// statusError maps a reply of 300 or more to an error, nil below.
func statusError(resp *http.Response, method, url string) error {
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden:
		return ErrForbidden
	case resp.StatusCode == http.StatusUnprocessableEntity:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%w: %s %s: %s", ErrInvalid, method, redactURL(url), strings.TrimSpace(string(body)))
	case resp.StatusCode >= 300:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github: %s %s: %d %s", method, redactURL(url), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// Archive streams the gzip tarball of repo ("owner/name") at commit. GitHub
// answers with a redirect to a short-lived download URL, which is followed;
// the token is sent only to the API host. The caller closes the body. The
// download is bounded by ctx, not by the client's 60 s timeout.
func (c *Client) Archive(ctx context.Context, repo, commit string) (io.ReadCloser, error) {
	u := c.base + "/repos/" + repo + "/tarball/" + url.PathEscape(commit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("github: build archive request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+c.token)
	// Same transport, no overall timeout: an archive can take minutes. Go drops
	// Authorization when a redirect leaves the API host.
	stream := &http.Client{Transport: c.http.Transport}
	resp, err := stream.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: archive %s: %w", repo, err)
	}
	if err := statusError(resp, http.MethodGet, u); err != nil {
		_ = drain(resp)
		return nil, err
	}
	return resp.Body, nil
}

// RefCommit resolves a branch or tag of repo ("owner/name") to its commit's
// 40-hex sha; ErrNotFound when the repo has no such branch or tag. A raw
// commit sha is not accepted: GitHub serves commits of any fork of the repo
// under the repo's own path, so only refs of the repo itself say that its
// collaborators pushed the code.
func (c *Client) RefCommit(ctx context.Context, repo, ref string) (string, error) {
	segs := strings.Split(ref, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	escaped := strings.Join(segs, "/")
	var found struct {
		Object gitObject `json:"object"`
	}
	_, err := c.Get(ctx, "/repos/"+repo+"/git/ref/heads/"+escaped, "", &found)
	if errors.Is(err, ErrNotFound) {
		_, err = c.Get(ctx, "/repos/"+repo+"/git/ref/tags/"+escaped, "", &found)
	}
	if err != nil {
		return "", err
	}
	obj := found.Object
	// An annotated tag points at a tag object; follow it (tags of tags too).
	for range 4 {
		if obj.Type != "tag" {
			break
		}
		var tag struct {
			Object gitObject `json:"object"`
		}
		if _, err := c.Get(ctx, "/repos/"+repo+"/git/tags/"+url.PathEscape(obj.SHA), "", &tag); err != nil {
			return "", err
		}
		obj = tag.Object
	}
	if obj.Type != "commit" {
		return "", fmt.Errorf("%w: %s@%s is a %s, not a commit", ErrNotFound, repo, ref, obj.Type)
	}
	if len(obj.SHA) != 40 {
		return "", fmt.Errorf("github: commit of %s@%s: unexpected sha %q", repo, ref, obj.SHA)
	}
	return strings.ToLower(obj.SHA), nil
}

type gitObject struct {
	SHA  string `json:"sha"`
	Type string `json:"type"`
}

// retryAfter decides whether a response is a rate limit or transient error
// worth waiting for, and for how long.
func retryAfter(resp *http.Response, attempt int) (time.Duration, bool) {
	if attempt >= 5 {
		return 0, false
	}
	if resp.StatusCode >= 500 {
		return backoff(attempt), true
	}
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return 0, false
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		return time.Duration(s) * time.Second, true
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Until(time.Unix(reset, 0)) + time.Second, true
		}
		return time.Minute, true
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return backoff(attempt), true
	}
	return 0, false // a plain 403 is a permission error
}

func backoff(attempt int) time.Duration { return time.Duration(1<<attempt) * time.Second }

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func drain(resp *http.Response) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.Body.Close()
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextLink(h string) string {
	if m := linkNext.FindStringSubmatch(h); m != nil {
		return m[1]
	}
	return ""
}

// redactURL drops the query string from logged URLs.
func redactURL(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}
