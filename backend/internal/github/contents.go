package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ErrTooLarge is returned by FileAt for a file larger than the caller's cap.
var ErrTooLarge = errors.New("github: file too large")

// FileAt reads the file at path in repo ("owner/name") at ref (a branch, tag
// or commit sha) through the raw contents API. It returns ErrNotFound when
// the file (or the ref) does not exist and ErrTooLarge when the file is
// larger than max bytes; it never reads more than max+1 bytes.
func (c *Client) FileAt(ctx context.Context, repo, ref, path string, max int64) ([]byte, error) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u := c.base + "/repos/" + repo + "/contents/" + strings.Join(segs, "/") + "?ref=" + url.QueryEscape(ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("github: build contents request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: contents %s/%s: %w", repo, path, err)
	}
	defer drain(resp) //nolint:errcheck
	if err := statusError(resp, http.MethodGet, u); err != nil {
		return nil, err
	}
	if resp.ContentLength > max {
		return nil, fmt.Errorf("%w: %s is %d bytes, more than %d", ErrTooLarge, path, resp.ContentLength, max)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, fmt.Errorf("github: read %s/%s: %w", repo, path, err)
	}
	if int64(len(body)) > max {
		return nil, fmt.Errorf("%w: %s is more than %d bytes", ErrTooLarge, path, max)
	}
	return body, nil
}
