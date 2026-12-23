package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Bounds of task_status (contracts m4 §7).
const (
	statusMessages = 5
	statusEvents   = 10
	statusBodyMax  = 500
)

// taskErrs are the HTTP API's sentences for the errors a model can act on
// (tasks.errSpecs); a field error is "<field>: <message>".
var taskErrs = []struct {
	err error
	msg string
}{
	{tasks.ErrNoRunner, "This workspace has no runner yet. Add one in Settings → Runners."},
	{tasks.ErrNoRef, "ref: No such branch or tag on GitHub."},
	{tasks.ErrRepoNotInProject, "repo: This repo is not part of the project."},
	{tasks.ErrNoProject, "project: No such project."},
	{tasks.ErrForbidden, "Your role in this workspace does not allow that."},
	{github.ErrUnauthorized, "GitHub rejected your token. Sign in again."},
	{github.ErrForbidden, "shiplog cannot read this repo on GitHub."},
}

// taskErr turns a tasks error into a message for the model; an unknown
// error stays internal. id names the task for ErrNotFound.
func taskErr(err error, id string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, tasks.ErrNotFound) {
		return mcp.Errorf("no task " + id)
	}
	if errors.Is(err, tasks.ErrQueueFull) {
		return mcp.Errorf(err.Error()) // the person's queue count, as the API says it
	}
	var fe *plan.FieldError
	if errors.As(err, &fe) {
		return mcp.Errorf(fe.Field + ": " + fe.Message)
	}
	for _, e := range taskErrs {
		if errors.Is(err, e.err) {
			return mcp.Errorf(e.msg)
		}
	}
	return err
}

// current builds the subject's workspace with its role and refreshes the
// user's mirrored GitHub access.
func (t *tools) current(ctx context.Context, subject string) (workspaces.Current, string, error) {
	userID, wsID := users.MCPSubject(subject)
	w, err := t.workspaces.Get(ctx, userID, wsID)
	if errors.Is(err, workspaces.ErrNotFound) {
		return workspaces.Current{}, "", mcp.Errorf("this token's workspace no longer includes you; create a new token")
	}
	if err != nil {
		return workspaces.Current{}, "", fmt.Errorf("mcptools: workspace: %w", err)
	}
	t.workspaces.RefreshAccess(ctx, wsID, userID)
	return workspaces.Current{ID: w.ID, Name: w.Name, Role: w.Role, Personal: w.Personal}, userID, nil
}

// pick re-encodes v and keeps the named JSON keys, null for a key v lacks.
func pick(v any, keys ...string) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("mcptools: encode: %w", err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("mcptools: decode: %w", err)
	}
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if r, ok := all[k]; ok {
			out[k] = r
		} else {
			out[k] = nil
		}
	}
	return out, nil
}

// cutUTF8 keeps at most n bytes of s without splitting a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// validRef mirrors the HTTP API's ref check: the ref goes into GitHub URL
// paths, so ".." and the characters git forbids are refused here.
// ponytail: copy of tasks.validRef (unexported); delete it once tasks
// exports the check or Service.Create validates refs itself.
func validRef(s string) bool {
	if s == "" || len(s) > 255 || strings.Contains(s, "..") || strings.Contains(s, "@{") ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") ||
		strings.HasSuffix(s, ".lock") || strings.HasSuffix(s, ".") || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c == 0x7f || strings.ContainsRune(`~^:?*[\`, c) || unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

// validTemplate is "" (none), a template id or "builtin:<slug>".
func validTemplate(s string) bool {
	if s == "" || users.ValidUUID(s) {
		return true
	}
	slug, ok := strings.CutPrefix(s, "builtin:")
	return ok && manifest.ValidSlug(slug)
}

// message checks a message body and model the way the HTTP API does.
func message(field, body, model string) (*tasks.MessageInput, error) {
	if body == "" || len(body) > coding.MaxPrompt || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return nil, mcp.Errorf(fmt.Sprintf("%s: Write 1 to %d bytes of text.", field, coding.MaxPrompt))
	}
	if model != "" && !coding.ValidModel(model) {
		return nil, mcp.Errorf("model: Use the model's API name.")
	}
	return &tasks.MessageInput{Body: body, Model: model}, nil
}

type createArgs struct {
	Project        string          `json:"project"`
	Prompt         string          `json:"prompt"`
	Repo           string          `json:"repo"`
	Ref            string          `json:"ref"`
	Title          string          `json:"title"`
	Template       string          `json:"template"`
	Settings       json.RawMessage `json:"settings"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// createInput checks create_task's arguments; repo and ref may still be
// empty (filled from the project by fillRepoRef).
func createInput(raw json.RawMessage) (tasks.CreateInput, error) {
	var a createArgs
	if err := decode(raw, &a); err != nil {
		return tasks.CreateInput{}, err
	}
	in := tasks.CreateInput{
		Project: strings.TrimSpace(a.Project), Repo: strings.TrimSpace(a.Repo), Ref: strings.TrimSpace(a.Ref),
		Title: strings.TrimSpace(a.Title), Template: strings.TrimSpace(a.Template), IdempotencyKey: a.IdempotencyKey,
	}
	switch {
	case !manifest.ValidSlug(in.Project):
		return in, mcp.Errorf("project must be a slug from list_projects")
	case in.Repo != "" && !manifest.ValidRepo(in.Repo):
		return in, mcp.Errorf("repo: Choose a repo as owner/name.")
	case in.Ref != "" && !validRef(in.Ref):
		return in, mcp.Errorf("ref: Enter a branch or tag.")
	case utf8.RuneCountInString(in.Title) > 200 || !utf8.ValidString(in.Title):
		return in, mcp.Errorf("title: Use at most 200 characters.")
	case !validTemplate(in.Template):
		return in, mcp.Errorf(`template: Use "", a template id or builtin:<slug>.`)
	case len(in.IdempotencyKey) > 100:
		return in, mcp.Errorf("idempotency_key: Use at most 100 characters.")
	}
	msg, err := message("prompt", a.Prompt, "")
	if err != nil {
		return in, err
	}
	in.Message = msg
	if in.Settings, err = plan.ParseLayer(a.Settings); err != nil {
		return in, taskErr(err, "")
	}
	return in, nil
}

// fillRepoRef picks the project's only repo when repo is empty and the
// repo's default branch when ref is empty.
func fillRepoRef(p projects.Project, in *tasks.CreateInput) error {
	if in.Repo == "" {
		if len(p.Repos) != 1 {
			return mcp.Errorf("repo: This project has several repos; say which one.")
		}
		in.Repo = p.Repos[0].FullName
	}
	if in.Ref != "" {
		return nil
	}
	for _, r := range p.Repos {
		if strings.EqualFold(r.FullName, in.Repo) {
			if r.DefaultBranch == "" {
				return mcp.Errorf("ref: The repo's default branch is not known yet; sync the project or pass ref.")
			}
			in.Ref = r.DefaultBranch
			return nil
		}
	}
	return taskErr(tasks.ErrRepoNotInProject, "")
}

func (t *tools) createTask(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	in, err := createInput(raw)
	if err != nil {
		return nil, err
	}
	cur, uid, err := t.current(ctx, subject)
	if err != nil {
		return nil, err
	}
	if in.Repo == "" || in.Ref == "" {
		p, err := t.projects.Get(ctx, cur.ID, uid, in.Project)
		if errors.Is(err, projects.ErrNotFound) {
			return nil, mcp.Errorf(fmt.Sprintf("no project %q; call list_projects", in.Project))
		}
		if err != nil {
			return nil, fmt.Errorf("mcptools: project: %w", err)
		}
		if err := fillRepoRef(p, &in); err != nil {
			return nil, err
		}
	}
	id, err := t.tasks.Create(ctx, cur, uid, in)
	if err != nil {
		return nil, taskErr(err, "")
	}
	d, err := t.tasks.Get(ctx, cur, uid, id)
	if err != nil {
		return nil, taskErr(err, id)
	}
	return pick(d, "id", "number", "title", "state", "detail", "settings", "sources")
}

// taskID decodes a task id argument.
func taskID(id string) (string, error) {
	if !users.ValidUUID(id) {
		return "", mcp.Errorf("task must be a task id (uuid)")
	}
	return strings.ToLower(id), nil
}

func (t *tools) taskStatus(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Task string `json:"task"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	id, err := taskID(a.Task)
	if err != nil {
		return nil, err
	}
	cur, uid, err := t.current(ctx, subject)
	if err != nil {
		return nil, err
	}
	d, err := t.tasks.Get(ctx, cur, uid, id)
	if err != nil {
		return nil, taskErr(err, id)
	}
	page, err := t.tasks.ListMessages(ctx, cur, uid, id, pagination.Params{Limit: statusMessages})
	if err != nil {
		return nil, taskErr(err, id)
	}
	out, err := pick(d, "id", "number", "title", "state", "detail", "preview_url", "type", "template", "choices")
	if err != nil {
		return nil, err
	}
	msgs := make([]map[string]any, 0, len(page.Items))
	for _, m := range page.Items {
		msgs = append(msgs, map[string]any{"id": m.ID, "status": m.Status, "body": cutUTF8(m.Body, statusBodyMax), "detail": m.Detail})
	}
	events := make([]string, 0, statusEvents)
	for _, e := range d.Events[max(0, len(d.Events)-statusEvents):] {
		events = append(events, e.At.UTC().Format("2006-01-02T15:04:05Z")+" "+e.Level+" "+e.Message)
	}
	out["messages"], out["events"] = msgs, events
	return out, nil
}

func (t *tools) sendTaskMessage(ctx context.Context, subject string, raw json.RawMessage) (any, error) {
	var a struct {
		Task  string `json:"task"`
		Body  string `json:"body"`
		Model string `json:"model"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	id, err := taskID(a.Task)
	if err != nil {
		return nil, err
	}
	msg, err := message("body", a.Body, strings.TrimSpace(a.Model))
	if err != nil {
		return nil, err
	}
	cur, uid, err := t.current(ctx, subject)
	if err != nil {
		return nil, err
	}
	m, err := t.tasks.SendMessage(ctx, cur, uid, id, *msg)
	if err != nil {
		return nil, taskErr(err, id)
	}
	return map[string]any{"id": m.ID, "status": m.Status}, nil
}
