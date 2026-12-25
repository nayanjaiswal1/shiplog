package github

import (
	"context"
	"fmt"
	"net/url"
)

// TreeFile is a file (blob) of a git tree.
type TreeFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Tree lists the files of repo ("owner/name") at commit, recursively, in
// GitHub's order, at most max of them. Truncated is true when GitHub cut the
// tree (more than 100,000 entries or 7 MB) or max was reached.
// ponytail: the whole answer is decoded before the cap applies (GitHub's own
// limit bounds it); stream the entries if huge monorepos make this costly.
func (c *Client) Tree(ctx context.Context, repo, commit string, max int) (files []TreeFile, truncated bool, err error) {
	var out struct {
		Tree []struct {
			TreeFile
			Type string `json:"type"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if _, err := c.Get(ctx, "/repos/"+repo+"/git/trees/"+url.PathEscape(commit)+"?recursive=1", "", &out); err != nil {
		return nil, false, fmt.Errorf("github: tree %s@%s: %w", repo, commit, err)
	}
	files = []TreeFile{}
	for _, e := range out.Tree {
		if e.Type != "blob" {
			continue
		}
		if len(files) == max {
			return files, true, nil
		}
		files = append(files, e.TreeFile)
	}
	return files, out.Truncated, nil
}
