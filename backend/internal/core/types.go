// Package core turns GitHub facts into answers: it classifies changes, links
// them to issues, releases, tests, docs and features, and compares releases.
// Everything here is pure (no I/O), so the same code serves the API, the MCP
// tools and the offline golden test.
package core

import "time"

// File is one changed file of a PR; Class is code, test, doc or config.
type File struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Class     string `json:"class"`
}

// File classes.
const (
	ClassCode   = "code"
	ClassTest   = "test"
	ClassDoc    = "doc"
	ClassConfig = "config"
)

// Link is a derived relation plus the rule that produced it, so every answer
// is explainable.
type Link struct {
	Target string `json:"target"`
	Rule   string `json:"rule"`
}

// IssueLink is an issue a PR closes.
type IssueLink struct {
	Number int    `json:"number"`
	Rule   string `json:"rule"`
}

// Classification is a PR's change type, scope and breaking flag.
type Classification struct {
	Type     string `json:"type"` // "" when unclassifiable
	Scope    string `json:"scope"`
	Breaking bool   `json:"breaking"`
	Rule     string `json:"rule"`
}

// PR is a merged pull request with its derived facts.
type PR struct {
	Repo     string    `json:"repo"`
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Body     string    `json:"-"`
	Author   string    `json:"author"`
	URL      string    `json:"url"`
	Labels   []string  `json:"labels"`
	MergedAt time.Time `json:"merged_at"`
	MergeSHA string    `json:"merge_sha"`
	Files    []File    `json:"files"`

	Class   Classification `json:"classification"`
	Feature Link           `json:"feature"`
	Release Link           `json:"release"`
	Issues  []IssueLink    `json:"issues"`
}

// Commit is one commit inside a tag range.
type Commit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
}

// TagRange is a release tag and the commits it adds over the previous
// semver tag of the same repo.
type TagRange struct {
	Name    string    `json:"name"`
	SHA     string    `json:"sha"`
	Date    time.Time `json:"date"`
	Commits []Commit  `json:"commits"`
}

// Run is a CI workflow run.
type Run struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
}
