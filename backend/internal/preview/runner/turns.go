package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/gateway"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Coding agent turns (milestone 2): one goroutine per task with a running
// turn, outside the reconcile worker, so reconcile never waits on a turn.
const (
	agentService       = "shiplog-agent"
	DefaultTurnTimeout = 60 * time.Minute
	MaxTurnTimeout     = 4 * time.Hour
	maxLine            = 16 << 20 // bytes of one output line; a longer one becomes one cut raw event
	stderrKeep         = 4 << 10
	reportEvery        = time.Second
	finalTries         = 5
	killScript         = "kill -TERM -1; sleep 3; kill -KILL -1"
	killTimeout        = 30 * time.Second
	// eventMargin keeps room for index and at beside the event in a report.
	eventMargin = 128
)

// errReserved fails a config that names a service like the agent.
// agentReadySecs bounds the agent container's start; the image is large,
// so a first pull takes minutes. A var for tests.
var agentReadySecs = 300

var errReserved = errors.New("the service name " + agentService + " is reserved")

// reserved checks that the config does not use the agent's name.
func reserved(cfg *config.Config) error {
	for _, s := range cfg.Services {
		if s.Name == agentService {
			return errReserved
		}
	}
	return nil
}

var envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// turnScript reads the pass from stdin into the CLI's key variable, so it
// is in the process environment only: never in argv, the Deployment or the
// exec URL.
func turnScript(keyEnv string) (string, error) {
	if !envNameRe.MatchString(keyEnv) {
		return "", fmt.Errorf("bad key variable %q", keyEnv)
	}
	return "IFS= read -r " + keyEnv + " || exit 97\nexport " + keyEnv + "\ncd /code || exit 98\nexec \"$@\"\n", nil
}

// stopWhy says why a turn was ended from outside.
type stopWhy int

const (
	stopNone    stopWhy = iota
	stopGone            // the message left the poll (stopped, task deleted or gone): no status
	stopKey             // the task's key went away: failed, reason key
	stopTimeout         // ran past the turn timeout: failed
)

// turn is one running message. pass and why are under Runner.mu.
type turn struct {
	msg    int64
	pass   string
	why    stopWhy
	cancel context.CancelFunc // ends the exec stream
}

// agentState is what the runner keeps about a task's agent, under mu.
type agentState struct {
	ready bool   // the agent service runs and the task is starting or ready
	note  string // the appended system prompt
	key   *gateway.Key
	// session is the last session this runner reported, of provider: a
	// switched agent starts a new one (milestone 6).
	session, provider string
	ended             map[int64]bool // messages this runner finished (the poll lags)
	retryAt           time.Time      // after a passing error, no turn before this
	run               *turn
	pushing           bool // a push commits and bundles the work: no turn starts
}

func (r *Runner) agent(id string) *agentState {
	a := r.agents[id]
	if a == nil {
		a = &agentState{ended: map[int64]bool{}}
		r.agents[id] = a
	}
	return a
}

// agentService is the task's agent container.
func (r *Runner) agentService(t task) (runtime.Service, error) {
	ag := r.opt.Agents[t.Agent.Provider]
	if ag == nil {
		return runtime.Service{}, fmt.Errorf("this runner cannot run the coding agent %q", t.Agent.Provider)
	}
	return r.agentSvc(), nil
}

// agentSvc is the agent container of a task or a waiting workspace. Its
// env holds every agent's gateway address (milestone 6), so switching
// agent never restarts the pod; nothing else, so a waiting workspace holds
// no secret.
func (r *Runner) agentSvc() runtime.Service {
	env := map[string]string{}
	for _, ag := range r.opt.Agents {
		up := ag.Upstream()
		env[up.BaseURLEnv] = r.opt.GatewayBase + up.BaseURLPath
	}
	return runtime.Service{
		Name: agentService, Image: r.opt.AgentImage, Run: "exec sleep infinity", Port: 0, PersistentHome: true, ReadySecs: agentReadySecs,
		MemoryMiB: r.opt.AgentMemoryMiB, Env: env,
	}
}

// agentNote is the system note of the task's turns.
func (r *Runner) agentNote(t task, svcs []runtime.Service) string {
	var parts []string
	for _, s := range svcs {
		if s.Port > 0 {
			parts = append(parts, fmt.Sprintf("%s at http://%s:%d", s.Name, s.Name, s.Port))
		}
	}
	note := fmt.Sprintf("You are working in /code, a checkout of %s at %s for shiplog task #%d. "+
		"The app's services run in other containers and reload when files change: %s. The preview is at %s. "+
		"/code is a git repository: you may commit on the current branch, but never push, change remotes, "+
		"or rewrite or move the tag shiplog-base and the history under it; shiplog commits what you leave and pushes for the user. "+
		"Do not print secrets or environment values.",
		t.Repo, t.Ref, t.Number, strings.Join(parts, ", "), strings.ReplaceAll(r.opt.PreviewURL, "{host}", t.PreviewHost))
	if len(t.Settings.Rules) > 0 {
		// The base note comes first, so a cut only ever shortens the rules.
		note += "\n\nRules for this task:\n- " + strings.Join(t.Settings.Rules, "\n- ")
	}
	return coding.Cut(note, coding.MaxField)
}

// setAgent records what reconcile saw of the agent service and starts a
// turn when one waits.
func (r *Runner) setAgent(ctx context.Context, id string, ready bool, note string) {
	r.mu.Lock()
	a := r.agent(id)
	a.ready, a.note = ready, note
	r.mu.Unlock()
	if ready {
		r.maybeTurn(ctx, id)
	}
}

// agentDown marks the task's agent not ready (failed, deleting).
func (r *Runner) agentDown(id string) {
	r.mu.Lock()
	if a := r.agents[id]; a != nil {
		a.ready = false
	}
	r.mu.Unlock()
}

// turnBusy stops the task's turn and reports whether one still runs.
func (r *Runner) turnBusy(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.agents[id]
	if a == nil || a.run == nil {
		return false
	}
	r.stop(a.run, stopGone)
	return true
}

// stop ends a running turn: the pass first, so requests in flight are cut
// at once, then the exec stream; the turn's goroutine kills the processes.
// mu held.
func (r *Runner) stop(tr *turn, why stopWhy) {
	if tr.why != stopNone {
		return
	}
	tr.why = why
	if tr.pass != "" {
		r.opt.Gateway.Revoke(tr.pass)
	}
	tr.cancel()
}

func listed(ms []runnerapi.AgentMessage, id int64) bool {
	return slices.ContainsFunc(ms, func(m runnerapi.AgentMessage) bool { return m.ID == id })
}

// syncTurns applies a poll answer to the turns: it stops those whose
// message left it or whose key went away, and starts waiting ones.
func (r *Runner) syncTurns(ctx context.Context) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.agents))
	for id, a := range r.agents {
		t, ok := r.latest[id]
		gone := !ok || t.Desired != runnerapi.DesiredRunning || t.Agent == nil
		if a.run != nil {
			switch {
			case gone || !listed(t.Agent.Messages, a.run.msg):
				r.stop(a.run, stopGone)
			case t.Agent.Key == nil:
				r.stop(a.run, stopKey)
			}
		}
		if !ok {
			if a.run == nil {
				delete(r.agents, id)
			}
			continue
		}
		if !gone {
			for m := range a.ended {
				if !listed(t.Agent.Messages, m) {
					delete(a.ended, m)
				}
			}
		}
		if a.run == nil {
			r.dropKey(a, t)
		}
		ids = append(ids, id)
	}
	r.forgetKeys()
	r.mu.Unlock()
	for _, id := range ids {
		r.maybeTurn(ctx, id)
	}
}

// dropKey drops the task's fetched key when the poll no longer names it.
// mu held.
func (r *Runner) dropKey(a *agentState, t task) {
	if a.key != nil && (t.Desired != runnerapi.DesiredRunning || t.Agent == nil || t.Agent.Key == nil || t.Agent.Key.ID != a.key.ID) {
		a.key = nil
	}
}

// forgetKeys drops from the gateway the keys no task holds. mu held.
func (r *Runner) forgetKeys() {
	if r.opt.Gateway == nil {
		return
	}
	held := map[string]bool{}
	for _, a := range r.agents {
		if a.key != nil {
			held[a.key.ID] = true
		}
	}
	for id := range r.gwKeys {
		if !held[id] {
			r.opt.Gateway.ForgetKey(id)
			delete(r.gwKeys, id)
		}
	}
}

// maybeTurn starts the task's next turn when everything it needs is there.
func (r *Runner) maybeTurn(ctx context.Context, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.latest[id]
	a := r.agents[id]
	if !ok || a == nil || !a.ready || a.run != nil || a.pushing || ctx.Err() != nil || r.opt.Gateway == nil ||
		t.Desired != runnerapi.DesiredRunning || t.Agent == nil || t.Agent.Key == nil || time.Now().Before(a.retryAt) {
		return
	}
	i := slices.IndexFunc(t.Agent.Messages, func(m runnerapi.AgentMessage) bool {
		return !a.ended[m.ID] && (m.Status == runnerapi.MessageQueued || m.Status == runnerapi.MessageRunning)
	})
	if i < 0 {
		return
	}
	tctx, cancel := context.WithCancel(ctx)
	tr := &turn{msg: t.Agent.Messages[i].ID, cancel: cancel}
	a.run = tr
	ts := r.states[id]
	r.wg.Add(1)
	go r.runTurn(ctx, tctx, t, ts, a, tr, t.Agent.Messages[i])
}

// runTurn runs one message as a turn of the agent CLI and reports it.
func (r *Runner) runTurn(ctx, tctx context.Context, t task, ts *taskState, a *agentState, tr *turn, m runnerapi.AgentMessage) {
	defer r.wg.Done()
	defer tr.cancel()
	timer := time.AfterFunc(r.turnTimeout, func() {
		r.mu.Lock()
		r.stop(tr, stopTimeout)
		r.mu.Unlock()
	})
	defer timer.Stop()
	retry := false
	defer func() {
		r.mu.Lock()
		a.run = nil
		if retry {
			a.retryAt = time.Now().Add(r.retryAfter)
			time.AfterFunc(r.retryAfter, func() { r.maybeTurn(ctx, t.ID) })
		}
		if cur, ok := r.latest[t.ID]; ok {
			r.dropKey(a, cur)
		} else {
			delete(r.agents, t.ID)
		}
		r.forgetKeys()
		r.mu.Unlock()
		r.maybeTurn(ctx, t.ID)
	}()
	log := r.log.With("task", t.ID, "message", m.ID)
	// end reports a final status, retried; the message is then left alone.
	end := func(rep *reporter, status, reason, detail string) {
		r.mu.Lock()
		a.ended[m.ID] = true
		r.mu.Unlock()
		for i := 0; ; i++ {
			err := rep.flush(status, reason, detail)
			if err == nil || ctx.Err() != nil || i == finalTries-1 {
				if err != nil {
					log.Warn("report the end of a turn", "error", err)
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(i+1) * time.Second):
			}
		}
	}
	// A re-run after a restart numbers on from the stored events.
	rep := &reporter{r: r, ctx: ctx, task: t.ID, msg: m.ID, ts: ts, stderr: tail{ts: ts}, next: max(m.Events, 0)}
	ag := r.opt.Agents[t.Agent.Provider]
	if ag == nil {
		end(rep, runnerapi.MessageFailed, runnerapi.ReasonAgent, fmt.Sprintf("This runner cannot run the coding agent %q.", t.Agent.Provider))
		return
	}

	// 1. The key, fetched when its (id, version) changed.
	ref := *t.Agent.Key
	r.mu.Lock()
	k := a.key
	r.mu.Unlock()
	if k == nil || k.ID != ref.ID || k.Version < ref.Version {
		res, err := r.opt.API.AgentKey(ctx, t.ID, runnerapi.AgentKeyRequest{KeyID: ref.ID})
		var se *StatusError
		switch {
		case errors.As(err, &se) && se.Code == http.StatusConflict:
			end(rep, runnerapi.MessageFailed, runnerapi.ReasonKey, "The key was paused or removed.")
			return
		case err != nil:
			if ctx.Err() == nil {
				log.Warn("fetch the agent key", "error", err)
				retry = true
			}
			return
		case res.KeyID != ref.ID || res.Value == "" || res.Provider != t.Agent.Provider:
			log.Error("the API sent a key that does not match the task", "key", ref.ID)
			retry = true
			return
		}
		ts.hide("agent key", res.Value)
		nk := gateway.Key{ID: res.KeyID, Version: res.Version, Value: res.Value, Limits: res.Limits,
			Task: t.ID, UsedByTask: res.UsedByTask, UsedToday: res.UsedToday}
		r.opt.Gateway.SetKey(nk)
		r.mu.Lock()
		a.key, r.gwKeys[nk.ID] = &nk, true
		k = a.key
		r.mu.Unlock()
	}

	// The workspace's git history starts before the first turn
	// (milestone 5); it is kept when it exists. A failure does not hold
	// the turn back: the work report and the push say why.
	if _, err := r.gitExec(ctx, t, gitTimeout, io.Discard, &tail{ts: ts}, "init", t.Commit); err != nil && ctx.Err() == nil {
		log.Warn("start the workspace's git history", "error", err)
	}

	// 2. Running, the pass and the command.
	if err := r.opt.API.Message(ctx, t.ID, m.ID, runnerapi.MessageReport{Status: runnerapi.MessageRunning}); err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Code/100 == 4 {
			log.Warn("the API refused the message; leaving it", "error", err)
			r.mu.Lock()
			a.ended[m.ID] = true
			r.mu.Unlock()
		} else if ctx.Err() == nil {
			log.Warn("report a turn running", "error", err)
			retry = true
		}
		return
	}
	up := ag.Upstream()
	pass := r.opt.Gateway.Issue(t.ID, m.ID, *k, up)
	ts.hide("agent pass", pass)
	r.mu.Lock()
	tr.pass = pass
	session, note := a.session, a.note
	if a.provider != t.Agent.Provider {
		session = ""
	}
	stopped := tr.why != stopNone
	r.mu.Unlock()
	if session == "" {
		session = t.Agent.Session
	}
	if session == "" && m.Handover != "" {
		// A new session after a switch: what happened so far, after the
		// rules; a cut only loses the handover's tail.
		note = coding.Cut(note+"\n\n"+m.Handover, coding.MaxField)
	}
	model := m.Model
	if model == "" {
		model = t.Agent.Model
	}
	ex, err := ag.Command(coding.Turn{Prompt: m.Body, Session: session, Model: model, Note: note})
	if err == nil {
		var script string
		if script, err = turnScript(up.KeyEnv); err == nil && !stopped {
			r.exec(tctx, t, rep, script, pass, ex)
		}
	}
	res := r.opt.Gateway.Revoke(pass)
	r.mu.Lock()
	why := tr.why
	r.mu.Unlock()
	if why != stopNone || ctx.Err() != nil {
		r.kill(t)
	}
	r.opt.Gateway.Flush(context.WithoutCancel(ctx), t.ID)
	if ctx.Err() != nil {
		return // the runner stops; the message runs again after a restart
	}
	r.mu.Lock()
	if rep.session != "" {
		a.session, a.provider = rep.session, t.Agent.Provider

	}
	r.mu.Unlock()
	if why != stopGone {
		// What the turn left becomes a commit; the work is reported.
		if _, err := r.saveWork(ctx, t, ts, fmt.Sprintf("shiplog: work after message %d", m.ID)); err != nil && ctx.Err() == nil {
			log.Warn("save the work of a turn", "error", err)
		}
	}

	// 3. The outcome.
	switch {
	case why == stopGone:
		r.mu.Lock()
		a.ended[m.ID] = true
		r.mu.Unlock()
		if err := rep.flush("", "", ""); err != nil {
			log.Warn("report the events of a stopped turn", "error", err)
		}
	case why == stopKey:
		end(rep, runnerapi.MessageFailed, runnerapi.ReasonKey, "The key was paused or removed.")
	case why == stopTimeout:
		end(rep, runnerapi.MessageFailed, runnerapi.ReasonAgent, fmt.Sprintf("The turn ran longer than %s.", r.turnTimeout))
	case err != nil:
		end(rep, runnerapi.MessageFailed, runnerapi.ReasonAgent, "Could not run the agent: "+err.Error())
	case rep.execErr != nil:
		end(rep, runnerapi.MessageFailed, runnerapi.ReasonAgent, "Could not run the agent: "+rep.execErr.Error())
	case rep.exit == 0 && rep.finished && !rep.finishFailed:
		end(rep, runnerapi.MessageDone, runnerapi.ReasonAgent, "")
	default:
		reason := runnerapi.ReasonAgent
		switch {
		case res.Limit:
			reason = runnerapi.ReasonLimit
		case res.KeyRefused:
			reason = runnerapi.ReasonKey
		}
		detail := strings.TrimSpace(rep.finishText)
		if !rep.finishFailed || detail == "" {
			detail = strings.TrimSpace(rep.stderr.String())
		}
		if detail == "" {
			detail = fmt.Sprintf("The agent exited with code %d.", rep.exit)
		}
		end(rep, runnerapi.MessageFailed, reason, detail)
	}
}

// exec runs the turn's process in the agent container and reads its
// output into rep until it ends or tctx ends.
func (r *Runner) exec(tctx context.Context, t task, rep *reporter, script, pass string, ex coding.Exec) {
	cmd := []string{"sh", "-c", script, "shiplog-turn", "env"}
	for _, k := range slices.Sorted(maps.Keys(ex.Env)) {
		cmd = append(cmd, k+"="+ex.Env[k])
	}
	cmd = append(cmd, ex.Args...)
	r.mu.Lock()
	rt, ns := r.rt, r.nsOf(t)
	r.mu.Unlock()
	pr, pw := io.Pipe()
	parsed := make(chan struct{})
	go func() {
		defer close(parsed)
		readLines(pr, r.opt.Agents[t.Agent.Provider].Parse, rep.add)
	}()
	tick := make(chan struct{})
	go func() {
		tk := time.NewTicker(r.reportEvery)
		defer tk.Stop()
		for {
			select {
			case <-tick:
				return
			case <-tk.C:
				if err := rep.flush("", "", ""); err != nil && rep.ctx.Err() == nil {
					r.log.Warn("report turn events", "task", t.ID, "error", err)
				}
			}
		}
	}()
	rep.exit, rep.execErr = rt.Exec(tctx, ns, agentService, runtime.Exec{
		Command: cmd, Stdin: strings.NewReader(pass + "\n" + ex.Stdin), Stdout: pw, Stderr: &rep.stderr,
	})
	pw.Close()
	<-parsed
	close(tick)
}

// kill ends every process of the agent container but PID 1 (sleep).
// ponytail: a runner killed mid-turn leaves its process running until the
// pass fails it; kill before each turn if that shows up.
func (r *Runner) kill(t task) {
	r.mu.Lock()
	rt, ns := r.rt, r.nsOf(t)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), killTimeout)
	defer cancel()
	if _, err := rt.Exec(ctx, ns, agentService, runtime.Exec{
		Command: []string{"sh", "-c", killScript}, Stdout: io.Discard, Stderr: io.Discard,
	}); err != nil {
		r.log.Warn("kill the turn's processes", "task", t.ID, "error", err)
	}
}

// readLines splits out into lines of at most maxLine bytes and hands each
// line's events to add; a longer line becomes one raw event of its first
// maxLine bytes, which add redacts before it cuts. It reads to the end, so
// the writer never blocks.
func readLines(out io.Reader, parse func([]byte) []coding.Event, add func([]coding.Event)) {
	br := bufio.NewReaderSize(out, 64<<10)
	var line []byte
	long := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !long {
			if len(line)+len(chunk) > maxLine {
				long = true
				line = append(line, chunk[:maxLine-len(line)]...)
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		switch {
		case long:
			add([]coding.Event{{Kind: coding.KindRaw, Text: string(line)}})
		case len(strings.TrimSpace(string(line))) > 0:
			add(parse(line))
		}
		line, long = line[:0], false
		if err != nil {
			_, _ = io.Copy(io.Discard, br)
			return
		}
	}
}

// tail keeps the last stderrKeep bytes written to it, redacted. It keeps
// the length of the longest secret more, so a secret cut at the start is
// dropped whole instead of showing its end.
type tail struct {
	ts      *taskState
	mu      sync.Mutex
	buf     []byte
	trimmed bool // bytes before buf were dropped
}

func (t *tail) Write(p []byte) (int, error) {
	keep := stderrKeep + t.ts.longest()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > keep {
		t.buf, t.trimmed = t.buf[len(t.buf)-keep:], true
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	b := t.buf
	if t.trimmed {
		// What may be the end of a secret cut at the start.
		b = b[min(t.ts.longest(), len(b)):]
	}
	s := t.ts.redact(string(b))
	t.mu.Unlock()
	if len(s) > stderrKeep {
		s = s[len(s)-stderrKeep:]
	}
	return strings.ToValidUTF8(s, "")
}

// reporter collects a turn's events and sends them in MessageReports.
type reporter struct {
	r    *Runner
	ctx  context.Context
	task string
	msg  int64
	ts   *taskState

	stderr  tail
	exit    int
	execErr error

	mu           sync.Mutex
	pending      []runnerapi.AgentEvent
	next         int
	session      string
	finished     bool
	finishFailed bool
	finishText   string

	send sync.Mutex // one report at a time, in order
}

// add redacts, clips and queues events.
func (p *reporter) add(evs []coding.Event) {
	// A changed file outside types.ui grows a UI-only task (milestone 3);
	// checked on the raw path, outside p.mu.
	for _, e := range evs {
		if e.Kind == coding.KindFileChanged {
			p.r.fileChanged(p.ctx, p.task, e.Path)
		}
	}
	now := time.Now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range evs {
		if !slices.Contains(coding.Kinds, e.Kind) {
			e = coding.Event{Kind: coding.KindRaw, Text: e.Text}
		}
		e = p.clean(e)
		if (e.Kind == coding.KindStarted || e.Kind == coding.KindTurnFinished) && coding.ValidSession(e.Session) {
			p.session = e.Session
		}
		if e.Kind == coding.KindTurnFinished {
			p.finished, p.finishFailed, p.finishText = true, e.Failed, e.Text
		}
		p.pending = append(p.pending, runnerapi.AgentEvent{Index: p.next, At: now, Event: e})
		p.next++
	}
}

// clean redacts every text of e and fits its JSON in MaxAgentEventBytes.
func (p *reporter) clean(e coding.Event) coding.Event {
	for _, f := range []*string{&e.Text, &e.Tool, &e.ToolID, &e.Input, &e.Output, &e.Path, &e.Session, &e.Model} {
		*f = p.ts.redact(*f)
	}
	e = e.Clip()
	for n := coding.MaxField / 2; ; n /= 2 {
		b, err := json.Marshal(e)
		if err == nil && len(b) <= runnerapi.MaxAgentEventBytes-eventMargin {
			return e
		}
		e.Text, e.Input, e.Output = coding.Cut(e.Text, n), coding.Cut(e.Input, n), coding.Cut(e.Output, n)
	}
}

// flush sends the queued events, at most MaxAgentEvents per report; a
// status rides on the last one. Events not sent stay queued.
func (p *reporter) flush(status, reason, detail string) error {
	p.send.Lock()
	defer p.send.Unlock()
	detail = cut(p.ts.redact(detail))
	for {
		p.mu.Lock()
		n := min(len(p.pending), runnerapi.MaxAgentEvents)
		batch := slices.Clone(p.pending[:n])
		last := n == len(p.pending)
		session := p.session
		p.mu.Unlock()
		if n == 0 && status == "" {
			return nil
		}
		rep := runnerapi.MessageReport{Session: session, Events: batch}
		if last {
			rep.Status, rep.Reason, rep.Detail = status, reason, detail
		}
		dropped := false
		if err := p.r.opt.API.Message(p.ctx, p.task, p.msg, rep); err != nil {
			var se *StatusError
			if n == 0 || !errors.As(err, &se) || !se.Permanent() {
				return err
			}
			// Sending these events again cannot pass: drop them, so the
			// later ones and the status still get through.
			p.r.log.Warn("drop turn events the API refused", "task", p.task, "message", p.msg, "events", n, "error", err)
			dropped = true
		}
		p.mu.Lock()
		p.pending = p.pending[n:]
		p.mu.Unlock()
		if last && (!dropped || status == "") {
			return nil
		}
	}
}
