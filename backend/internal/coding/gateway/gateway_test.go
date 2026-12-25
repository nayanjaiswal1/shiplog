package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const realKey = "sk-ant-real-0123456789abcdef"

type reports struct {
	mu        sync.Mutex
	items     map[string][]runnerapi.UsageItem
	fail      bool
	permanent bool // fail with an error the API will not change its mind on
}

type refused struct{}

func (refused) Error() string   { return "api answered 404" }
func (refused) Permanent() bool { return true }

func (r *reports) report(_ context.Context, task string, rep runnerapi.UsageReport) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.permanent {
		return fmt.Errorf("report: %w", refused{})
	}
	if r.fail {
		return fmt.Errorf("api down")
	}
	if r.items == nil {
		r.items = map[string][]runnerapi.UsageItem{}
	}
	r.items[task] = append(r.items[task], rep.Items...)
	return nil
}

func (r *reports) all(task string) []runnerapi.UsageItem {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.items[task]
}

const sse = "event: message_start\n" +
	`data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":3,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","delta":{"text":"hi"}}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","usage":{"output_tokens":7}}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","usage":{"output_tokens":20}}` + "\n\n"

// upstream records what reached it and answers a stream, or holds the
// answer open with hold.
type upstream struct {
	mu      sync.Mutex
	headers []http.Header
	paths   []string
	status  int
	hold    chan struct{} // when set, the answer waits after its first event
	cut     chan struct{} // closed when a held request was cut
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.headers = append(u.headers, r.Header.Clone())
	u.paths = append(u.paths, r.URL.RequestURI())
	status, hold := u.status, u.hold
	u.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"type":"error"}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Set-Cookie", "a=b")
	if hold != nil {
		_, _ = io.WriteString(w, "event: ping\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-hold:
		case <-r.Context().Done():
			close(u.cut)
			return
		}
	}
	_, _ = io.WriteString(w, sse)
}

func setup(t *testing.T, limits runnerapi.AgentLimits) (*Gateway, *reports, *upstream, string, string) {
	t.Helper()
	up := &upstream{}
	us := httptest.NewServer(up)
	t.Cleanup(us.Close)
	rep := &reports{}
	g := New(rep.report, nil)
	gs := httptest.NewServer(g)
	t.Cleanup(gs.Close)
	pass := g.Issue("task1", 7, Key{ID: "key1", Version: 1, Value: realKey, Limits: limits, Task: "task1"}, upstreamOf(us.URL))
	return g, rep, up, gs.URL, pass
}

func upstreamOf(base string) coding.Upstream {
	return coding.Upstream{BaseURL: base, KeyHeader: "x-api-key", Paths: []string{"/v1/messages"},
		Headers: []string{"Anthropic-Version", "Anthropic-Beta"}, BaseURLEnv: "ANTHROPIC_BASE_URL", KeyEnv: "ANTHROPIC_API_KEY"}
}

func call(t *testing.T, base, pass, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+path, strings.NewReader(body))
	req.Header.Set("x-api-key", pass)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "session=x")
	req.Header.Set("Authorization", "Bearer leak")
	req.Header.Set("X-Forwarded-For", "10.0.0.1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.Header.Get("Set-Cookie") != "" {
		t.Fatal("set-cookie passed through")
	}
	return res.StatusCode, string(b)
}

const msg = `{"model":"claude-sonnet-4-5","stream":true}`

func TestForwardSwapsKeyAndCountsStream(t *testing.T) {
	g, rep, up, base, pass := setup(t, runnerapi.AgentLimits{})
	code, body := call(t, base, pass, "/v1/messages?beta=true", msg)
	if code != 200 || body != sse {
		t.Fatalf("%d %q", code, body)
	}
	h := up.headers[0]
	if h.Get("x-api-key") != realKey || h.Get("Cookie") != "" || h.Get("Authorization") != "" ||
		h.Get("X-Forwarded-For") != "" || h.Get("Anthropic-Version") != "2023-06-01" || up.paths[0] != "/v1/messages" {
		t.Fatalf("forwarded %v %v", h, up.paths)
	}
	g.Flush(context.Background(), "task1")
	g.Flush(context.Background(), "task1") // nothing new: reported once
	items := rep.all("task1")
	want := runnerapi.UsageItem{KeyID: "key1", MessageID: 7, Model: "claude-sonnet-4-5", Requests: 1, InputTokens: 18, OutputTokens: 20}
	if len(items) != 1 || items[0] != want {
		t.Fatalf("usage %+v", items)
	}
}

func TestFailedReportIsRetried(t *testing.T) {
	g, rep, _, base, pass := setup(t, runnerapi.AgentLimits{})
	call(t, base, pass, "/v1/messages", msg)
	rep.fail = true
	g.Flush(context.Background(), "")
	call(t, base, pass, "/v1/messages", msg)
	rep.fail = false
	g.Flush(context.Background(), "")
	if items := rep.all("task1"); len(items) != 1 || items[0].Requests != 2 || items[0].OutputTokens != 40 {
		t.Fatalf("usage %+v", items)
	}
}

func TestRefusedReportIsDropped(t *testing.T) {
	g, rep, _, base, pass := setup(t, runnerapi.AgentLimits{})
	call(t, base, pass, "/v1/messages", msg)
	rep.permanent = true
	g.Flush(context.Background(), "")
	rep.permanent = false
	call(t, base, pass, "/v1/messages", msg)
	g.Flush(context.Background(), "")
	if items := rep.all("task1"); len(items) != 1 || items[0].Requests != 1 {
		t.Fatalf("usage %+v: the refused batch was kept", items)
	}
}

func TestJSONUsage(t *testing.T) {
	u := newUsageReader(false)
	u.write([]byte(`{"id":"m","usage":{"input_tokens":4,`))
	u.write([]byte(`"cache_read_input_tokens":6,"output_tokens":9}}`))
	if got, _ := u.tokens(); got != (tokens{input: 10, output: 9}) {
		t.Fatalf("%+v", got)
	}
	// Lines split across reads.
	s := newUsageReader(true)
	for i := 0; i < len(sse); i += 7 {
		s.write([]byte(sse[i:min(i+7, len(sse))]))
	}
	if got, _ := s.tokens(); got != (tokens{input: 18, output: 20}) {
		t.Fatalf("%+v", got)
	}
}

func TestRefusals(t *testing.T) {
	g, _, up, base, pass := setup(t, runnerapi.AgentLimits{Models: []string{"claude-haiku-4-5"}})
	for name, tc := range map[string]struct {
		pass, path, body string
		code             int
		text             string
	}{
		"unknown pass":  {"slp_nope", "/v1/messages", msg, 401, "shiplog: pass not valid"},
		"real key":      {realKey, "/v1/messages", msg, 401, "shiplog: pass not valid"},
		"other path":    {pass, "/v1/models", msg, 404, "only POST"},
		"no model":      {pass, "/v1/messages", `{}`, 400, "model"},
		"model refused": {pass, "/v1/messages", msg, 403, "shiplog: model not allowed by the key"},
	} {
		code, body := call(t, base, tc.pass, tc.path, tc.body)
		if code != tc.code || !strings.Contains(body, tc.text) || !strings.Contains(body, `"type":"error"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if len(up.headers) != 0 {
		t.Fatal("a refused request reached upstream")
	}
	if r := g.Revoke(pass); r.Limit || r.KeyRefused {
		t.Fatalf("result %+v", r)
	}
	if code, _ := call(t, base, pass, "/v1/messages", `{"model":"claude-haiku-4-5"}`); code != 401 {
		t.Fatalf("revoked pass answered %d", code)
	}
}

func TestLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		limits runnerapi.AgentLimits
		key    Key
		allow  int // requests that pass
		text   string
	}{
		"rpm":         {limits: runnerapi.AgentLimits{RequestsPerMinute: 2}, allow: 2, text: "2 requests per minute"},
		"task tokens": {limits: runnerapi.AgentLimits{TaskTokens: 50}, key: Key{UsedByTask: 20}, allow: 1, text: "50 tokens per task"},
		"day tokens":  {limits: runnerapi.AgentLimits{DayTokens: 100}, key: Key{UsedToday: 90}, allow: 1, text: "100 tokens per day"},
	} {
		t.Run(name, func(t *testing.T) {
			g, _, _, base, pass := setup(t, tc.limits)
			k := tc.key
			k.ID, k.Value, k.Limits, k.Task = "key1", realKey, tc.limits, "task1"
			g.SetKey(k)
			for i := 0; i < tc.allow; i++ {
				if code, body := call(t, base, pass, "/v1/messages", msg); code != 200 {
					t.Fatalf("request %d: %d %s", i, code, body)
				}
			}
			code, body := call(t, base, pass, "/v1/messages", msg)
			if code != 429 || !strings.Contains(body, tc.text) || !strings.Contains(body, "shiplog:") {
				t.Fatalf("%d %s", code, body)
			}
			if r := g.Revoke(pass); !r.Limit {
				t.Fatal("limit not marked")
			}
		})
	}
}

func TestDayResets(t *testing.T) {
	g, _, _, base, pass := setup(t, runnerapi.AgentLimits{DayTokens: 10})
	now := time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	g.SetKey(Key{ID: "key1", Value: realKey, Limits: runnerapi.AgentLimits{DayTokens: 10}, Task: "task1", UsedToday: 10})
	if code, _ := call(t, base, pass, "/v1/messages", msg); code != 429 {
		t.Fatalf("over the day limit answered %d", code)
	}
	now = now.Add(2 * time.Minute)
	if code, _ := call(t, base, pass, "/v1/messages", msg); code != 200 {
		t.Fatalf("after midnight answered %d", code)
	}
}

func TestUpstreamRefusedKey(t *testing.T) {
	g, _, up, base, pass := setup(t, runnerapi.AgentLimits{})
	up.status = 401
	if code, _ := call(t, base, pass, "/v1/messages", msg); code != 401 {
		t.Fatalf("%d", code)
	}
	if r := g.Revoke(pass); !r.KeyRefused {
		t.Fatal("refusal not marked")
	}
}

func TestRevokeCutsInFlight(t *testing.T) {
	g, _, up, base, pass := setup(t, runnerapi.AgentLimits{})
	up.hold, up.cut = make(chan struct{}), make(chan struct{})
	defer close(up.hold)
	done := make(chan struct{})
	go func() {
		defer close(done)
		call(t, base, pass, "/v1/messages", msg)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		up.mu.Lock()
		n := len(up.headers)
		up.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
	g.RevokeTask("task1")
	select {
	case <-up.cut:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream request not cut")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("client request not ended")
	}
}

func TestForgetKey(t *testing.T) {
	g, _, _, base, pass := setup(t, runnerapi.AgentLimits{})
	g.ForgetKey("key1")
	if code, _ := call(t, base, pass, "/v1/messages", msg); code != 401 {
		t.Fatalf("pass of a forgotten key answered %d", code)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.keys) != 0 {
		t.Fatal("key value kept")
	}
}

const openAIKey = "sk-openai-real-0123456789"

// responsesSSE is an OpenAI Responses stream: usage only in response.completed.
const responsesSSE = "event: response.created\n" +
	`data: {"type":"response.created","response":{"usage":null}}` + "\n\n" +
	"event: response.output_text.delta\n" +
	`data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n" +
	"event: response.completed\n" +
	`data: {"type":"response.completed","response":{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":80},"output_tokens":12,"output_tokens_details":{"reasoning_tokens":4},"total_tokens":112}}}` + "\n\n"

func codexUpstream(base string) coding.Upstream {
	return coding.Upstream{BaseURL: base, KeyHeader: "Authorization", KeyPrefix: "Bearer ", Paths: []string{"/v1/responses"},
		Headers: []string{"Openai-Beta", "Originator", "Session_id"}, BaseURLEnv: "OPENAI_BASE_URL", BaseURLPath: "/v1", KeyEnv: "CODEX_API_KEY"}
}

// TestBearerPass: a Codex pass in Authorization is swapped for "Bearer
// <key>", only its upstream's headers go on, a Claude pass cannot use the
// OpenAI path and a Codex pass cannot use Anthropic's header.
func TestBearerPass(t *testing.T) {
	var got []http.Header
	var mu sync.Mutex
	us := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, responsesSSE)
	}))
	t.Cleanup(us.Close)
	rep := &reports{}
	g := New(rep.report, nil)
	gs := httptest.NewServer(g)
	t.Cleanup(gs.Close)
	codexPass := g.Issue("task1", 3, Key{ID: "key2", Value: openAIKey, Task: "task1"}, codexUpstream(us.URL))
	claudePass := g.Issue("task1", 3, Key{ID: "key1", Value: realKey, Task: "task1"}, upstreamOf(us.URL))

	send := func(header, value string) int {
		req, _ := http.NewRequest(http.MethodPost, gs.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-5-codex","stream":true}`))
		req.Header.Set(header, value)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("OpenAI-Beta", "responses=experimental")
		req.Header.Set("session_id", "s1")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		req.Header.Set("Chatgpt-Account-Id", "acct")
		req.Header.Set("Cookie", "a=b")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	for name, tc := range map[string]struct {
		header, value string
		code          int
	}{
		"claude pass as bearer":     {"Authorization", "Bearer " + claudePass, 401},
		"claude pass in its header": {"x-api-key", claudePass, 404},
		"codex pass without bearer": {"Authorization", codexPass, 401},
		"codex pass in x-api-key":   {"x-api-key", codexPass, 401},
		"real key":                  {"Authorization", "Bearer " + openAIKey, 401},
	} {
		if code := send(tc.header, tc.value); code != tc.code {
			t.Errorf("%s: %d, want %d", name, code, tc.code)
		}
	}
	if len(got) != 0 {
		t.Fatal("a refused request reached upstream")
	}
	if code := send("Authorization", "Bearer "+codexPass); code != 200 {
		t.Fatalf("codex pass: %d", code)
	}
	h := got[0]
	if h.Get("Authorization") != "Bearer "+openAIKey || h.Get("Openai-Beta") != "responses=experimental" || h.Get("Session_id") != "s1" ||
		h.Get("Anthropic-Version") != "" || h.Get("Chatgpt-Account-Id") != "" || h.Get("Cookie") != "" || h.Get("x-api-key") != "" {
		t.Fatalf("forwarded %v", h)
	}
	g.Flush(context.Background(), "task1")
	want := runnerapi.UsageItem{KeyID: "key2", MessageID: 3, Model: "gpt-5-codex", Requests: 1, InputTokens: 100, OutputTokens: 12}
	if items := rep.all("task1"); len(items) != 1 || items[0] != want {
		t.Fatalf("usage %+v", items)
	}
}

func TestResponsesJSONUsage(t *testing.T) {
	u := newUsageReader(false)
	u.write([]byte(`{"id":"resp_1","object":"response","usage":{"input_tokens":50,"input_tokens_details":{"cached_tokens":40},`))
	u.write([]byte(`"output_tokens":7,"total_tokens":57}}`))
	if got, _ := u.tokens(); got != (tokens{input: 50, output: 7}) {
		t.Fatalf("%+v", got)
	}
}

// TestResponsesEndsAreCounted: response.incomplete and response.failed are
// billed like response.completed, so a stream cut short by
// max_output_tokens still closes the key's task limit.
func TestResponsesEndsAreCounted(t *testing.T) {
	for _, typ := range []string{"response.incomplete", "response.failed"} {
		t.Run(typ, func(t *testing.T) {
			us := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: "+typ+"\n"+
					`data: {"type":"`+typ+`","response":{"status":"incomplete","usage":{"input_tokens":400000,"output_tokens":16}}}`+"\n\n")
			}))
			t.Cleanup(us.Close)
			rep := &reports{}
			g := New(rep.report, nil)
			gs := httptest.NewServer(g)
			t.Cleanup(gs.Close)
			pass := g.Issue("task1", 3, Key{ID: "key2", Value: openAIKey, Task: "task1", Limits: runnerapi.AgentLimits{TaskTokens: 1000}}, codexUpstream(us.URL))
			send := func() int {
				req, _ := http.NewRequest(http.MethodPost, gs.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-5-codex","stream":true}`))
				req.Header.Set("Authorization", "Bearer "+pass)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, res.Body)
				res.Body.Close()
				return res.StatusCode
			}
			if code := send(); code != 200 {
				t.Fatalf("first: %d", code)
			}
			if code := send(); code != 429 {
				t.Fatalf("after %s: %d, want 429", typ, code)
			}
			g.Flush(context.Background(), "task1")
			if items := rep.all("task1"); len(items) != 1 || items[0].InputTokens != 400000 || items[0].OutputTokens != 16 {
				t.Fatalf("usage %+v", items)
			}
		})
	}
}

// TestOversizedLineUsage: a response.completed line past maxSSELine is read
// from its tail, in small writes as a network would deliver it.
func TestOversizedLineUsage(t *testing.T) {
	line := `data: {"type":"response.completed","response":{"instructions":"` + strings.Repeat(`x \"usage\":{\"input_tokens\":1} `, maxSSELine/20) +
		`","usage":{"input_tokens":900000,"output_tokens":5},"metadata":{}}}` + "\n\n"
	if len(line) <= maxSSELine {
		t.Fatal("line not oversized")
	}
	u := newUsageReader(true)
	for b := []byte(line); len(b) > 0; {
		n := min(len(b), 32<<10)
		u.write(b[:n])
		b = b[n:]
	}
	if got, ok := u.tokens(); !ok || got != (tokens{input: 900000, output: 5}) {
		t.Fatalf("%+v %v", got, ok)
	}
	j := newUsageReader(false)
	j.write([]byte(`{"instructions":"` + strings.Repeat("y", maxUsageBuf) + `","usage":{"input_tokens":7,"output_tokens":2}}`))
	if got, ok := j.tokens(); !ok || got != (tokens{input: 7, output: 2}) {
		t.Fatalf("json %+v %v", got, ok)
	}
}

// TestStreamWithoutUsageIsEstimated: a 2xx stream that ends without any
// usage is estimated, not counted as nothing; a short JSON answer without
// one (count_tokens) stays free.
func TestStreamWithoutUsageIsEstimated(t *testing.T) {
	var json atomic.Bool
	us := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if json.Load() {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"input_tokens":12}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
	}))
	t.Cleanup(us.Close)
	rep := &reports{}
	g := New(rep.report, nil)
	gs := httptest.NewServer(g)
	t.Cleanup(gs.Close)
	pass := g.Issue("task1", 7, Key{ID: "key1", Value: realKey, Task: "task1"}, upstreamOf(us.URL))
	body := `{"model":"claude-sonnet-4-5","stream":true,"pad":"` + strings.Repeat("z", 3000) + `"}`
	json.Store(true)
	if code, _ := call(t, gs.URL, pass, "/v1/messages", body); code != 200 {
		t.Fatal(code)
	}
	json.Store(false)
	if code, _ := call(t, gs.URL, pass, "/v1/messages", body); code != 200 {
		t.Fatal(code)
	}
	g.Flush(context.Background(), "task1")
	var in, out int64
	for _, it := range rep.all("task1") {
		in, out = in+it.InputTokens, out+it.OutputTokens
	}
	if in < 1000 || out < 1 {
		t.Fatalf("estimate too small: %d in, %d out", in, out)
	}
}

// Neither the real key nor the pass shows in any answer or log line of the
// gateway: refusals, an unreachable provider, a failed usage report
// (security §5.2 item 3).
func TestNoKeyInErrorsOrLogs(t *testing.T) {
	var logs bytes.Buffer
	rep := &reports{fail: true}
	g := New(rep.report, slog.New(slog.NewTextHandler(&logs, nil)))
	gs := httptest.NewServer(g)
	defer gs.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	pass := g.Issue("task1", 7, Key{ID: "key1", Version: 1, Value: realKey, Limits: runnerapi.AgentLimits{RequestsPerMinute: 1}, Task: "task1"},
		upstreamOf(dead.URL))
	var answers []string
	for _, c := range []struct{ pass, path, body string }{
		{pass, "/v1/messages", msg},  // provider unreachable
		{pass, "/v1/models", msg},    // path refused
		{pass, "/v1/messages", `{}`}, // no model
		{pass, "/v1/messages", msg},  // over the request limit
		{"slp_" + realKey, "/v1/messages", msg},
	} {
		code, body := call(t, gs.URL, c.pass, c.path, c.body)
		answers = append(answers, fmt.Sprint(code, " ", body))
	}
	if !strings.HasPrefix(answers[0], "502 ") || !strings.HasPrefix(answers[3], "429 ") {
		t.Fatalf("answers %q", answers)
	}
	g.Flush(context.Background(), "task1")
	out := strings.Join(answers, "\n") + "\n" + logs.String()
	if !strings.Contains(logs.String(), "gateway: upstream") {
		t.Fatalf("the unreachable provider was not logged:\n%s", out)
	}
	for _, secret := range []string{realKey, pass, strings.TrimPrefix(pass, "slp_")} {
		if strings.Contains(out, secret) {
			t.Fatalf("%q leaked:\n%s", secret, out)
		}
	}
}
