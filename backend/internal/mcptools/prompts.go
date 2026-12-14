package mcptools

import (
	"fmt"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/mcp"
)

var (
	argProject = mcp.PromptArg{Name: "project", Description: "Project slug", Required: true}
	argFrom    = mcp.PromptArg{Name: "from", Description: "Older version tag", Required: true}
	argTo      = mcp.PromptArg{Name: "to", Description: "Newer version tag", Required: true}
)

// Prompts are the reusable instructions (#12); each tells the model which
// tools to call and how to shape the answer, so output stays grounded.
func Prompts() []mcp.Prompt {
	return []mcp.Prompt{
		{
			Name:        "release-notes",
			Description: "Draft user-facing release notes between two versions.",
			Arguments:   []mcp.PromptArg{argProject, argFrom, argTo},
			Render: func(a map[string]string) string {
				return fmt.Sprintf(`Call compare_releases with project=%q from=%q to=%q.
Write release notes for %s with sections New, Changed, Fixed and Removed, grouped by feature. One line per user-visible change in plain words, ending with the PR link. Leave out "other" (chores, CI, refactors) unless it changes behaviour. List unclassified PRs separately at the end under "Needs review" so a person can decide. Do not invent changes that are not in the result.`,
					a["project"], a["from"], a["to"], a["to"])
			},
		},
		{
			Name:        "what-changed",
			Description: "Short summary of what changed between two versions, for a standup or review.",
			Arguments:   []mcp.PromptArg{argProject, argFrom, argTo},
			Render: func(a map[string]string) string {
				return fmt.Sprintf(`Call compare_releases with project=%q from=%q to=%q.
Summarise in at most 8 bullets which features moved and how (new, changed, fixed, removed), with counts from the summary. Then list the gaps in one line each. Cite PR numbers.`,
					a["project"], a["from"], a["to"])
			},
		},
		{
			Name:        "retest-plan",
			Description: "Plan what to re-test before or after a release.",
			Arguments:   []mcp.PromptArg{argProject, argFrom, argTo},
			Render: func(a map[string]string) string {
				return fmt.Sprintf(`Call compare_releases and find_gaps with project=%q from=%q to=%q.
Produce a re-test plan ordered by risk: first features changed without tests (feature_without_tests gaps), then fixes whose issue is still open, then removed or breaking changes, then the rest. For each feature give the PRs, what to check by hand, and whether automated tests touched it (test_count). Mention CI that failed at the tag.`,
					a["project"], a["from"], a["to"])
			},
		},
		{
			Name:        "feature-doc",
			Description: "Draft documentation for one feature from its PR history.",
			Arguments:   []mcp.PromptArg{argProject, {Name: "feature", Description: "Feature key", Required: true}},
			Render: func(a map[string]string) string {
				return fmt.Sprintf(`Call feature_status with project=%q feature=%q, then get_change for its most relevant PRs.
Write a short feature page: what it does, when it first shipped and what changed since (by release), known open issues, and whether it has tests and docs today. Only state what the PRs show; mark guesses as questions.`,
					a["project"], a["feature"])
			},
		},
		{
			Name:        "test-cases-from-pr",
			Description: "Derive manual test cases from one PR.",
			Arguments: []mcp.PromptArg{argProject, {Name: "number", Description: "PR number", Required: true},
				{Name: "repo", Description: "owner/name, if the project has several repos"}},
			Render: func(a map[string]string) string {
				return fmt.Sprintf(`Call get_change with project=%q number=%q repo=%q.
From its title, type, linked issues and changed files, write test cases as a table: case, steps, expected result. Cover the happy path, the edge cases the code files suggest, and a regression check for each linked issue. Note which cases the PR's own test files already cover.`,
					a["project"], a["number"], a["repo"])
			},
		},
	}
}
