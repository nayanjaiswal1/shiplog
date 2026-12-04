package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/chromedp/cdproto/input"
)

// StepResult is the outcome of one replayed step.
type StepResult struct {
	Index int    `json:"index"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Ms    int64  `json:"ms"`
}

// RunResult is a whole replay.
type RunResult struct {
	Passed bool         `json:"passed"`
	Steps  []StepResult `json:"steps"`
	Ms     int64        `json:"ms"`
}

// stepWait is how long a step polls for its element or check to appear.
const stepWait = 8 * time.Second

func describeCheck(st Step) string {
	switch st.Action {
	case "expect_text":
		return fmt.Sprintf("text %q is visible", st.Text)
	case "expect_url":
		return fmt.Sprintf("URL contains %q", st.Text)
	case "expect_element":
		return fmt.Sprintf("%s %q is present", st.Role, st.Name)
	case "expect_api":
		return fmt.Sprintf("%s %s returns %dxx", st.Method, st.Path, st.Status/100)
	}
	return st.Action
}

// checkStep verifies an expect_text/url/element step once.
func checkStep(ctx context.Context, tab *Tab, st Step) error {
	switch st.Action {
	case "expect_text":
		if strings.TrimSpace(st.Text) == "" {
			return errors.New("text is required")
		}
		body, err := tab.PageText(ctx)
		if err != nil {
			return err
		}
		if !strings.Contains(strings.ToLower(body), strings.ToLower(st.Text)) {
			return fmt.Errorf("text %q is not on the page", st.Text)
		}
	case "expect_url":
		if strings.TrimSpace(st.Text) == "" {
			return errors.New("text is required")
		}
		u, _ := tab.URL(ctx)
		if !strings.Contains(u, st.Text) {
			return fmt.Errorf("URL %s does not contain %q", u, st.Text)
		}
	case "expect_element":
		if st.Role == "" {
			return errors.New("role is required")
		}
		if _, err := tab.LocateRoleName(ctx, st.Role, st.Name); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s is not a check", st.Action)
	}
	return nil
}

// poll retries fn until it succeeds or stepWait passes.
func poll(ctx context.Context, fn func() error) error {
	deadline := time.Now().Add(stepWait)
	for {
		err := fn()
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Replay runs a saved test with no model calls. It stops at the first failure.
func Replay(ctx context.Context, tab *Tab, eg *Egress, spec Spec, emit func(Event)) RunResult {
	if emit == nil {
		emit = func(Event) {}
	}
	x := &Executor{Tab: tab, Egress: eg, Emit: emit}
	start := time.Now()
	res := RunResult{Passed: true}
	var api []NetEntry
	for i, st := range spec.Steps {
		t0 := time.Now()
		err := replayStep(ctx, x, st, &api)
		r := StepResult{Index: i, OK: err == nil, Ms: time.Since(t0).Milliseconds()}
		if err != nil {
			r.Error = err.Error()
			res.Passed = false
		}
		res.Steps = append(res.Steps, r)
		emit(Event{Kind: "step", Text: fmt.Sprintf("%d. %s", i+1, stepLabel(st)), State: map[bool]string{true: "ok", false: "failed"}[err == nil]})
		if err != nil {
			break
		}
	}
	res.Ms = time.Since(start).Milliseconds()
	return res
}

func stepLabel(st Step) string {
	switch st.Action {
	case "navigate":
		return "Open " + st.URL
	case "click", "dblclick", "hover":
		if st.Role != "" {
			return fmt.Sprintf("%s %s %q", st.Action, st.Role, st.Name)
		}
		return fmt.Sprintf("%s at (%d, %d)", st.Action, st.X, st.Y)
	case "type":
		return fmt.Sprintf("Type %q", st.Text)
	case "key":
		return "Press " + st.Text
	case "select":
		return fmt.Sprintf("Set %s %q to %v", st.Role, st.Name, st.Value)
	}
	return "Check " + describeCheck(st)
}

func replayStep(ctx context.Context, x *Executor, st Step, api *[]NetEntry) error {
	tab := x.Tab
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	defer func() { *api = append(*api, tab.TakeNetLog()...) }()
	switch st.Action {
	case "navigate":
		u, err := x.Egress.CheckURL(sctx, st.URL)
		if err != nil {
			return err
		}
		x.emit(Event{Kind: "url", Text: u})
		return tab.Navigate(sctx, u)
	case "click", "dblclick", "hover":
		px, py := float64(st.X), float64(st.Y)
		if st.Role != "" {
			if err := poll(sctx, func() error {
				el, err := tab.LocateRoleName(sctx, st.Role, st.Name)
				if err != nil {
					return err
				}
				px, py, err = tab.Center(sctx, el.Backend)
				return err
			}); err != nil {
				return err
			}
		}
		x.glideTo(sctx, px, py)
		if st.Action == "hover" {
			return tab.Mouse(sctx, input.DispatchMouseEventTypeMouseMoved, px, py, input.MouseButtonNone, 0, 0)
		}
		clicks := int64(1)
		if st.Action == "dblclick" {
			clicks = 2
		}
		x.emit(Event{Kind: "click", X: px, Y: py})
		err := tab.Click(sctx, px, py, input.MouseButtonLeft, clicks, 0)
		x.settle(sctx)
		return err
	case "type":
		x.emit(Event{Kind: "typing", Text: st.Text})
		defer x.emit(Event{Kind: "typing"})
		return tab.InsertText(sctx, st.Text)
	case "key":
		err := tab.Press(sctx, st.Text, 1)
		x.settle(sctx)
		return err
	case "select":
		return poll(sctx, func() error {
			el, err := tab.LocateRoleName(sctx, st.Role, st.Name)
			if err != nil {
				return err
			}
			return tab.SetValue(sctx, el.Backend, st.Value)
		})
	case "expect_text", "expect_url", "expect_element":
		return poll(sctx, func() error { return checkStep(sctx, tab, st) })
	case "expect_api":
		return poll(sctx, func() error {
			*api = append(*api, tab.TakeNetLog()...)
			for _, e := range *api {
				u, err := url.Parse(e.URL)
				if err == nil && e.Method == st.Method && u.Path == st.Path {
					if int(e.Status/100*100) == st.Status {
						return nil
					}
					return fmt.Errorf("%s %s returned %d, expected %dxx", st.Method, st.Path, e.Status, st.Status/100)
				}
			}
			return fmt.Errorf("the page never called %s %s", st.Method, st.Path)
		})
	}
	return fmt.Errorf("unknown step %q", st.Action)
}
