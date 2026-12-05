package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/testsite"
)

// newTestTab starts Chrome against the test shop. It needs Chrome installed;
// CI runners have it.
func newTestTab(t *testing.T) (*Tab, *Egress, string) {
	t.Helper()
	site := httptest.NewServer(testsite.Handler())
	t.Cleanup(site.Close)
	host := strings.TrimPrefix(site.URL, "http://")
	eg, err := NewEgress([]string{host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eg.Close() })
	b, err := NewBrowser("", eg.Addr(), false)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || strings.Contains(err.Error(), "executable file not found") {
			t.Skip("Chrome is not installed")
		}
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	tab, err := b.NewTab()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tab.Close)
	return tab, eg, site.URL
}

func run(t *testing.T, x *Executor, name string, input any) Result {
	t.Helper()
	raw, _ := json.Marshal(input)
	res, err := x.Run(context.Background(), name, raw)
	if err != nil {
		t.Fatalf("%s %s: %v", name, raw, err)
	}
	return res
}

func refOf(t *testing.T, text, role, name string) string {
	t.Helper()
	m := regexp.MustCompile(role + ` "` + regexp.QuoteMeta(name) + `"[^\[\n]*\[(ref_\d+)\]`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no %s %q in:\n%s", role, name, text)
	}
	return m[1]
}

// TestSearchAndReplay is the spec's flow: search for "shoes", click the second
// result; then the recorded steps replay with no AI.
func TestSearchAndReplay(t *testing.T) {
	tab, eg, base := newTestTab(t)
	var events []Event
	x := &Executor{Tab: tab, Egress: eg, Rec: &Recorder{}, Emit: func(e Event) { events = append(events, e) }}

	run(t, x, "navigate", map[string]any{"url": base + "/"})
	page := run(t, x, "read_page", map[string]any{"filter": "interactive"}).Text
	box := refOf(t, page, "searchbox", "Search products")
	run(t, x, "left_click", map[string]any{"target": map[string]any{"type": "ref", "ref": box}})
	run(t, x, "type", map[string]any{"text": "shoes"})
	run(t, x, "key", map[string]any{"text": "Enter"})
	run(t, x, "wait", map[string]any{"duration": 0.5})

	found := run(t, x, "find", map[string]any{"query": "Canvas shoes link"}).Text
	second := refOf(t, found, "link", "Canvas shoes")
	run(t, x, "left_click", map[string]any{"target": map[string]any{"type": "ref", "ref": second}})
	if u, _ := tab.URL(context.Background()); !strings.HasSuffix(u, "/product/2") {
		t.Fatalf("after clicking the second result, URL = %s", u)
	}
	// Images leave as base64: the PNG goes to the model, the JPEG frames to the UI.
	if png, err := base64.StdEncoding.DecodeString(run(t, x, "screenshot", map[string]any{}).Image); err != nil || !bytes.HasPrefix(png, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("screenshot is not a base64 PNG: %v", err)
	}
	frames := make(chan Frame, 1)
	if err := tab.Cast(true, func(f Frame) {
		select {
		case frames <- f:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-frames:
		if jpg, err := base64.StdEncoding.DecodeString(f.JPEG); err != nil || !bytes.HasPrefix(jpg, []byte{0xff, 0xd8}) {
			t.Fatalf("frame is not a base64 JPEG: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no screencast frame")
	}
	_ = tab.Cast(false, nil)

	kinds := map[string]bool{}
	for _, e := range events {
		kinds[e.Kind] = true
	}
	for _, k := range []string{"pointer", "click", "typing", "url"} {
		if !kinds[k] {
			t.Errorf("no %q event emitted", k)
		}
	}

	st := Step{Action: "expect_text", Text: "Price: ₹1999"}
	if err := checkStep(context.Background(), tab, st); err != nil {
		t.Fatal(err)
	}
	x.record(st)

	steps := x.Rec.Steps()
	var actions []string
	for _, s := range steps {
		actions = append(actions, s.Action)
	}
	got := strings.Join(actions, ",")
	for _, want := range []string{"navigate", "click", "type", "key", "expect_api", "expect_text"} {
		if !strings.Contains(got, want) {
			t.Errorf("recorded steps %s lack %s", got, want)
		}
	}
	for _, s := range steps {
		if s.Action == "click" && s.Name == "Canvas shoes" && s.Role != "link" {
			t.Errorf("second-result click recorded as %+v", s)
		}
	}

	// Replay in a fresh page, no model calls.
	if err := tab.Navigate(context.Background(), "about:blank"); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Name: "search shoes", Steps: steps}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res := Replay(ctx, tab, eg, spec, nil)
	if !res.Passed {
		t.Fatalf("replay failed: %+v\nsteps: %+v", res, steps)
	}

	// A changed page fails the replay at the right step.
	spec.Steps = append(spec.Steps, Step{Action: "expect_text", Text: "Out of stock"})
	if res := Replay(ctx, tab, eg, spec, nil); res.Passed || res.Steps[len(res.Steps)-1].OK {
		t.Fatalf("replay should fail on the missing text: %+v", res)
	}
}

// The agent must not type into password fields, and blocked URLs stay blocked.
func TestGuards(t *testing.T) {
	tab, eg, base := newTestTab(t)
	x := &Executor{Tab: tab, Egress: eg, Rec: &Recorder{}}
	run(t, x, "navigate", map[string]any{"url": base + "/login"})
	page := run(t, x, "read_page", map[string]any{"filter": "interactive"}).Text

	pw := regexp.MustCompile(`textbox "Password"[^\[\n]*\[(ref_\d+)\]`).FindStringSubmatch(page)
	if pw == nil {
		t.Fatalf("no password box in:\n%s", page)
	}
	run(t, x, "left_click", map[string]any{"target": map[string]any{"type": "ref", "ref": pw[1]}})
	raw, _ := json.Marshal(map[string]any{"text": "hunter2"})
	if _, err := x.Run(context.Background(), "type", raw); !errors.Is(err, errSensitive) {
		t.Fatalf("typing into a password field: err = %v, want errSensitive", err)
	}
	raw, _ = json.Marshal(map[string]any{"target": map[string]any{"type": "ref", "ref": pw[1]}, "value": "hunter2"})
	if _, err := x.Run(context.Background(), "form_input", raw); !errors.Is(err, errSensitive) {
		t.Fatalf("form_input on a password field: err = %v, want errSensitive", err)
	}
	for _, s := range x.Rec.Steps() {
		if strings.Contains(s.Text, "hunter2") {
			t.Fatal("a secret was recorded")
		}
	}

	for _, u := range []string{"http://127.0.0.1:1/", "file:///etc/hosts", "http://169.254.169.254/"} {
		raw, _ := json.Marshal(map[string]any{"url": u})
		if _, err := x.Run(context.Background(), "navigate", raw); err == nil {
			t.Errorf("navigate %s was allowed", u)
		}
	}
	// A page script cannot reach an internal address either: the proxy refuses it.
	var status string
	if err := tab.eval(context.Background(), `fetch("http://127.0.0.1:1/").then(r => String(r.status)).catch(() => "blocked")`, &status); err != nil {
		t.Fatal(err)
	}
	if status != "blocked" && status != "403" {
		t.Errorf("page fetch to an internal address: %s", status)
	}
}
