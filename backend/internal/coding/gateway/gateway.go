// Package gateway is the runner's model gateway. A task's agent container
// gets a pass valid for one turn instead of the model key; the gateway swaps
// the pass for the real key, which only it holds, checks the key's limits,
// forwards the request to the provider and counts the tokens used.
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Bounds and timings.
const (
	MaxBody      = 32 << 20 // bytes of one request body
	FlushEvery   = 10 * time.Second
	passPrefix   = "slp_"
	maxUsageBuf  = 8 << 20  // bytes of a JSON answer read for its usage
	maxSSELine   = 1 << 20  // longer server-sent lines are not parsed whole
	maxUsageTail = 64 << 10 // bytes kept from the end of a longer body or line
)

// Key is a model key with its limits, as the API answered for one task.
type Key struct {
	ID      string
	Version int64
	Value   string
	Limits  runnerapi.AgentLimits
	// Task is the task UsedByTask counts for.
	Task       string
	UsedByTask int64 // tokens the API counted for Task on this key
	UsedToday  int64 // tokens the API counted on this key today (UTC)
}

// Result is what happened to a pass's requests.
type Result struct {
	Limit      bool // a request was refused for a limit of the key
	KeyRefused bool // the provider answered 401 or 403
}

// ReportFunc sends a task's counted usage to the API.
type ReportFunc func(ctx context.Context, taskID string, rep runnerapi.UsageReport) error

// Gateway holds keys and passes in memory. Its zero value is not usable;
// call New.
type Gateway struct {
	report ReportFunc
	client *http.Client
	log    *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	keys   map[string]*key
	passes map[[32]byte]*pass
	auth   []authHeader // where the passes issued so far are carried
	usage  map[usageID]*runnerapi.UsageItem
}

type key struct {
	Key
	day        string // UTC date dayCounted is for
	dayCounted int64  // tokens counted since UsedToday was read
	tasks      map[string]*taskUse
	requests   []time.Time // within the last minute
}

type taskUse struct{ base, counted int64 }

type pass struct {
	task    string
	message int64
	keyID   string
	up      coding.Upstream
	ctx     context.Context
	cancel  context.CancelFunc
	result  Result
}

// authHeader is an upstream's KeyHeader with its KeyPrefix.
type authHeader struct{ name, prefix string }

type usageID struct {
	task, key, model string
	message          int64
}

// New returns a gateway that reports usage with report.
func New(report ReportFunc, log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	return &Gateway{
		report: report, log: log, now: time.Now,
		client: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Minute, // a long answer that does not stream
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          20,
		}},
		keys: map[string]*key{}, passes: map[[32]byte]*pass{}, usage: map[usageID]*runnerapi.UsageItem{},
	}
}

func hashPass(p string) [32]byte { return sha256.Sum256([]byte(p)) }

func (g *Gateway) today() string { return g.now().UTC().Format(time.DateOnly) }

// SetKey replaces a key's value and limits; what was counted on it since
// the API's numbers is dropped, as k carries newer ones.
// ponytail: counts not yet reported are dropped from the limits too, so a
// key fetched again mid-flush may allow up to 10 s of usage more.
func (g *Gateway) SetKey(k Key) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.setKey(k)
}

func (g *Gateway) setKey(k Key) {
	if k.Limits.Models == nil {
		k.Limits.Models = []string{}
	}
	cur := g.keys[k.ID]
	if cur == nil {
		cur = &key{tasks: map[string]*taskUse{}}
		g.keys[k.ID] = cur
	}
	cur.Key, cur.day, cur.dayCounted = k, g.today(), 0
	if k.Task != "" {
		cur.tasks[k.Task] = &taskUse{base: k.UsedByTask}
	}
}

// ForgetKey drops a key's value from memory and revokes its passes.
func (g *Gateway) ForgetKey(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.keys, id)
	for h, p := range g.passes {
		if p.keyID == id {
			p.cancel()
			delete(g.passes, h)
		}
	}
}

// Issue returns a new pass for one turn of the task's message with key k,
// forwarded to up. A key the gateway does not hold yet is taken from k.
func (g *Gateway) Issue(taskID string, messageID int64, k Key, up coding.Upstream) string {
	var b [32]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	p := passPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	ctx, cancel := context.WithCancel(context.Background())
	g.mu.Lock()
	defer g.mu.Unlock()
	cur := g.keys[k.ID]
	if cur == nil {
		g.setKey(k)
	} else if _, ok := cur.tasks[taskID]; !ok {
		cur.tasks[taskID] = &taskUse{base: k.UsedByTask}
	}
	g.passes[hashPass(p)] = &pass{task: taskID, message: messageID, keyID: k.ID, up: up, ctx: ctx, cancel: cancel}
	if a := (authHeader{up.KeyHeader, up.KeyPrefix}); !slices.Contains(g.auth, a) {
		g.auth = append(g.auth, a)
	}
	return p
}

// Revoke ends a pass: requests in flight with it are cut at once and new
// ones refused. It returns what happened to the pass's requests.
func (g *Gateway) Revoke(p string) Result {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := hashPass(p)
	ps := g.passes[h]
	if ps == nil {
		return Result{}
	}
	ps.cancel()
	delete(g.passes, h)
	return ps.result
}

// RevokeTask ends every pass of the task.
func (g *Gateway) RevokeTask(taskID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for h, p := range g.passes {
		if p.task == taskID {
			p.cancel()
			delete(g.passes, h)
		}
	}
}

// Run reports counted usage every FlushEvery until ctx ends, then once more.
func (g *Gateway) Run(ctx context.Context) {
	t := time.NewTicker(FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			g.flush(fctx, "")
			return
		case <-t.C:
			g.flush(ctx, "")
		}
	}
}

// Flush reports what was counted for the task now (a turn ended).
func (g *Gateway) Flush(ctx context.Context, taskID string) { g.flush(ctx, taskID) }

// flush reports the counted usage of one task, or of all with "". A failed
// report keeps its counts for the next one, unless its error has a
// Permanent method that reports true.
func (g *Gateway) flush(ctx context.Context, only string) {
	g.mu.Lock()
	byTask := map[string][]runnerapi.UsageItem{}
	for id, it := range g.usage {
		if only != "" && id.task != only {
			continue
		}
		byTask[id.task] = append(byTask[id.task], *it)
		delete(g.usage, id)
	}
	g.mu.Unlock()
	for task, items := range byTask {
		for len(items) > 0 {
			n := min(len(items), runnerapi.MaxUsageItems)
			if err := g.report(ctx, task, runnerapi.UsageReport{Items: items[:n]}); err != nil {
				var p interface{ Permanent() bool }
				if errors.As(err, &p) && p.Permanent() {
					// The API refuses this batch for good (the task is gone):
					// drop it, so it does not block the rest.
					g.log.Warn("gateway: drop usage the API refused", "task", task, "items", n, "error", err)
					items = items[n:]
					continue
				}
				g.log.Warn("gateway: report usage", "task", task, "error", err)
				g.mu.Lock()
				for _, it := range items {
					g.add(task, it)
				}
				g.mu.Unlock()
				break
			}
			items = items[n:]
		}
	}
}

// add merges it into the pending usage; mu held.
func (g *Gateway) add(task string, it runnerapi.UsageItem) {
	id := usageID{task: task, key: it.KeyID, model: it.Model, message: it.MessageID}
	cur := g.usage[id]
	if cur == nil {
		cur = &runnerapi.UsageItem{KeyID: it.KeyID, MessageID: it.MessageID, Model: it.Model}
		g.usage[id] = cur
	}
	cur.Requests += it.Requests
	cur.InputTokens += it.InputTokens
	cur.OutputTokens += it.OutputTokens
}

// apiError answers in the provider's error shape, so the CLI shows it.
func apiError(w http.ResponseWriter, code int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": typ, "message": msg}})
}

// lookup finds the live pass a request carries, in the header and after
// the prefix of the upstream it was issued for.
func (g *Gateway) lookup(r *http.Request) (*pass, *key) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, a := range g.auth {
		v, ok := strings.CutPrefix(r.Header.Get(a.name), a.prefix)
		if !ok || !strings.HasPrefix(v, passPrefix) {
			continue
		}
		// A map lookup by hash: the time taken says nothing about the pass.
		if p := g.passes[hashPass(v)]; p != nil && p.up.KeyHeader == a.name && p.up.KeyPrefix == a.prefix {
			if k := g.keys[p.keyID]; k != nil {
				return p, k
			}
		}
	}
	return nil, nil
}

// admit checks the key's limits for one request and counts it; it returns
// the refusal message, "" when allowed.
func (g *Gateway) admit(p *pass, k *key) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if d := g.today(); k.day != d {
		k.day, k.dayCounted, k.UsedToday = d, 0, 0
	}
	l := k.Limits
	msg := ""
	t := k.tasks[p.task]
	if t == nil {
		t = &taskUse{}
		k.tasks[p.task] = t
	}
	if l.RequestsPerMinute > 0 {
		k.requests = slices.DeleteFunc(k.requests, func(at time.Time) bool { return now.Sub(at) >= time.Minute })
		if len(k.requests) >= l.RequestsPerMinute {
			msg = fmt.Sprintf("shiplog: the key's limit of %d requests per minute was reached; wait a minute", l.RequestsPerMinute)
		}
	}
	switch {
	case msg != "":
	case l.TaskTokens > 0 && t.base+t.counted >= l.TaskTokens:
		msg = fmt.Sprintf("shiplog: the key's limit of %d tokens per task was reached", l.TaskTokens)
	case l.DayTokens > 0 && k.UsedToday+k.dayCounted >= l.DayTokens:
		msg = fmt.Sprintf("shiplog: the key's limit of %d tokens per day was reached", l.DayTokens)
	}
	if msg != "" {
		p.result.Limit = true
		return msg
	}
	if l.RequestsPerMinute > 0 {
		k.requests = append(k.requests, now)
	}
	return ""
}

// count adds a forwarded request's tokens to the key and the pending usage.
func (g *Gateway) count(p *pass, k *key, model string, u tokens) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := u.input + u.output
	if t := k.tasks[p.task]; t != nil {
		t.counted += n
	}
	if k.day == g.today() {
		k.dayCounted += n
	}
	g.add(p.task, runnerapi.UsageItem{KeyID: k.ID, MessageID: p.message, Model: model, Requests: 1, InputTokens: u.input, OutputTokens: u.output})
}

func (g *Gateway) markRefused(p *pass) {
	g.mu.Lock()
	p.result.KeyRefused = true
	g.mu.Unlock()
}

// dropped response headers: cookies and hop-by-hop.
var dropHeaders = map[string]bool{"Set-Cookie": true, "Connection": true, "Keep-Alive": true, "Transfer-Encoding": true,
	"Content-Length": true, "Proxy-Authenticate": true, "Trailer": true, "Upgrade": true}

// ServeHTTP forwards one request of an agent container.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, k := g.lookup(r)
	if p == nil {
		apiError(w, http.StatusUnauthorized, "authentication_error", "shiplog: pass not valid")
		return
	}
	if r.Method != http.MethodPost || !slices.Contains(p.up.Paths, r.URL.Path) {
		apiError(w, http.StatusNotFound, "not_found_error", "shiplog: only POST to "+strings.Join(p.up.Paths, ", ")+" is forwarded")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid_request_error", "shiplog: could not read the request")
		return
	}
	if len(body) > MaxBody {
		apiError(w, http.StatusRequestEntityTooLarge, "request_too_large", "shiplog: the request is larger than 32 MiB")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &req) != nil || !coding.ValidModel(req.Model) {
		apiError(w, http.StatusBadRequest, "invalid_request_error", "shiplog: the request needs a JSON body with a model")
		return
	}
	g.mu.Lock()
	models := k.Limits.Models
	g.mu.Unlock()
	if len(models) > 0 && !slices.Contains(models, req.Model) {
		apiError(w, http.StatusForbidden, "permission_error", "shiplog: model not allowed by the key")
		return
	}
	if msg := g.admit(p, k); msg != "" {
		apiError(w, http.StatusTooManyRequests, "rate_limit_error", msg)
		return
	}

	// Revoking the pass cuts the request at once.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()
	g.mu.Lock()
	value := k.Value
	g.mu.Unlock()
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, p.up.BaseURL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		apiError(w, http.StatusBadGateway, "api_error", "shiplog: could not build the request")
		return
	}
	// Only these request headers go on; every other one is dropped.
	for _, h := range append([]string{"Content-Type", "Accept"}, p.up.Headers...) {
		if v := r.Header.Values(h); len(v) > 0 {
			out.Header[h] = v
		}
	}
	out.Header.Set(p.up.KeyHeader, p.up.KeyPrefix+value)
	res, err := g.client.Do(out)
	if err != nil {
		if ctx.Err() == nil {
			g.log.Warn("gateway: upstream", "task", p.task, "error", err)
		}
		apiError(w, http.StatusBadGateway, "api_error", "shiplog: could not reach the provider")
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		g.markRefused(p)
	}
	for h, v := range res.Header {
		if !dropHeaders[http.CanonicalHeaderKey(h)] {
			w.Header()[h] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	u := newUsageReader(strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream"))
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			u.write(buf[:n])
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			break
		}
	}
	t, ok := u.tokens()
	// A 2xx stream, or a body too long to parse whole, is billed: without
	// a usage it is estimated rather than counted as nothing. A short JSON
	// answer without one (count_tokens) is free.
	if !ok && res.StatusCode/100 == 2 && (u.sse || u.over) {
		t = estimate(len(body), u.n)
		g.log.Warn("gateway: answer without usage, estimated", "task", p.task, "input", t.input, "output", t.output)
	}
	g.count(p, k, req.Model, t)
}

// tokens of one answer: input includes cache reads and writes.
type tokens struct{ input, output int64 }

type apiUsage struct {
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
}

// usageReader reads the usage from an answer as it streams past: from a
// JSON body's "usage" (Anthropic Messages and OpenAI Responses), or from
// the stream events message_start (message.usage) and message_delta (usage,
// cumulative) of Anthropic, and every response.* event with response.usage
// of OpenAI (completed, incomplete and failed are all billed). OpenAI's
// input_tokens already includes its cached tokens, which come in fields not
// read here, so they are counted once. A body or line past its bound is not
// parsed whole: its last "usage" object is read from a bounded tail, since
// both providers put the usage at the end.
type usageReader struct {
	sse   bool
	buf   []byte // JSON body, or the current SSE line, up to its bound
	over  bool   // buf passed its bound; tail holds its end
	tail  []byte
	found bool  // a usage was read
	n     int64 // bytes of the answer
	u     apiUsage
}

func newUsageReader(sse bool) *usageReader { return &usageReader{sse: sse} }

func (r *usageReader) write(b []byte) {
	r.n += int64(len(b))
	if !r.sse {
		r.add(b, maxUsageBuf)
		return
	}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			r.add(b, maxSSELine)
			return
		}
		r.add(b[:i], maxSSELine)
		if r.over {
			r.lastUsage()
		} else {
			r.line(r.buf)
		}
		r.buf, r.over, r.tail, b = r.buf[:0], false, r.tail[:0], b[i+1:]
	}
}

// add appends b to buf while it fits in limit, and to the tail after.
func (r *usageReader) add(b []byte, limit int) {
	if !r.over && len(r.buf)+len(b) <= limit {
		r.buf = append(r.buf, b...)
		return
	}
	if !r.over {
		r.over = true
		r.keepTail(r.buf)
		r.buf = r.buf[:0]
	}
	r.keepTail(b)
}

func (r *usageReader) keepTail(b []byte) {
	r.tail = append(r.tail, b...)
	if len(r.tail) > 2*maxUsageTail {
		r.tail = append(r.tail[:0], r.tail[len(r.tail)-maxUsageTail:]...)
	}
}

// lastUsage merges the last "usage" object found in the tail. A usage
// written inside a string is escaped (\"usage\":), so it does not match.
func (r *usageReader) lastUsage() {
	b := r.tail[max(len(r.tail)-maxUsageTail, 0):]
	key := []byte(`"usage":`)
	for i := bytes.LastIndex(b, key); i >= 0; i = bytes.LastIndex(b, key) {
		var u *apiUsage
		if json.NewDecoder(bytes.NewReader(b[i+len(key):])).Decode(&u) == nil && u != nil {
			r.merge(*u)
			return
		}
		b = b[:i]
	}
}

func (r *usageReader) line(l []byte) {
	data, ok := bytes.CutPrefix(bytes.TrimRight(l, "\r"), []byte("data:"))
	if !ok {
		return
	}
	var ev struct {
		Type    string    `json:"type"`
		Usage   *apiUsage `json:"usage"`
		Message *struct {
			Usage *apiUsage `json:"usage"`
		} `json:"message"`
		Response *struct {
			Usage *apiUsage `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(bytes.TrimSpace(data), &ev) != nil {
		return
	}
	switch {
	case ev.Type == "message_start" && ev.Message != nil && ev.Message.Usage != nil:
		r.merge(*ev.Message.Usage)
	case ev.Type == "message_delta" && ev.Usage != nil:
		r.merge(*ev.Usage)
	case strings.HasPrefix(ev.Type, "response.") && ev.Response != nil && ev.Response.Usage != nil:
		r.merge(*ev.Response.Usage)
	}
}

// merge keeps the largest of each count: message_delta repeats or grows
// what message_start said; a response's usage comes once.
func (r *usageReader) merge(u apiUsage) {
	r.found = true
	r.u.InputTokens = max(r.u.InputTokens, u.InputTokens)
	r.u.OutputTokens = max(r.u.OutputTokens, u.OutputTokens)
	r.u.CacheCreation = max(r.u.CacheCreation, u.CacheCreation)
	r.u.CacheRead = max(r.u.CacheRead, u.CacheRead)
}

// tokens returns the usage read; ok is false when none was found.
func (r *usageReader) tokens() (t tokens, ok bool) {
	if !r.sse {
		if r.over {
			r.lastUsage()
		} else {
			var body struct {
				Usage *apiUsage `json:"usage"`
			}
			if json.Unmarshal(r.buf, &body) == nil && body.Usage != nil {
				r.merge(*body.Usage)
			}
		}
	}
	return tokens{input: max(r.u.InputTokens+r.u.CacheCreation+r.u.CacheRead, 0), output: max(r.u.OutputTokens, 0)}, r.found
}

// estimate stands in for a billed answer whose usage could not be read (a
// stream cut before its last event, or a body whose usage was not found),
// so the key's limits stay closed.
// ponytail: about 3 bytes a token for the request and the answer; this
// over-counts JSON framing and base64 images, and is used only when the
// provider's own count is missing. Read a usage endpoint if it matters.
func estimate(request int, answer int64) tokens {
	return tokens{input: int64(request)/3 + 1, output: answer/3 + 1}
}
