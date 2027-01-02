package tasks

import (
	"errors"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

func (e *env) createWithPrompt(t *testing.T, cur workspaces.Current, user, prompt, key string) string {
	t.Helper()
	id, err := e.s.Create(e.ctx, cur, user, CreateInput{Project: "app", Repo: "acme/app", Ref: "main",
		Message: &MessageInput{Body: prompt, Key: key}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) agent(t *testing.T, cur workspaces.Current, user, id string) *TaskAgent {
	t.Helper()
	d, err := e.s.Get(e.ctx, cur, user, id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Agent
}

func TestKeyChoiceAndStatus(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)

	// A plain preview has no agent; a prompt without any key needs one.
	plain := e.create(t, e.owner, e.alice, "")
	if d, _ := e.s.Get(e.ctx, e.owner, e.alice, plain); d.Agent != nil || !d.CanMessage {
		t.Fatalf("plain task: %+v", d)
	}
	id := e.createWithPrompt(t, e.member, e.bob, "hello", "")
	if a := e.agent(t, e.member, e.bob, id); a == nil || a.Provider != "claude" || a.Key != nil || a.Status != "needs_you" ||
		a.NeedsYou != "Choose a Claude API key, or add one in Settings → Coding agents." || a.HasSession {
		t.Fatalf("no key: %+v", a)
	}

	// The workspace key is chosen when bob has none of his own; his personal
	// key wins once he has one, unless the task's current key is still usable.
	ws := e.key(t, e.owner, e.alice, "team", true, func(in *KeyInput) { in.Limits.Models = []string{"claude-opus-4-5", "claude-sonnet-4-5"} })
	if _, err := e.s.SendMessage(e.ctx, e.member, e.bob, id, MessageInput{Body: "again"}); err != nil {
		t.Fatal(err)
	}
	a := e.agent(t, e.member, e.bob, id)
	if a.Key == nil || a.Key.ID != ws.ID || a.Key.Scope != "workspace" || a.Model != "claude-opus-4-5" || a.Status != "working" {
		t.Fatalf("workspace key chosen: %+v", a)
	}
	own := e.key(t, e.member, e.bob, "own", false, nil)
	if _, err := e.s.SendMessage(e.ctx, e.member, e.bob, id, MessageInput{Body: "keep", Model: "claude-sonnet-4-5"}); err != nil {
		t.Fatal(err)
	}
	if a := e.agent(t, e.member, e.bob, id); a.Key.ID != ws.ID || a.Model != "claude-sonnet-4-5" {
		t.Fatalf("current key kept: %+v", a)
	}
	if _, err := e.s.SendMessage(e.ctx, e.member, e.bob, id, MessageInput{Body: "mine", Key: own.ID}); err != nil {
		t.Fatal(err)
	}
	if a := e.agent(t, e.member, e.bob, id); a.Key.ID != own.ID || a.Key.Scope != "personal" {
		t.Fatalf("requested key: %+v", a)
	}

	// Someone else's personal key, a paused key or a key of another project
	// cannot be requested.
	alices := e.key(t, e.owner, e.alice, "alices", false, nil)
	paused := e.key(t, e.member, e.bob, "paused", false, nil)
	yes := true
	if _, err := e.s.UpdateKey(e.ctx, e.member, e.bob, paused.ID, KeyPatch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.projects.Save(e.ctx, e.team, manifest.Project{Slug: "site", Name: "Site"}, false); err != nil {
		t.Fatal(err)
	}
	elsewhere := e.key(t, e.member, e.bob, "elsewhere", false, func(in *KeyInput) { in.Projects = []string{"site"} })
	for name, key := range map[string]string{"alice's": alices.ID, "paused": paused.ID, "other project": elsewhere.ID} {
		if _, err := e.s.SendMessage(e.ctx, e.member, e.bob, id, MessageInput{Body: "x", Key: key}); !errors.Is(err, errNoKey) {
			t.Errorf("%s key: %v", name, err)
		}
	}

	// A key restricted away from the project, and a failure for a limit.
	dbtest.Exec(t, e.pool, `UPDATE agent_keys SET project_ids = (SELECT array_agg(id) FROM projects WHERE slug = 'site') WHERE id = $1`, own.ID)
	if a := e.agent(t, e.member, e.bob, id); a.Status != "needs_you" || a.NeedsYou != "The key own is not allowed for this project." {
		t.Fatalf("restricted key: %+v", a)
	}
	dbtest.Exec(t, e.pool, `UPDATE tasks SET agent_key_id = $2 WHERE id = $1`, id, ws.ID)
	dbtest.Exec(t, e.pool, `UPDATE task_messages SET status = 'failed', reason = 'limit', detail = 'Day limit reached.' WHERE task_id = $1`, id)
	if a := e.agent(t, e.member, e.bob, id); a.Status != "needs_you" || a.NeedsYou != "Day limit reached." {
		t.Fatalf("limit: %+v", a)
	}
	dbtest.Exec(t, e.pool, `UPDATE task_messages SET reason = '' WHERE task_id = $1`, id)
	if a := e.agent(t, e.member, e.bob, id); a.Status != "idle" {
		t.Fatalf("agent failure is idle: %+v", a)
	}
}

func TestMessagesAndStop(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "r")
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	e.key(t, e.owner, e.alice, "team", true, nil)
	id := e.createWithPrompt(t, e.owner, e.alice, "first", "")

	// bob sees alice's task but may not talk to its agent.
	if d, _ := e.s.Get(e.ctx, e.member, e.bob, id); d.CanMessage {
		t.Fatal("member can message another's task")
	}
	if _, err := e.s.SendMessage(e.ctx, e.member, e.bob, id, MessageInput{Body: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member message: %v", err)
	}
	if err := e.s.Stop(e.ctx, e.member, e.bob, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member stop: %v", err)
	}
	carol := workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
	if _, err := e.s.ListMessages(e.ctx, carol, e.carol, id, pagination.Params{Limit: 50}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace list: %v", err)
	}
	// An owner may message any visible task.
	if _, err := e.s.SendMessage(e.ctx, workspaces.Current{ID: e.team, Role: workspaces.RoleAdmin}, e.alice, id, MessageInput{Body: "second"}); err != nil {
		t.Fatal(err)
	}
	for range runnerapi.MaxQueuedMessages - 2 {
		if _, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "more"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "too many"}); !errors.Is(err, errQueueFull) {
		t.Fatalf("21st queued: %v", err)
	}
	page, err := e.s.ListMessages(e.ctx, e.member, e.bob, id, pagination.Params{Limit: 2})
	if err != nil || len(page.Items) != 2 || page.Items[0].Body != "more" || page.NextCursor == "" || page.Items[0].User.Login != "alice" {
		t.Fatalf("messages: %+v %v", page, err)
	}

	// The runner gets the queued messages, oldest first; stop empties them.
	task := e.poll(t, a, 1).Tasks[0]
	if task.Agent == nil || len(task.Agent.Messages) != runnerapi.MaxQueuedMessages || task.Agent.Messages[0].Body != "first" || task.Agent.Key == nil {
		t.Fatalf("poll agent: %+v", task.Agent)
	}
	first := task.Agent.Messages[0].ID
	if err := e.s.ReportMessage(e.ctx, a, id, first, runnerapi.MessageReport{Status: runnerapi.MessageRunning}); err != nil {
		t.Fatal(err)
	}
	g := generation(t, e, id)
	if err := e.s.Stop(e.ctx, e.owner, e.alice, id); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Stop(e.ctx, e.owner, e.alice, id); err != nil || generation(t, e, id) <= g {
		t.Fatalf("stop twice: %v", err)
	}
	if task := e.poll(t, a, 1).Tasks[0]; len(task.Agent.Messages) != 0 {
		t.Fatalf("stopped messages still listed: %+v", task.Agent.Messages)
	}
	// A late report of the stopped turn keeps its events but not its status.
	if err := e.s.ReportMessage(e.ctx, a, id, first, runnerapi.MessageReport{Status: runnerapi.MessageDone, Session: "s-1",
		Events: []runnerapi.AgentEvent{event(0, "message")}}); err != nil {
		t.Fatal(err)
	}
	var status string
	var events int
	if err := e.pool.QueryRow(e.ctx, `SELECT status, (SELECT count(*) FROM task_agent_events WHERE message_id = $1) FROM task_messages WHERE id = $1`,
		first).Scan(&status, &events); err != nil || status != "stopped" || events != 1 {
		t.Fatalf("late report: %s %d %v", status, events, err)
	}
	if a := e.agent(t, e.owner, e.alice, id); a.Status != "idle" || !a.HasSession {
		t.Fatalf("after stop: %+v", a)
	}

	// A task being deleted takes no messages.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "x"}); !errors.Is(err, errTaskDeleting) {
		t.Fatalf("message to a deleted task: %v", err)
	}
}
