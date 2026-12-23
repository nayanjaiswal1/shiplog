// Package mcptools exposes shiplog's read tools and prompts over MCP.
package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/releasenotes"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Instructions tells the model how the tools fit together.
const Instructions = `shiplog answers "what shipped, and is it tested and documented?" from synced GitHub history.
Start with list_projects. compare_releases(project, from, to) groups the PRs released in (from, to] by feature into new/changed/fixed/removed/other and lists gaps; every classification and link carries the rule that produced it, so quote the rule when a result looks surprising. get_change explains one PR; feature_status summarises one feature; release_notes writes a tag's engineering release notes (saved in shiplog, not published). Data is as fresh as the project's last sync.
create_task starts a preview task with a coding agent on a project's repo; poll task_status until its state is ready or failed (and the agent's messages are done), then send_task_message to steer it; the preview link opens only from the dashboard, while signed in.`

// Tools builds the tool list. Each token reads the workspace it was created
// in, and sees only the projects its owner can read on GitHub. ts serves
// the task tools (create_task, task_status, send_task_message; contracts
// m4 §7).
func Tools(ps *projects.Store, rp *report.Reports, ws *workspaces.Service, notes *releasenotes.Service, ts *tasks.Service) []mcp.Tool {
	t := &tools{projects: ps, reports: rp, workspaces: ws, notes: notes, tasks: ts}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	project := str("Project slug from list_projects.")
	from := str("Older version tag, e.g. v0.3.0 (exclusive).")
	to := str("Newer version tag, e.g. v0.4.0 (inclusive).")
	obj := func(props map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	}
	return []mcp.Tool{
		{
			Name:        "list_projects",
			Description: "List the shiplog projects of this token's workspace that you can read on GitHub, with their repos and last sync time. Paginated: pass next_cursor back as cursor.",
			InputSchema: obj(map[string]any{"cursor": str("next_cursor from the previous page.")}),
			Call:        t.listProjects,
		},
		{
			Name:        "compare_releases",
			Description: "What changed between two versions of a project: PRs per feature as new/changed/fixed/removed/other, unclassified PRs, CI at the newer tag, and gaps.",
			InputSchema: obj(map[string]any{"project": project, "from": from, "to": to}, "project", "from", "to"),
			Call:        t.compare,
		},
		{
			Name:        "get_change",
			Description: "One merged PR: type, feature, release and linked issues, each with the rule behind it, plus changed files by class (code/test/doc/config).",
			InputSchema: obj(map[string]any{
				"project": project,
				"number":  map[string]any{"type": "integer", "minimum": 1, "description": "PR number."},
				"repo":    str("owner/name; optional when the project has one repo."),
			}, "project", "number"),
			Call: t.getChange,
		},
		{
			Name:        "feature_status",
			Description: "Where a feature stands: first and latest release, tests and docs, open linked issues, newest PRs. Omit feature to list the project's feature keys.",
			InputSchema: obj(map[string]any{"project": project, "feature": str("Feature key, e.g. auth.")}, "project"),
			Call:        t.featureStatus,
		},
		{
			Name:        "find_gaps",
			Description: "Gaps between two versions: features changed without tests or docs, CI failing at the tag, issues still open after a fix, PRs without a type. Each gap lists its evidence.",
			InputSchema: obj(map[string]any{"project": project, "from": from, "to": to}, "project", "from", "to"),
			Call:        t.findGaps,
		},
		{
			Name: "release_notes",
			Description: "Engineering release notes for one version tag of one repo, compared with the previous version tag: PRs by category with links and authors, gaps, contributors. " +
				"Regenerates them from the synced facts and saves them in the project's history (shown on the project's release notes page); it does not publish to GitHub.",
			InputSchema: obj(map[string]any{
				"project": project,
				"tag":     str("Version tag, e.g. v0.4.0."),
				"repo":    str("owner/name; optional when the project has one repo."),
			}, "project", "tag"),
			Call: t.releaseNotes,
		},
		{
			Name: "create_task",
			Description: "Start a preview task: shiplog runs the repo at ref on a runner and gives the prompt to a coding agent. " +
				"Returns the task with its merged settings and where each came from. Repeat with the same idempotency_key to get the same task back.",
			InputSchema: obj(map[string]any{
				"project":         project,
				"prompt":          str("The first message for the coding agent."),
				"repo":            str("owner/name; optional when the project has one repo."),
				"ref":             str("Branch or tag; defaults to the repo's default branch."),
				"title":           str("Task title (at most 200 characters); defaults to ref."),
				"template":        str(`Template: "" for none, a template id, or builtin:<slug>.`),
				"settings":        map[string]any{"type": "object", "description": "The task's own settings layer, as the dashboard's Settings (type, data, memory_mib, disk_mib, env, agent, model, rules, prompt_before, prompt_after, labels, idle_minutes)."},
				"idempotency_key": str("At most 100 characters; the same key within 24 hours returns the first task."),
				"agent":           str("Coding agent: claude (default) or codex; the same as settings.agent."),
			}, "project", "prompt"),
			Call: t.createTask,
		},
		{
			Name:        "task_status",
			Description: "A task's state, preview link, type, template, pending choices, its last 5 agent messages and last 10 timeline lines.",
			InputSchema: obj(map[string]any{"task": str("Task id from create_task.")}, "task"),
			Call:        t.taskStatus,
		},
		{
			Name:        "send_task_message",
			Description: "Queue a message for a task's coding agent; it runs after the agent's current turn.",
			InputSchema: obj(map[string]any{
				"task":  str("Task id from create_task."),
				"body":  str("The message."),
				"model": str("Model API name for this message; omit for the task's."),
				"agent": str("claude or codex; omit for the task's. Another agent than the task's switches it: allowed only when no message is queued or running, and the new agent starts a new session with a summary of the task so far."),
			}, "task", "body"),
			Call: t.sendTaskMessage,
		},
	}
}

type tools struct {
	projects   *projects.Store
	reports    *report.Reports
	workspaces *workspaces.Service
	notes      *releasenotes.Service
	tasks      *tasks.Service
}

// scope resolves an MCP subject to its user and workspace and refreshes the
// user's mirrored GitHub access.
func (t *tools) scope(ctx context.Context, subject string) (userID, workspaceID string) {
	userID, workspaceID = users.MCPSubject(subject)
	t.workspaces.RefreshAccess(ctx, workspaceID, userID)
	return userID, workspaceID
}

func decode(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return mcp.Errorf("invalid arguments: " + err.Error())
	}
	return nil
}

func (t *tools) project(ctx context.Context, subject, slug string) (projects.Project, error) {
	if !manifest.ValidSlug(slug) {
		return projects.Project{}, mcp.Errorf("project must be a slug from list_projects")
	}
	uid, ws := t.scope(ctx, subject)
	p, err := t.projects.Get(ctx, ws, uid, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return p, mcp.Errorf(fmt.Sprintf("no project %q; call list_projects", slug))
	}
	return p, err
}

// toolErr turns a report input error into a message for the model.
func toolErr(err error) error {
	if errors.Is(err, report.ErrInput) {
		return mcp.Errorf(err.Error())
	}
	return err
}

func (t *tools) listProjects(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Cursor string `json:"cursor"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Cursor != "" && !manifest.ValidSlug(a.Cursor) {
		return nil, mcp.Errorf("invalid cursor")
	}
	uid, ws := t.scope(ctx, subject)
	items, next, err := t.projects.List(ctx, ws, uid, a.Cursor)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "next_cursor": next}, nil
}

type rangeArgs struct {
	Project string `json:"project"`
	From    string `json:"from"`
	To      string `json:"to"`
}

func (t *tools) compare(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a rangeArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p, err := t.project(ctx, subject, a.Project)
	if err != nil {
		return nil, err
	}
	res, err := t.reports.Compare(ctx, p, a.From, a.To)
	return res, toolErr(err)
}

func (t *tools) findGaps(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a rangeArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p, err := t.project(ctx, subject, a.Project)
	if err != nil {
		return nil, err
	}
	res, err := t.reports.Compare(ctx, p, a.From, a.To)
	if err != nil {
		return nil, toolErr(err)
	}
	return map[string]any{"project": res.Project, "from": res.From, "to": res.To, "gaps": res.Gaps, "summary": res.Summary}, nil
}

func (t *tools) getChange(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Project string `json:"project"`
		Repo    string `json:"repo"`
		Number  int    `json:"number"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Number < 1 {
		return nil, mcp.Errorf("number must be a PR number")
	}
	p, err := t.project(ctx, subject, a.Project)
	if err != nil {
		return nil, err
	}
	pr, err := t.reports.Change(ctx, p, a.Repo, a.Number)
	return pr, toolErr(err)
}

func (t *tools) featureStatus(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Project string `json:"project"`
		Feature string `json:"feature"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p, err := t.project(ctx, subject, a.Project)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Feature) == "" {
		keys, err := t.reports.Features(ctx, p)
		return map[string]any{"features": keys}, err
	}
	st, err := t.reports.Feature(ctx, p, a.Feature)
	return st, toolErr(err)
}

func (t *tools) releaseNotes(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Project string `json:"project"`
		Tag     string `json:"tag"`
		Repo    string `json:"repo"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p, err := t.project(ctx, subject, a.Project)
	if err != nil {
		return nil, err
	}
	repo, err := report.FindRepo(p, a.Repo)
	if err != nil {
		return nil, toolErr(err)
	}
	uid, _ := users.MCPSubject(subject)
	n, err := t.notes.Generate(ctx, p, repo, a.Tag, uid)
	if err != nil {
		return nil, toolErr(err)
	}
	return map[string]any{
		"repo": repo.FullName, "tag": n.Tag, "prev_tag": n.PrevTag, "markdown": n.Body,
		"published_at": n.PublishedAt, "release_url": n.ReleaseURL,
	}, nil
}
