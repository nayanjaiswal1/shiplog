package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
)

// Event is one thing the live view shows: the pointer gliding, a click ripple,
// the typing label, chat text, URL and status changes, and video frames.
type Event struct {
	Kind  string  `json:"kind"` // pointer|click|typing|url|status|message|step|frame|error
	X     float64 `json:"x,omitempty"`
	Y     float64 `json:"y,omitempty"`
	Text  string  `json:"text,omitempty"`
	Role  string  `json:"role,omitempty"`  // message: user|assistant|system
	Data  string  `json:"data,omitempty"`  // frame: base64 JPEG
	State string  `json:"state,omitempty"` // status: idle|working|takeover|stopped|done|error
}

// errSensitive tells Claude to hand over instead of typing a secret.
var errSensitive = errors.New("this field takes a password, one-time code or payment detail. Do not fill it: call request_human_takeover")

// Executor runs browser toolset actions against a tab.
type Executor struct {
	Tab    *Tab
	Egress *Egress
	Emit   func(Event)
	Rec    *Recorder
	Glide  time.Duration // how long the overlay pointer takes to reach a target
}

// browserInput is the union of every browser member's input.
type browserInput struct {
	URL    string `json:"url"`
	Depth  int    `json:"depth"`
	Filter string `json:"filter"`
	Ref    string `json:"ref"`
	Query  string `json:"query"`
	Target struct {
		Type string  `json:"type"`
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
		Ref  string  `json:"ref"`
	} `json:"target"`
	From struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	} `json:"from"`
	Value           any       `json:"value"`
	Region          []float64 `json:"region"`
	Modifiers       string    `json:"modifiers"`
	ScrollDirection string    `json:"scroll_direction"`
	ScrollAmount    int       `json:"scroll_amount"`
	Text            string    `json:"text"`
	Repeat          int       `json:"repeat"`
	Duration        float64   `json:"duration"`
}

// Result is a tool result's content: text and/or a base64 PNG.
type Result struct {
	Text  string
	Image string
}

func (x *Executor) emit(e Event) {
	if x.Emit != nil {
		x.Emit(e)
	}
}

// glideTo shows the pointer moving to x,y and waits for it to arrive.
func (x *Executor) glideTo(ctx context.Context, px, py float64) {
	x.emit(Event{Kind: "pointer", X: px, Y: py})
	if x.Glide > 0 {
		select {
		case <-time.After(x.Glide):
		case <-ctx.Done():
		}
	}
}

// point resolves a click target to viewport pixels and the element there.
func (x *Executor) point(ctx context.Context, in browserInput) (float64, float64, Element, error) {
	if in.Target.Ref != "" || in.Target.Type == "ref" {
		el, ok := x.Tab.refs.get(in.Target.Ref)
		if !ok {
			return 0, 0, Element{}, errStale(in.Target.Ref)
		}
		px, py, err := x.Tab.Center(ctx, el.Backend)
		if err != nil {
			return 0, 0, Element{}, fmt.Errorf("%s: %w", in.Target.Ref, err)
		}
		return px, py, el, nil
	}
	px, py := in.Target.X, in.Target.Y
	if px < 0 || py < 0 || px >= ViewportW || py >= ViewportH {
		return 0, 0, Element{}, fmt.Errorf("coordinate (%v, %v) is outside the %dx%d viewport", px, py, ViewportW, ViewportH)
	}
	el, _ := x.Tab.elementAt(ctx, px, py)
	return px, py, el, nil
}

// Run executes one browser member. A non-nil error becomes an is_error result.
func (x *Executor) Run(ctx context.Context, name string, raw json.RawMessage) (Result, error) {
	var in browserInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return Result{}, fmt.Errorf("invalid input: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	defer x.Tab.Refresh(ctx)
	res, err := x.run(ctx, name, in)
	if err != nil {
		return res, err
	}
	// A page that tried to open a window is followed in this tab.
	if u := x.Tab.takePopup(); u != "" {
		if checked, cerr := x.Egress.CheckURL(ctx, u); cerr == nil {
			if nerr := x.Tab.Navigate(ctx, checked); nerr == nil {
				res.Text = strings.TrimSpace(res.Text + "\nThe page opened " + checked + "; it is now loaded in this tab.")
				x.record(Step{Action: "navigate", URL: checked})
			}
		}
	}
	if x.Rec != nil {
		u, _ := x.Tab.URL(ctx)
		x.Rec.addAPI(u, x.Tab.TakeNetLog())
	}
	return res, nil
}

func (x *Executor) record(s Step) {
	if x.Rec != nil {
		x.Rec.add(s)
	}
}

func (x *Executor) run(ctx context.Context, name string, in browserInput) (Result, error) {
	tab := x.Tab
	switch name {
	case "navigate":
		switch strings.ToLower(in.URL) {
		case "back", "forward", "reload":
			if err := tab.History(ctx, strings.ToLower(in.URL)); err != nil {
				return Result{}, err
			}
			u, _ := tab.URL(ctx)
			x.emit(Event{Kind: "url", Text: u})
			return Result{Text: "Now at " + u}, nil
		}
		u, err := x.Egress.CheckURL(ctx, in.URL)
		if err != nil {
			return Result{}, err
		}
		x.emit(Event{Kind: "url", Text: u})
		if err := tab.Navigate(ctx, u); err != nil {
			return Result{}, err
		}
		x.record(Step{Action: "navigate", URL: u})
		cur, title := tab.URL(ctx)
		x.emit(Event{Kind: "url", Text: cur})
		return Result{Text: fmt.Sprintf("Loaded %s (%s)", cur, clean(title, 200))}, nil

	case "screenshot":
		img, err := tab.Screenshot(ctx, nil)
		return Result{Image: img}, err

	case "zoom":
		if len(in.Region) != 4 || in.Region[2] <= in.Region[0] || in.Region[3] <= in.Region[1] {
			return Result{}, errors.New("region must be [x0, y0, x1, y1] with x1 > x0 and y1 > y0")
		}
		w, h := in.Region[2]-in.Region[0], in.Region[3]-in.Region[1]
		scale := math.Min(4, math.Min(ViewportW/w, ViewportH/h))
		img, err := tab.Screenshot(ctx, &page.Viewport{X: in.Region[0], Y: in.Region[1], Width: w, Height: h, Scale: math.Max(1, scale)})
		return Result{Image: img}, err

	case "left_click", "right_click", "middle_click", "double_click", "triple_click":
		px, py, el, err := x.point(ctx, in)
		if err != nil {
			return Result{}, err
		}
		mods, err := ParseModifiers(in.Modifiers)
		if err != nil {
			return Result{}, err
		}
		btn, clicks := input.MouseButtonLeft, int64(1)
		switch name {
		case "right_click":
			btn = input.MouseButtonRight
		case "middle_click":
			btn = input.MouseButtonMiddle
		case "double_click":
			clicks = 2
		case "triple_click":
			clicks = 3
		}
		x.glideTo(ctx, px, py)
		x.emit(Event{Kind: "click", X: px, Y: py})
		if err := tab.Click(ctx, px, py, btn, clicks, mods); err != nil {
			return Result{}, err
		}
		if name == "left_click" || name == "double_click" {
			act := map[string]string{"left_click": "click", "double_click": "dblclick"}[name]
			x.record(Step{Action: act, Role: el.Role, Name: el.Name, X: int(px), Y: int(py)})
		}
		x.settle(ctx)
		return Result{Text: fmt.Sprintf("Clicked at (%d, %d)%s", int(px), int(py), describe(el))}, nil

	case "hover", "mouse_move":
		px, py, el, err := x.point(ctx, in)
		if err != nil {
			return Result{}, err
		}
		x.glideTo(ctx, px, py)
		if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMouseMoved, px, py, input.MouseButtonNone, 0, 0); err != nil {
			return Result{}, err
		}
		if name == "hover" {
			x.record(Step{Action: "hover", Role: el.Role, Name: el.Name, X: int(px), Y: int(py)})
		}
		return Result{Text: fmt.Sprintf("Pointer at (%d, %d)%s", int(px), int(py), describe(el))}, nil

	case "left_mouse_down", "left_mouse_up":
		px, py, _, err := x.point(ctx, in)
		if err != nil {
			return Result{}, err
		}
		typ := input.DispatchMouseEventTypeMousePressed
		if name == "left_mouse_up" {
			typ = input.DispatchMouseEventTypeMouseReleased
		}
		x.glideTo(ctx, px, py)
		return Result{Text: "Done"}, tab.Mouse(ctx, typ, px, py, input.MouseButtonLeft, 1, 0)

	case "left_click_drag":
		fx, fy := in.From.X, in.From.Y
		tx, ty := in.Target.X, in.Target.Y
		x.glideTo(ctx, fx, fy)
		if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMouseMoved, fx, fy, input.MouseButtonNone, 0, 0); err != nil {
			return Result{}, err
		}
		if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMousePressed, fx, fy, input.MouseButtonLeft, 1, 0); err != nil {
			return Result{}, err
		}
		for i := 1; i <= 10; i++ { // intermediate moves so drag handlers fire
			f := float64(i) / 10
			if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMouseMoved, fx+(tx-fx)*f, fy+(ty-fy)*f, input.MouseButtonLeft, 0, 0); err != nil {
				return Result{}, err
			}
		}
		x.emit(Event{Kind: "pointer", X: tx, Y: ty})
		return Result{Text: "Dragged"}, tab.Mouse(ctx, input.DispatchMouseEventTypeMouseReleased, tx, ty, input.MouseButtonLeft, 1, 0)

	case "scroll":
		amount := in.ScrollAmount
		if amount <= 0 {
			amount = 3
		}
		px, py := in.Target.X, in.Target.Y
		if px <= 0 && py <= 0 {
			px, py = ViewportW/2, ViewportH/2
		}
		d := float64(min(amount, 50) * 100)
		var dx, dy float64
		switch in.ScrollDirection {
		case "up":
			dy = -d
		case "down":
			dy = d
		case "left":
			dx = -d
		case "right":
			dx = d
		default:
			return Result{}, fmt.Errorf("scroll_direction must be up, down, left or right")
		}
		x.emit(Event{Kind: "pointer", X: px, Y: py})
		if err := tab.Wheel(ctx, px, py, dx, dy); err != nil {
			return Result{}, err
		}
		x.settle(ctx)
		return Result{Text: "Scrolled " + in.ScrollDirection}, nil

	case "scroll_to":
		el, ok := tab.refs.get(in.Target.Ref)
		if !ok {
			return Result{}, errStale(in.Target.Ref)
		}
		px, py, err := tab.Center(ctx, el.Backend)
		if err != nil {
			return Result{}, err
		}
		x.emit(Event{Kind: "pointer", X: px, Y: py})
		return Result{Text: "Scrolled to " + in.Target.Ref}, nil

	case "type":
		if len(in.Text) > 5000 {
			return Result{}, errors.New("text is longer than 5000 characters")
		}
		if tab.FocusedSensitive(ctx) {
			return Result{}, errSensitive
		}
		x.emit(Event{Kind: "typing", Text: in.Text})
		if err := tab.InsertText(ctx, in.Text); err != nil {
			return Result{}, err
		}
		x.emit(Event{Kind: "typing"})
		x.record(Step{Action: "type", Text: in.Text})
		return Result{Text: "Typed"}, nil

	case "key":
		repeat := max(1, min(in.Repeat, 100))
		x.emit(Event{Kind: "typing", Text: in.Text})
		err := tab.Press(ctx, in.Text, repeat)
		x.emit(Event{Kind: "typing"})
		if err != nil {
			return Result{}, err
		}
		for range repeat {
			x.record(Step{Action: "key", Text: in.Text})
		}
		x.settle(ctx)
		return Result{Text: "Pressed " + in.Text}, nil

	case "wait":
		d := time.Duration(math.Min(math.Max(in.Duration, 0), 10) * float64(time.Second))
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
		return Result{Text: "Waited"}, nil

	case "read_page":
		text, err := tab.ReadPage(ctx, in.Filter, in.Depth, in.Ref)
		return Result{Text: text}, err

	case "find":
		if strings.TrimSpace(in.Query) == "" {
			return Result{}, errors.New("query is required")
		}
		text, err := tab.Find(ctx, in.Query)
		return Result{Text: text}, err

	case "get_page_text":
		text, err := tab.PageText(ctx)
		return Result{Text: text}, err

	case "form_input":
		el, ok := tab.refs.get(in.Target.Ref)
		if !ok {
			return Result{}, errStale(in.Target.Ref)
		}
		if tab.Sensitive(ctx, el.Backend) {
			return Result{}, errSensitive
		}
		if px, py, err := tab.Center(ctx, el.Backend); err == nil {
			x.glideTo(ctx, px, py)
		}
		x.emit(Event{Kind: "typing", Text: fmt.Sprint(in.Value)})
		err := tab.SetValue(ctx, el.Backend, in.Value)
		x.emit(Event{Kind: "typing"})
		if err != nil {
			return Result{}, err
		}
		x.record(Step{Action: "select", Role: el.Role, Name: el.Name, Value: in.Value})
		return Result{Text: "Set " + in.Target.Ref}, nil
	}
	return Result{}, fmt.Errorf("%s is not available in this browser", name)
}

// settle gives the page a moment to react (navigation, fetch, re-render).
func (x *Executor) settle(ctx context.Context) {
	select {
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
	}
	if u, _ := x.Tab.URL(ctx); u != "" {
		x.emit(Event{Kind: "url", Text: u})
	}
}

func describe(el Element) string {
	if el.Role == "" {
		return ""
	}
	return fmt.Sprintf(" on %s %q", el.Role, el.Name)
}

// elementAt names the interactive element under a point, so a coordinate click
// is saved as "click button Search" and survives layout changes.
func (tab *Tab) elementAt(ctx context.Context, px, py float64) (Element, bool) {
	loc, err := cdp.Call(ctx, tab.t, dom.GetNodeForLocation, dom.GetNodeForLocationParams{X: int64(px), Y: int64(py)})
	if err != nil || loc.BackendNodeID == 0 {
		return Element{}, false
	}
	res, err := cdp.Call(ctx, tab.t, accessibility.GetPartialAXTree, accessibility.GetPartialAXTreeParams{BackendNodeID: loc.BackendNodeID, FetchRelatives: ptr(true)})
	if err != nil {
		return Element{}, false
	}
	byID := map[accessibility.NodeID]*accessibility.Node{}
	var n *accessibility.Node
	for _, a := range res.Nodes {
		byID[a.NodeID] = a
		if a.BackendDOMNodeID == loc.BackendNodeID && n == nil {
			n = a
		}
	}
	for ; n != nil; n = byID[n.ParentID] {
		role := axString(n.Role)
		if interactiveRoles[role] && !n.Ignored {
			return Element{Backend: n.BackendDOMNodeID, Role: role, Name: clean(axString(n.Name), 200)}, true
		}
	}
	return Element{}, false
}
