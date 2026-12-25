package tasks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

func workspacesOwner(id string) workspaces.Current {
	return workspaces.Current{ID: id, Role: workspaces.RoleOwner}
}

func event(i int, kind string) runnerapi.AgentEvent {
	return runnerapi.AgentEvent{Index: i, At: time.Now(), Event: coding.Event{Kind: kind, Text: "e" + strings.Repeat("!", i)}}
}

func TestRunnerAgentKeyAndReports(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	k := e.key(t, e.owner, e.alice, "team", true, func(in *KeyInput) { in.Limits.TaskTokens = 100 })
	id := e.createWithPrompt(t, e.owner, e.alice, "go", "")
	task := e.poll(t, a, 1).Tasks[0]
	ag := task.Agent
	if ag == nil || ag.Provider != "claude" || ag.Key == nil || ag.Key.ID != k.ID || ag.Key.Version != 1 || len(ag.Messages) != 1 || ag.Messages[0].Status != "queued" {
		t.Fatalf("poll agent: %+v", ag)
	}
	msg := ag.Messages[0].ID

	// The key goes only to the task's runner, for the task's key.
	if _, err := e.s.RunnerAgentKey(e.ctx, b, id, runnerapi.AgentKeyRequest{KeyID: k.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner: %v", err)
	}
	var conflict errConflict
	if _, err := e.s.RunnerAgentKey(e.ctx, a, id, runnerapi.AgentKeyRequest{KeyID: "00000000-0000-0000-0000-000000000000"}); !errors.As(err, &conflict) {
		t.Fatalf("other key: %v", err)
	}
	resp, err := e.s.RunnerAgentKey(e.ctx, a, id, runnerapi.AgentKeyRequest{KeyID: k.ID})
	if err != nil || resp.Value != keyValue("team") || resp.Version != 1 || resp.Limits.TaskTokens != 100 || resp.Limits.Models == nil || resp.Provider != "claude" {
		t.Fatalf("key: %+v %v", resp.Limits, err)
	}

	// Events: a repeated index is ignored; status moves queued → running → done.
	if err := e.s.ReportMessage(e.ctx, b, id, msg, runnerapi.MessageReport{Status: "running"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's report: %v", err)
	}
	for name, rep := range map[string]runnerapi.MessageReport{
		"bad kind":   {Events: []runnerapi.AgentEvent{event(0, "question")}},
		"old event":  {Events: []runnerapi.AgentEvent{{Index: 0, At: time.Now().Add(-25 * time.Hour), Event: coding.Event{Kind: "raw"}}}},
		"negative":   {Events: []runnerapi.AgentEvent{{Index: -1, At: time.Now(), Event: coding.Event{Kind: "raw"}}}},
		"big event":  {Events: []runnerapi.AgentEvent{{Index: 0, At: time.Now(), Event: coding.Event{Kind: "raw", Text: strings.Repeat("x", 70<<10)}}}},
		"bad reason": {Status: "done", Reason: "limit"},
		"nul event":  {Events: []runnerapi.AgentEvent{{Index: 0, At: time.Now(), Event: coding.Event{Kind: "tool_finished", Output: "bin\x00ary"}}}},
		"nul detail": {Status: "running", Detail: "a\x00b"},
		"stopped":    {Status: "stopped"},
	} {
		var bad errBadReport
		if err := e.s.ReportMessage(e.ctx, a, id, msg, rep); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	report := func(rep runnerapi.MessageReport) {
		t.Helper()
		if err := e.s.ReportMessage(e.ctx, a, id, msg, rep); err != nil {
			t.Fatal(err)
		}
	}
	report(runnerapi.MessageReport{Status: "running", Session: "sess-1", Events: []runnerapi.AgentEvent{event(0, "started"), event(1, "message")}})
	// A message still running tells a re-run where its events go on.
	if m := e.poll(t, a, 1).Tasks[0].Agent.Messages[0]; m.Status != "running" || m.Events != 2 {
		t.Fatalf("running message %+v", m)
	}
	report(runnerapi.MessageReport{Events: []runnerapi.AgentEvent{event(1, "raw"), event(2, "tool_started")}})
	report(runnerapi.MessageReport{Status: "running"}) // repeated: ignored
	report(runnerapi.MessageReport{Status: "done", Events: []runnerapi.AgentEvent{event(3, "turn_finished")}})
	report(runnerapi.MessageReport{Status: "failed", Reason: "key", Detail: "late"}) // after done: ignored
	var kinds []string
	if err := e.pool.QueryRow(e.ctx, `SELECT array_agg(kind ORDER BY idx) FROM task_agent_events WHERE message_id = $1`, msg).Scan(&kinds); err != nil ||
		strings.Join(kinds, ",") != "started,message,tool_started,turn_finished" {
		t.Fatalf("events %v %v", kinds, err)
	}
	var status, detail, session string
	var started, finished bool
	if err := e.pool.QueryRow(e.ctx,
		`SELECT m.status, m.detail, t.agent_session, m.started_at IS NOT NULL, m.finished_at IS NOT NULL
		 FROM task_messages m JOIN tasks t ON t.id = m.task_id WHERE m.id = $1`, msg).Scan(&status, &detail, &session, &started, &finished); err != nil ||
		status != "done" || detail != "" || session != "sess-1" || !started || !finished {
		t.Fatalf("message %s %q %s %v %v %v", status, detail, session, started, finished, err)
	}

	// Usage adds up per key, person, model and day.
	usage := runnerapi.UsageReport{Items: []runnerapi.UsageItem{
		{KeyID: k.ID, MessageID: msg, Model: "claude-sonnet-4-5", Requests: 1, InputTokens: 10, OutputTokens: 2},
		{KeyID: k.ID, MessageID: msg, Model: "claude-sonnet-4-5", Requests: 2, InputTokens: 5, OutputTokens: 3},
	}}
	for range 2 {
		if err := e.s.ReportUsage(e.ctx, a, id, usage); err != nil {
			t.Fatal(err)
		}
	}
	var rows, reqs, tokens int64
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*), sum(requests), sum(input_tokens + output_tokens) FROM agent_usage WHERE key_id = $1 AND user_id = $2`,
		k.ID, e.alice).Scan(&rows, &reqs, &tokens); err != nil || rows != 1 || reqs != 6 || tokens != 40 {
		t.Fatalf("usage rows %d requests %d tokens %d %v", rows, reqs, tokens, err)
	}
	if resp, _ := e.s.RunnerAgentKey(e.ctx, a, id, runnerapi.AgentKeyRequest{KeyID: k.ID}); resp.UsedByTask != 40 || resp.UsedToday != 40 {
		t.Fatalf("used %d / %d", resp.UsedByTask, resp.UsedToday)
	}
	carolKey := e.key(t, workspacesOwner(e.other), e.carol, "carols", true, nil)
	other := e.create(t, e.owner, e.alice, "")
	var otherMsg int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO task_messages (task_id, user_id, body) VALUES ($1, $2, 'x') RETURNING id`, other, e.alice).Scan(&otherMsg); err != nil {
		t.Fatal(err)
	}
	// Items of a key or message that is not the task's (deleted since the
	// turn) are skipped; the rest of the report is stored.
	if err := e.s.ReportUsage(e.ctx, a, id, runnerapi.UsageReport{Items: []runnerapi.UsageItem{
		{KeyID: carolKey.ID, MessageID: msg, Model: "m", Requests: 1},
		{KeyID: k.ID, MessageID: otherMsg, Model: "m", Requests: 1},
		{KeyID: "00000000-0000-0000-0000-000000000000", MessageID: msg, Model: "m", Requests: 1},
		{KeyID: k.ID, MessageID: msg, Model: "m", Requests: 1, InputTokens: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*), sum(requests) FROM agent_usage WHERE task_id = $1`, id).Scan(&rows, &reqs); err != nil || rows != 2 || reqs != 7 {
		t.Fatalf("usage rows %d requests %d %v", rows, reqs, err)
	}
	for name, it := range map[string]runnerapi.UsageItem{
		"negative":  {KeyID: k.ID, MessageID: msg, Model: "m", Requests: -1},
		"bad model": {KeyID: k.ID, MessageID: msg, Model: "a b"},
	} {
		var bad errBadReport
		if err := e.s.ReportUsage(e.ctx, a, id, runnerapi.UsageReport{Items: []runnerapi.UsageItem{it}}); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := e.s.ReportMessage(e.ctx, a, id, otherMsg, runnerapi.MessageReport{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other task's message: %v", err)
	}

	// A paused key is not handed out, in the poll or on request.
	yes := true
	if _, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if task := e.poll(t, a, 2).Tasks[0]; task.Agent.Key != nil {
		t.Fatalf("paused key in poll: %+v", task.Agent.Key)
	}
	if _, err := e.s.RunnerAgentKey(e.ctx, a, id, runnerapi.AgentKeyRequest{KeyID: k.ID}); !errors.As(err, &conflict) {
		t.Fatalf("paused key fetched: %v", err)
	}
	// A personal key is handed out only for its owner's task.
	bobs := e.key(t, e.member, e.bob, "bobs", false, nil)
	dbtest.Exec(t, e.pool, `UPDATE tasks SET agent_key_id = $2 WHERE id = $1`, id, bobs.ID)
	if task := e.poll(t, a, 2).Tasks[0]; task.Agent.Key != nil {
		t.Fatalf("bob's key handed out for alice's task: %+v", task.Agent.Key)
	}
	if _, err := e.s.RunnerAgentKey(e.ctx, a, id, runnerapi.AgentKeyRequest{KeyID: bobs.ID}); !errors.As(err, &conflict) {
		t.Fatalf("bob's key fetched: %v", err)
	}
}

func TestEventStream(t *testing.T) {
	e := setup(t)
	defer func(every time.Duration) { streamEvery = every }(streamEvery)
	streamEvery = 20 * time.Millisecond
	a, _ := e.runner(t, e.owner, "a")
	e.key(t, e.owner, e.alice, "team", true, nil)
	id := e.createWithPrompt(t, e.owner, e.alice, "go", "")
	msg := e.poll(t, a, 1).Tasks[0].Agent.Messages[0].ID
	if err := e.s.ReportMessage(e.ctx, a, id, msg, runnerapi.MessageReport{Status: "running",
		Events: []runnerapi.AgentEvent{event(0, "started"), event(1, "message")}}); err != nil {
		t.Fatal(err)
	}
	var firstEvent int64
	if err := e.pool.QueryRow(e.ctx, `SELECT min(id) FROM task_agent_events WHERE message_id = $1`, msg).Scan(&firstEvent); err != nil {
		t.Fatal(err)
	}

	run := func(lastEventID int64, during func()) string {
		t.Helper()
		var buf bytes.Buffer
		out := sse{w: &buf, flush: func() error { return nil }, deadline: func() {}}
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- e.s.stream(ctx, out, e.team, e.alice, id, lastEventID) }()
		during()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	finish := func() {
		time.Sleep(60 * time.Millisecond)
		if err := e.s.ReportMessage(e.ctx, a, id, msg, runnerapi.MessageReport{Status: "done",
			Events: []runnerapi.AgentEvent{event(2, "turn_finished")}}); err != nil {
			t.Error(err)
		}
		time.Sleep(60 * time.Millisecond)
		if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
			t.Error(err)
		}
		if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "closed"}); err != nil {
			t.Error(err)
		}
	}
	body := run(0, finish)
	for _, want := range []string{`event: agent` + "\n" + `id: `, `"kind":"started"`, `"kind":"turn_finished"`, `"status":"running"`, `"status":"done"`, "event: end\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("stream lacks %q:\n%s", want, body)
		}
	}
	if strings.Index(body, `"kind":"started"`) > strings.Index(body, `"kind":"message"`) {
		t.Errorf("events out of order:\n%s", body)
	}
	// Resuming after the first event skips it.
	body = run(firstEvent, func() {})
	if strings.Contains(body, `"kind":"started"`) || !strings.Contains(body, `"kind":"message"`) || !strings.HasSuffix(body, "event: end\ndata: {}\n\n") {
		t.Errorf("resumed stream:\n%s", body)
	}
	// Another workspace's owner gets nothing of this task (security §5.2 item 1).
	var other bytes.Buffer
	if err := e.s.stream(e.ctx, sse{w: &other, flush: func() error { return nil }, deadline: func() {}}, e.otherOwner().ID, e.carol, id, 0); err != nil || other.Len() != 0 {
		t.Errorf("stream for another workspace: %v\n%s", err, other.String())
	}
	// A removed member gets nothing more.
	dbtest.Exec(t, e.pool, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, e.team, e.alice)
	if body := run(0, func() {}); body != "" {
		t.Errorf("stream for a removed member:\n%s", body)
	}
}

func TestRunnerAgentRoutes(t *testing.T) {
	e := setup(t)
	a, token := e.runner(t, e.owner, "a")
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	id := e.createWithPrompt(t, e.owner, e.alice, "go", "")
	msg := e.poll(t, a, 1).Tasks[0].Agent.Messages[0].ID
	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	path := func(p string, m int64) string {
		return strings.NewReplacer("{id}", id, "{message}", strconv.FormatInt(m, 10)).Replace(p)
	}
	for name, c := range map[string]struct {
		path, body string
		status     int
		contains   string
	}{
		"key":         {path(runnerapi.PathAgentKey, 0), `{"key_id":"` + k.ID + `"}`, 200, keyValue("team")},
		"key unknown": {path(runnerapi.PathAgentKey, 0), `{"key_id":"` + k.ID + `","x":1}`, 400, "x"},
		"message":     {path(runnerapi.PathMessage, msg), `{"status":"running","events":[]}`, 204, ""},
		"no message":  {path(runnerapi.PathMessage, msg+100), `{}`, 404, ""},
		"bad message": {strings.Replace(path(runnerapi.PathMessage, 0), "/0", "/x", 1), `{}`, 404, ""},
		"usage":       {path(runnerapi.PathUsage, 0), `{"items":[{"key_id":"` + k.ID + `","message_id":` + strconv.FormatInt(msg, 10) + `,"model":"m","requests":1,"input_tokens":1,"output_tokens":1}]}`, 204, ""},
		"usage empty": {path(runnerapi.PathUsage, 0), `{"items":[]}`, 400, "items"},
	} {
		req, _ := http.NewRequest("POST", srv.URL+c.path, strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.status || !strings.Contains(string(b), c.contains) {
			t.Errorf("%s: %d %s", name, resp.StatusCode, b)
		}
	}
}
