package runner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/claude"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/gateway"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	keyV1 = "sk-ant-first-key-0123456789"
	keyV2 = "sk-ant-second-key-9876543210"
)

// agent is the fake API's milestone 2 part (under fakeAPI.mu).
type agent struct {
	keyValue    string
	keyVersion  int64
	keyLimits   runnerapi.AgentLimits
	usedByTask  int64
	keyConflict bool
	keyFetches  int
	msgs        []msgReport
	usage       []runnerapi.UsageItem
}

type msgReport struct {
	id  string
	rep runnerapi.MessageReport
}

func (f *fakeAPI) serveAgent(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/agent-key"):
		var req runnerapi.AgentKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.keyFetches++
		if f.keyConflict {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"paused"}`)
			return
		}
		l := f.keyLimits
		if l.Models == nil {
			l.Models = []string{}
		}
		_ = json.NewEncoder(w).Encode(runnerapi.AgentKeyResponse{KeyID: req.KeyID, Version: f.keyVersion, Provider: "claude",
			Value: f.keyValue, Limits: l, UsedByTask: f.usedByTask})
	case strings.HasSuffix(r.URL.Path, "/usage"):
		var rep runnerapi.UsageReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || len(rep.Items) == 0 {
			http.Error(w, "bad usage", http.StatusBadRequest)
			return
		}
		f.usage = append(f.usage, rep.Items...)
		w.WriteHeader(http.StatusNoContent)
	default:
		var rep runnerapi.MessageReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || !runnerapi.ValidMessageReport(rep) {
			http.Error(w, "bad report", http.StatusBadRequest)
			return
		}
		for _, e := range rep.Events {
			if b, _ := json.Marshal(e.Event); len(b) > runnerapi.MaxAgentEventBytes || !slices.Contains(coding.Kinds, e.Kind) {
				http.Error(w, "bad event", http.StatusBadRequest)
				return
			}
		}
		f.msgs = append(f.msgs, msgReport{id: r.PathValue("message"), rep: rep})
		w.WriteHeader(http.StatusNoContent)
	}
}

// statuses are the statuses reported for a message, in order.
func (f *fakeAPI) statuses(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, m := range f.msgs {
		if m.id == id && m.rep.Status != "" {
			out = append(out, m.rep.Status)
		}
	}
	return out
}

func (f *fakeAPI) final(id string) runnerapi.MessageReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.msgs) - 1; i >= 0; i-- {
		if f.msgs[i].id == id && f.msgs[i].rep.Status != "" {
			return f.msgs[i].rep
		}
	}
	return runnerapi.MessageReport{}
}

func (f *fakeAPI) events(id string) []runnerapi.AgentEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []runnerapi.AgentEvent
	for _, m := range f.msgs {
		if m.id == id {
			out = append(out, m.rep.Events...)
		}
	}
	return out
}

const sse = "event: message_start\n" +
	`data: {"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","usage":{"output_tokens":5}}` + "\n\n"

// model is the provider: it streams an answer, or holds it until cut.
type model struct {
	mu   sync.Mutex
	keys []string
	hold bool
	cut  chan struct{}
}

func (m *model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.keys = append(m.keys, r.Header.Get("x-api-key"))
	hold := m.hold
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	if hold {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(m.cut)
		return
	}
	_, _ = io.WriteString(w, sse)
}

func (m *model) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.keys)
}

// cli is the scripted agent container.
type cli struct {
	gw   string
	mu   sync.Mutex
	cmds [][]string
	ins  []string // stdin of each turn
	// kills record whether the turn's pass still worked when the kill ran.
	kills []int
	do    func(ctx context.Context, pass string, out io.Writer) int
	gits  [][]string // gitScript arguments, in order (milestone 5)
	work  string     // what the commit mode prints after HEAD
}

func (c *cli) exec(ctx context.Context, ns, svc string, e runtime.Exec) (int, error) {
	if ns != runtime.Namespace(inst, taskID) || svc != agentService {
		return -1, io.ErrUnexpectedEOF
	}
	if len(e.Command) == 3 && e.Command[2] == killScript {
		c.mu.Lock()
		pass := "" // a stop before the turn's exec started kills with no pass
		if len(c.ins) > 0 {
			pass = strings.SplitN(c.ins[len(c.ins)-1], "\n", 2)[0]
		}
		c.mu.Unlock()
		code, _ := callGateway(c.gw, pass, "claude-sonnet-4-5")
		c.mu.Lock()
		c.kills = append(c.kills, code)
		c.mu.Unlock()
		return 0, nil
	}
	if len(e.Command) > 5 && e.Command[2] == gitScript {
		if e.Stdin != nil {
			return -1, io.ErrUnexpectedEOF // git never gets input
		}
		c.mu.Lock()
		c.gits = append(c.gits, e.Command[4:])
		work := c.work
		c.mu.Unlock()
		switch e.Command[5] {
		case "commit":
			_, _ = io.WriteString(e.Stdout, workHead+"\n"+work)
		case "bundle":
			_, _ = io.WriteString(e.Stdout, bundleBody)
		}
		return 0, nil
	}
	in, _ := io.ReadAll(e.Stdin)
	c.mu.Lock()
	c.cmds = append(c.cmds, e.Command)
	c.ins = append(c.ins, string(in))
	do := c.do
	c.mu.Unlock()
	pass, _, _ := strings.Cut(string(in), "\n")
	code := do(ctx, pass, e.Stdout)
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	return code, nil
}

func (c *cli) turns() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.cmds)
}

func callGateway(base, pass, mdl string) (int, string) {
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(`{"model":"`+mdl+`","stream":true}`))
	req.Header.Set("x-api-key", pass)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func lines(out io.Writer, ls ...any) {
	for _, l := range ls {
		b, _ := json.Marshal(l)
		_, _ = out.Write(append(b, '\n'))
	}
}

func initLine(session string) map[string]any {
	return map[string]any{"type": "system", "subtype": "init", "session_id": session, "model": "claude-sonnet-4-5"}
}

func textLine(text string) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}}
}

func resultLine(text string, failed bool, session string) map[string]any {
	return map[string]any{"type": "result", "subtype": "success", "is_error": failed, "result": text, "session_id": session}
}

type agentEnv struct {
	r   *Runner
	api *fakeAPI
	rt  *fakeRuntime
	cli *cli
	mdl *model
}

func setupAgent(t *testing.T) agentEnv {
	t.Helper()
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.ready = true
	mdl := &model{cut: make(chan struct{})}
	ms := httptest.NewServer(mdl)
	t.Cleanup(ms.Close)
	gw := gateway.New(r.opt.API.Usage, nil)
	gs := httptest.NewServer(gw)
	t.Cleanup(gs.Close)
	r.opt.Agents = map[string]coding.Agent{"claude": claude.New(ms.URL)}
	r.opt.Gateway, r.opt.GatewayBase = gw, gs.URL
	r.opt.AgentImage, r.opt.AgentMemoryMiB = "agent:test", 1024
	r.turnTimeout, r.reportEvery = 10*time.Second, 20*time.Millisecond
	c := &cli{gw: gs.URL}
	rt.exec = c.exec
	api.keyValue, api.keyVersion = keyV1, 1
	return agentEnv{r: r, api: api, rt: rt, cli: c, mdl: mdl}
}

func agentTask(gen int64, key *runnerapi.AgentKeyRef, msgs ...runnerapi.AgentMessage) runnerapi.Task {
	t := pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, gen, hash(goodYAML))
	if msgs == nil {
		msgs = []runnerapi.AgentMessage{}
	}
	t.Agent = &runnerapi.AgentTask{Provider: "claude", Key: key, Messages: msgs}
	return t
}

func ref(v int64) *runnerapi.AgentKeyRef { return &runnerapi.AgentKeyRef{ID: "key-1", Version: v} }

func queued(id int64, body string) runnerapi.AgentMessage {
	return runnerapi.AgentMessage{ID: id, Body: body, Status: runnerapi.MessageQueued}
}

// blocked is a turn that runs until it is cut.
func blocked(ctx context.Context, _ string, out io.Writer) int {
	lines(out, initLine("sess-1"))
	<-ctx.Done()
	return -1
}

func TestTurnRunsAndResumes(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.cli.do = func(_ context.Context, pass string, out io.Writer) int {
		code, body := callGateway(e.cli.gw, pass, "claude-sonnet-4-5")
		if code != 200 || body != sse {
			return 3
		}
		lines(out, initLine("sess-1"), textLine("the pass is "+pass+" and the key "+keyV1), resultLine("Changed the title.", false, "sess-1"))
		return 0
	}
	feed(t, e.r, ctx, agentTask(2, ref(1), queued(1, "change the title")))
	eventually(t, "first turn done", func() bool { return equal(e.api.statuses("1"), []string{"running", "done"}) })

	// The agent service: no port, a persistent home, the gateway's address.
	spec := e.rt.ensured[len(e.rt.ensured)-1]
	ag := spec.Services[len(spec.Services)-1]
	if ag.Name != agentService || ag.Port != 0 || !ag.PersistentHome || ag.Image != "agent:test" || ag.MemoryMiB != 1024 ||
		ag.Env["ANTHROPIC_BASE_URL"] != e.cli.gw || ag.Run != "exec sleep infinity" {
		t.Fatalf("agent service %+v", ag)
	}
	// The pass only on stdin; the prompt after it.
	pass, prompt, _ := strings.Cut(e.cli.ins[0], "\n")
	cmd := strings.Join(e.cli.cmds[0], " ")
	if !strings.HasPrefix(pass, "slp_") || prompt != "change the title" || strings.Contains(cmd, pass) ||
		!strings.Contains(cmd, "IFS= read -r ANTHROPIC_API_KEY") || !strings.Contains(cmd, "env CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1") ||
		!strings.Contains(cmd, "claude -p --output-format stream-json") || !strings.Contains(cmd, "shiplog task #1") || strings.Contains(cmd, "--resume") {
		t.Fatalf("command %q", cmd)
	}
	// Events: indexed, redacted, the session reported.
	evs := e.api.events("1")
	if len(evs) != 3 || evs[0].Kind != coding.KindStarted || evs[2].Kind != coding.KindTurnFinished || evs[2].Index != 2 {
		t.Fatalf("events %+v", evs)
	}
	if txt := evs[1].Text; txt != "the pass is [secret agent pass] and the key [secret agent key]" {
		t.Fatalf("not redacted: %q", txt)
	}
	if e.api.final("1").Session != "sess-1" {
		t.Fatal("session not reported")
	}
	if got := e.mdl.seen(); len(got) != 1 || got[0] != keyV1 {
		t.Fatalf("upstream keys %v", got)
	}
	// Usage of the streamed answer, reported once.
	eventually(t, "usage", func() bool { e.api.mu.Lock(); defer e.api.mu.Unlock(); return len(e.api.usage) > 0 })
	e.r.opt.Gateway.Flush(ctx, taskID)
	e.api.mu.Lock()
	u := e.api.usage
	e.api.mu.Unlock()
	if len(u) != 1 || u[0] != (runnerapi.UsageItem{KeyID: "key-1", MessageID: 1, Model: "claude-sonnet-4-5", Requests: 1, InputTokens: 10, OutputTokens: 5}) {
		t.Fatalf("usage %+v", u)
	}

	// The next message: the poll still lists the first (no generation bump);
	// the key was replaced (version 2) and is fetched again.
	e.api.mu.Lock()
	e.api.keyValue, e.api.keyVersion = keyV2, 2
	e.api.mu.Unlock()
	feed(t, e.r, ctx, agentTask(3, ref(2), runnerapi.AgentMessage{ID: 1, Body: "change the title", Status: runnerapi.MessageRunning},
		queued(2, "now the footer")))
	eventually(t, "second turn done", func() bool { return equal(e.api.statuses("2"), []string{"running", "done"}) })
	if n := e.cli.turns(); n != 2 {
		t.Fatalf("%d turns; the first ran again", n)
	}
	if cmd := strings.Join(e.cli.cmds[1], " "); !strings.Contains(cmd, "--resume sess-1") {
		t.Fatalf("second command %q", cmd)
	}
	if got := e.mdl.seen(); len(got) != 2 || got[1] != keyV2 || e.api.keyFetches != 2 {
		t.Fatalf("upstream keys %v, %d fetches", got, e.api.keyFetches)
	}
	if strings.Contains(strings.Join(e.cli.cmds[1], " "), keyV2) || strings.Contains(e.cli.ins[1], keyV2) {
		t.Fatal("the key reached the container")
	}
}

func TestStopRevokesBeforeKill(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.mdl.hold = true
	inFlight := make(chan int, 1)
	e.cli.do = func(ctx context.Context, pass string, out io.Writer) int {
		lines(out, initLine("sess-1"))
		code, _ := callGateway(e.cli.gw, pass, "claude-sonnet-4-5")
		inFlight <- code
		<-ctx.Done()
		return -1
	}
	feed(t, e.r, ctx, agentTask(2, ref(1), queued(1, "work")))
	eventually(t, "request upstream", func() bool { return len(e.mdl.seen()) == 1 })
	feed(t, e.r, ctx, agentTask(3, ref(1))) // stopped: the message left the poll
	select {
	case <-e.mdl.cut:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request not cut")
	}
	<-inFlight
	eventually(t, "kill", func() bool { e.cli.mu.Lock(); defer e.cli.mu.Unlock(); return len(e.cli.kills) == 1 })
	if e.cli.kills[0] != http.StatusUnauthorized {
		t.Fatalf("the pass answered %d at kill time", e.cli.kills[0])
	}
	time.Sleep(50 * time.Millisecond)
	if got := e.api.statuses("1"); !equal(got, []string{"running"}) {
		t.Fatalf("a stopped message got statuses %v", got)
	}
	if evs := e.api.events("1"); len(evs) != 1 {
		t.Fatalf("events of the stopped turn %+v", evs)
	}
}

func TestKeyGoneFailsTurn(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.cli.do = blocked
	feed(t, e.r, ctx, agentTask(2, ref(1), queued(1, "work")))
	eventually(t, "running", func() bool { return equal(e.api.statuses("1"), []string{"running"}) })
	feed(t, e.r, ctx, agentTask(3, nil, runnerapi.AgentMessage{ID: 1, Body: "work", Status: runnerapi.MessageRunning}))
	eventually(t, "failed", func() bool { return equal(e.api.statuses("1"), []string{"running", "failed"}) })
	if f := e.api.final("1"); f.Reason != runnerapi.ReasonKey || f.Detail != "The key was paused or removed." {
		t.Fatalf("final %+v", f)
	}
	eventually(t, "kill", func() bool { e.cli.mu.Lock(); defer e.cli.mu.Unlock(); return len(e.cli.kills) == 1 })
	e.r.mu.Lock()
	keys := len(e.r.gwKeys)
	e.r.mu.Unlock()
	if keys != 0 {
		t.Fatal("the key stays in the gateway")
	}
}

func TestNoTurnWithoutKey(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.cli.do = blocked
	feed(t, e.r, ctx, agentTask(2, nil, queued(1, "work")))
	time.Sleep(100 * time.Millisecond)
	if e.cli.turns() != 0 || len(e.api.statuses("1")) != 0 || e.api.keyFetches != 0 {
		t.Fatal("a turn started without a usable key")
	}
	// A 409 on the key fetch fails the message with reason key.
	e.api.mu.Lock()
	e.api.keyConflict = true
	e.api.mu.Unlock()
	feed(t, e.r, ctx, agentTask(3, ref(1), queued(1, "work")))
	eventually(t, "failed", func() bool { return equal(e.api.statuses("1"), []string{"failed"}) })
	if f := e.api.final("1"); f.Reason != runnerapi.ReasonKey || e.cli.turns() != 0 {
		t.Fatalf("final %+v", f)
	}
}

func TestLimitsFailWithReason(t *testing.T) {
	for name, tc := range map[string]struct {
		limits runnerapi.AgentLimits
		used   int64
		model  string
		calls  int
		code   int // of the last call
		reason string
	}{
		"model not allowed":   {limits: runnerapi.AgentLimits{Models: []string{"claude-haiku-4-5"}}, model: "claude-sonnet-4-5", calls: 1, code: 403, reason: runnerapi.ReasonAgent},
		"requests per minute": {limits: runnerapi.AgentLimits{RequestsPerMinute: 1}, model: "claude-sonnet-4-5", calls: 2, code: 429, reason: runnerapi.ReasonLimit},
		"task tokens":         {limits: runnerapi.AgentLimits{TaskTokens: 100}, used: 100, model: "claude-sonnet-4-5", calls: 1, code: 429, reason: runnerapi.ReasonLimit},
	} {
		t.Run(name, func(t *testing.T) {
			e := setupAgent(t)
			ctx := testCtx(t)
			e.api.keyLimits, e.api.usedByTask = tc.limits, tc.used
			got := make(chan int, tc.calls)
			e.cli.do = func(_ context.Context, pass string, out io.Writer) int {
				var body string
				for i := 0; i < tc.calls; i++ {
					var code int
					code, body = callGateway(e.cli.gw, pass, tc.model)
					got <- code
				}
				lines(out, initLine("sess-1"), resultLine("API Error: "+body, true, "sess-1"))
				return 1
			}
			feed(t, e.r, ctx, agentTask(2, ref(1), queued(1, "work")))
			eventually(t, "failed", func() bool { return equal(e.api.statuses("1"), []string{"running", "failed"}) })
			var last int
			for i := 0; i < tc.calls; i++ {
				last = <-got
			}
			f := e.api.final("1")
			if last != tc.code || f.Reason != tc.reason || !strings.Contains(f.Detail, "shiplog:") {
				t.Fatalf("last call %d, final %+v", last, f)
			}
		})
	}
}

func TestTurnTimeout(t *testing.T) {
	e := setupAgent(t)
	e.r.turnTimeout = 100 * time.Millisecond
	e.cli.do = blocked
	feed(t, e.r, testCtx(t), agentTask(2, ref(1), queued(1, "work")))
	eventually(t, "failed", func() bool { return equal(e.api.statuses("1"), []string{"running", "failed"}) })
	if f := e.api.final("1"); f.Reason != runnerapi.ReasonAgent || f.Detail != "The turn ran longer than 100ms." {
		t.Fatalf("final %+v", f)
	}
}

func TestReservedAgentName(t *testing.T) {
	yml := strings.Replace(goodYAML, "  web:\n", "  shiplog-agent:\n    run: x\n    port: 1\n  web:\n", 1)
	r, api, _ := setup(t, repo(t, yml))
	feed(t, r, testCtx(t), pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(yml)))
	if s := api.states(); len(s) == 0 || s[len(s)-1] != runnerapi.StateFailed || api.last().Detail != errReserved.Error() {
		t.Fatalf("states %v, detail %q", s, api.last().Detail)
	}
}

func TestReadLinesCutsLongLine(t *testing.T) {
	long := strings.Repeat("x", maxLine+10)
	var got []coding.Event
	readLines(strings.NewReader("a\n"+long+"\nb"), func(l []byte) []coding.Event {
		return []coding.Event{{Kind: coding.KindMessage, Text: strings.TrimSpace(string(l))}}
	}, func(e []coding.Event) { got = append(got, e...) })
	if len(got) != 3 || got[0].Text != "a" || got[1].Kind != coding.KindRaw || len(got[1].Text) != maxLine || got[2].Text != "b" {
		t.Fatalf("%d events", len(got))
	}
}

// A secret is redacted before any cut: across the field limit, in a tool's
// raw JSON input with characters JSON escapes, and NUL never reaches the API.
func TestRedactBeforeCut(t *testing.T) {
	e := setupAgent(t)
	const key = `sk-ant-a&b"c<d>e\f-0123456789`
	e.api.keyValue = key
	e.cli.do = func(_ context.Context, _ string, out io.Writer) int {
		long := strings.Repeat("x", coding.MaxField-10) + key
		lines(out, initLine("sess-1"),
			map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "echo " + key}},
				map[string]any{"type": "server_new", "text": key},
			}}},
			map[string]any{"type": "user", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": long + "\x00bin"},
			}}},
			resultLine("ok", false, "sess-1"))
		return 0
	}
	feed(t, e.r, testCtx(t), agentTask(2, ref(1), queued(1, "go")))
	eventually(t, "done", func() bool { return equal(e.api.statuses("1"), []string{"running", "done"}) })
	evs := e.api.events("1")
	if len(evs) != 5 {
		t.Fatalf("events %+v", evs)
	}
	for _, ev := range evs {
		b, _ := json.Marshal(ev.Event)
		for _, part := range []string{"sk-ant-a", "0123456789", `\u0000`} {
			if strings.Contains(string(b), part) {
				t.Fatalf("%q shown in %s", part, b)
			}
		}
	}
	if !strings.Contains(evs[1].Input, "[secret agent key]") || !strings.Contains(evs[2].Text, "[secret agent key]") {
		t.Fatalf("not redacted: %q %q", evs[1].Input, evs[2].Text)
	}
}

// The stderr tail never starts with the end of a secret it cut.
func TestTailDropsCutSecret(t *testing.T) {
	const secret = "s3cr3t-value-0123456789"
	ts := &taskState{}
	ts.hide("s", secret)
	tl := tail{ts: ts}
	_, _ = tl.Write([]byte("aaa" + secret + strings.Repeat("y", stderrKeep+5) + secret + "z"))
	out := tl.String()
	if strings.Contains(out, secret[5:]) || !strings.HasSuffix(out, "[secret s]z") || len(out) > stderrKeep {
		t.Fatalf("tail %q", out)
	}
}

// A message run again after a restart numbers its events after the stored ones.
func TestRerunContinuesIndex(t *testing.T) {
	e := setupAgent(t)
	e.cli.do = func(_ context.Context, _ string, out io.Writer) int {
		lines(out, initLine("sess-1"), resultLine("ok", false, "sess-1"))
		return 0
	}
	m := runnerapi.AgentMessage{ID: 1, Body: "go", Status: runnerapi.MessageRunning, Events: 41}
	feed(t, e.r, testCtx(t), agentTask(2, ref(1), m))
	eventually(t, "done", func() bool { s := e.api.statuses("1"); return len(s) > 0 && s[len(s)-1] == "done" })
	if evs := e.api.events("1"); len(evs) != 2 || evs[0].Index != 41 || evs[1].Index != 42 {
		t.Fatalf("events %+v", evs)
	}
}

// An agent container that never starts fails the task with its reason.
func TestAgentNeverReadyFails(t *testing.T) {
	defer func(s int) { agentReadySecs = s }(agentReadySecs)
	agentReadySecs = 1
	e := setupAgent(t)
	e.rt.notReady = map[string]bool{agentService: true}
	e.rt.problems = nil
	feed(t, e.r, testCtx(t), agentTask(2, ref(1), queued(1, "go")))
	eventually(t, "failed", func() bool { s := e.api.states(); return len(s) > 0 && s[len(s)-1] == runnerapi.StateFailed })
	if d := e.api.last().Detail; d != agentService+": not ready after 1s" || e.cli.turns() != 0 {
		t.Fatalf("detail %q, %d turns", d, e.cli.turns())
	}
}

func TestAgentNoteRules(t *testing.T) {
	r := &Runner{opt: Options{PreviewURL: "https://{host}.preview.example.com"}}
	pt := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1)
	pt.Settings.Rules = nil // a row stored before M4
	v, err := check(pt)
	if err != nil {
		t.Fatal(err)
	}
	if v.Settings.Rules == nil || v.Settings.Labels == nil {
		t.Fatalf("settings not normalised: %+v", v.Settings)
	}
	svcs := []runtime.Service{{Name: "web", Port: 3000}}
	base := r.agentNote(v, svcs)
	if strings.Contains(base, "Rules for this task") || !strings.Contains(base, "web at http://web:3000") {
		t.Fatalf("note without rules: %q", base)
	}

	v.Settings.Rules = []string{"Use pnpm.", "Write tests."}
	if got, want := r.agentNote(v, svcs), base+"\n\nRules for this task:\n- Use pnpm.\n- Write tests."; got != want {
		t.Fatalf("note with rules:\n%q\nwant\n%q", got, want)
	}

	v.Settings.Rules = []string{strings.Repeat("a", coding.MaxField), "last"}
	long := r.agentNote(v, svcs)
	if len(long) > coding.MaxField || !strings.HasPrefix(long, base+"\n\nRules for this task:\n- aaa") ||
		strings.Contains(long, "last") || !strings.HasSuffix(long, "[cut]") {
		t.Fatalf("long rules: %d bytes, prefix ok %v, end %q", len(long), strings.HasPrefix(long, base), long[len(long)-20:])
	}
}
