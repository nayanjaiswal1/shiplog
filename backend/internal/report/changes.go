package report

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

const changesPageSize = 20

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// MergedChange is one merged PR as a reader sees it: what it says it did,
// not the rules that classified it.
type MergedChange struct {
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Author    string    `json:"author"`
	MergedAt  time.Time `json:"merged_at"`
	Type      string    `json:"type"`
	Breaking  bool      `json:"breaking"`
	Release   string    `json:"release"` // "" = not released yet
	Additions int       `json:"additions"`
	Deletions int       `json:"deletions"`
	Files     int       `json:"files"`
	Summary   string    `json:"summary"`     // the "In plain words" section; "" if none
	Details   string    `json:"description"` // the whole PR description
}

// Changes returns a page of the project's merged PRs across repos, newest
// first, and the cursor of the next page ("" on the last).
func (rp *Reports) Changes(ctx context.Context, p projects.Project, cursor string) ([]MergedChange, string, error) {
	at, repoID, number, err := changesCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	args := []any{repoIDs(p), changesPageSize + 1}
	after := ""
	if cursor != "" {
		after = `AND (p.merged_at, p.repo_id, p.number) < ($3, $4::uuid, $5)`
		args = append(args, at, repoID, number)
	}
	rows, err := rp.pool.Query(ctx,
		`SELECT p.repo_id::text, r.full_name, p.number, p.title, p.url, p.author, p.merged_at, p.type, p.breaking,
		        p.release_tag, p.additions, p.deletions, p.body,
		        (SELECT count(*) FROM pr_files f WHERE f.repo_id = p.repo_id AND f.pr_number = p.number)
		 FROM pull_requests p JOIN repos r ON r.id = p.repo_id
		 WHERE p.repo_id = ANY($1) `+after+`
		 ORDER BY p.merged_at DESC, p.repo_id DESC, p.number DESC LIMIT $2`, args...)
	if err != nil {
		return nil, "", fmt.Errorf("report: list changes: %w", err)
	}
	var lastRepo string
	items := []MergedChange{}
	more := false
	defer rows.Close()
	for rows.Next() {
		if len(items) == changesPageSize {
			more = true
			break
		}
		var c MergedChange
		if err := rows.Scan(&lastRepo, &c.Repo, &c.Number, &c.Title, &c.URL, &c.Author, &c.MergedAt, &c.Type, &c.Breaking,
			&c.Release, &c.Additions, &c.Deletions, &c.Details, &c.Files); err != nil {
			return nil, "", fmt.Errorf("report: scan change: %w", err)
		}
		c.Summary = core.PlainSummary(c.Details)
		items = append(items, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("report: list changes: %w", err)
	}
	if !more {
		return items, "", nil
	}
	last := items[len(items)-1]
	return items, pagination.EncodeCursor(last.MergedAt, lastRepo+"/"+strconv.Itoa(last.Number)), nil
}

func changesCursor(cursor string) (time.Time, string, int, error) {
	if cursor == "" {
		return time.Time{}, "", 0, nil
	}
	at, id, err := pagination.DecodeCursor(cursor, "report")
	repoID, num, _ := strings.Cut(id, "/")
	n, nerr := strconv.ParseInt(num, 10, 32)
	if err != nil || nerr != nil || !uuidRE.MatchString(repoID) {
		return time.Time{}, "", 0, inputErr("Invalid cursor.")
	}
	return at, repoID, int(n), nil
}
