package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
)

const maxReadChars = 50_000

// interactiveRoles are the roles read_page's "interactive" filter keeps.
var interactiveRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true,
	"checkbox": true, "radio": true, "menuitem": true, "menuitemcheckbox": true, "menuitemradio": true,
	"tab": true, "switch": true, "slider": true, "option": true, "listbox": true, "spinbutton": true,
	"treeitem": true,
}

// skipRoles carry no information of their own; their children are kept.
var skipRoles = map[string]bool{"generic": true, "none": true, "InlineTextBox": true, "LineBreak": true, "presentation": true}

// Element is what a ref points at. Role and Name also identify the element in
// a saved test, so replays survive layout changes.
type Element struct {
	Backend cdp.BackendNodeID
	Role    string
	Name    string
}

// refTable maps ref_N to elements for one page. Refs are never renumbered until
// the tab navigates, so refs Claude still holds stay valid.
type refTable struct {
	mu     sync.Mutex
	byRef  map[string]Element
	byNode map[cdp.BackendNodeID]string
}

func newRefTable() *refTable { r := &refTable{}; r.reset(); return r }

func (r *refTable) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byRef = map[string]Element{}
	r.byNode = map[cdp.BackendNodeID]string{}
}

func (r *refTable) refFor(el Element) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ref, ok := r.byNode[el.Backend]; ok {
		r.byRef[ref] = el
		return ref
	}
	ref := fmt.Sprintf("ref_%d", len(r.byRef)+1)
	r.byRef[ref] = el
	r.byNode[el.Backend] = ref
	return ref
}

func (r *refTable) get(ref string) (Element, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	el, ok := r.byRef[ref]
	return el, ok
}

func errStale(ref string) error {
	return fmt.Errorf("%s is stale or not found on the current page. Re-read the page to get fresh references", ref)
}

// clean makes page-supplied text safe to show Claude: no control characters
// (which could fake tool output structure), bounded length.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

func axString(v *accessibility.Value) string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	var s any
	if json.Unmarshal(v.Value, &s) != nil {
		return ""
	}
	switch x := s.(type) {
	case string:
		return x
	case float64, bool:
		return fmt.Sprint(x)
	}
	return ""
}

type axTree struct {
	nodes map[accessibility.NodeID]*accessibility.Node
	root  *accessibility.Node
}

func (tab *Tab) axTree(ctx context.Context) (*axTree, error) {
	res, err := cdp.Call(ctx, tab.t, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
	if err != nil {
		return nil, fmt.Errorf("read accessibility tree: %w", err)
	}
	t := &axTree{nodes: make(map[accessibility.NodeID]*accessibility.Node, len(res.Nodes))}
	for _, n := range res.Nodes {
		t.nodes[n.NodeID] = n
		if n.ParentID == "" && t.root == nil {
			t.root = n
		}
	}
	if t.root == nil {
		return nil, errors.New("page has no accessibility tree yet")
	}
	return t, nil
}

func (t *axTree) walk(n *accessibility.Node, fn func(n *accessibility.Node, depth int) bool, depth int) {
	if fn(n, depth) {
		for _, id := range n.ChildIDs {
			if c := t.nodes[id]; c != nil {
				t.walk(c, fn, depth+1)
			}
		}
	}
}

// ReadPage renders the accessibility tree as tagged lines, e.g.
// `button "Search" [ref_2]`. filter is "", "interactive" or "all".
func (tab *Tab) ReadPage(ctx context.Context, filter string, maxDepth int, scope string) (string, error) {
	t, err := tab.axTree(ctx)
	if err != nil {
		return "", err
	}
	if maxDepth <= 0 {
		maxDepth = 15
	}
	start := t.root
	if scope != "" {
		el, ok := tab.refs.get(scope)
		if !ok {
			return "", errStale(scope)
		}
		start = nil
		for _, n := range t.nodes {
			if n.BackendDOMNodeID == el.Backend {
				start = n
				break
			}
		}
		if start == nil {
			return "", errStale(scope)
		}
	}
	var b strings.Builder
	truncated := false
	t.walk(start, func(n *accessibility.Node, depth int) bool {
		if depth > maxDepth || truncated {
			return false
		}
		if n.Ignored {
			return true
		}
		role, name := axString(n.Role), clean(axString(n.Name), 200)
		if skipRoles[role] || role == "RootWebArea" {
			return true
		}
		inter := interactiveRoles[role]
		if filter == "interactive" && !inter {
			return true
		}
		line := ""
		switch {
		case role == "StaticText":
			if name == "" {
				return true
			}
			line = fmt.Sprintf("text %q", name)
		default:
			if name == "" && !inter {
				return true
			}
			line = fmt.Sprintf("%s %q", role, name)
			if v := clean(axString(n.Value), 100); v != "" && inter {
				line += fmt.Sprintf(" value=%q", v)
			}
			if n.BackendDOMNodeID != 0 {
				line += " [" + tab.refs.refFor(Element{Backend: n.BackendDOMNodeID, Role: role, Name: name}) + "]"
			}
		}
		if b.Len()+len(line) > maxReadChars {
			truncated = true
			return false
		}
		b.WriteString(strings.Repeat(" ", min(depth, 10)))
		b.WriteString(line)
		b.WriteByte('\n')
		return true
	}, 0)
	if truncated {
		b.WriteString("[truncated at 50,000 characters; read again with a smaller depth or a ref]\n")
	}
	if b.Len() == 0 {
		return "(no readable elements)", nil
	}
	return b.String(), nil
}

// Find returns up to 20 elements whose role and name best match the query.
func (tab *Tab) Find(ctx context.Context, query string) (string, error) {
	t, err := tab.axTree(ctx)
	if err != nil {
		return "", err
	}
	words := strings.Fields(strings.ToLower(query))
	type hit struct {
		line  string
		score int
	}
	var hits []hit
	t.walk(t.root, func(n *accessibility.Node, _ int) bool {
		if n.Ignored || n.BackendDOMNodeID == 0 {
			return true
		}
		role, name := axString(n.Role), clean(axString(n.Name), 200)
		if skipRoles[role] || role == "StaticText" || role == "RootWebArea" || name == "" && !interactiveRoles[role] {
			return true
		}
		hay := strings.ToLower(role + " " + name)
		score := 0
		for _, w := range words {
			if strings.Contains(hay, w) {
				score++
			}
		}
		if interactiveRoles[role] {
			score *= 2
		}
		if score > 0 {
			ref := tab.refs.refFor(Element{Backend: n.BackendDOMNodeID, Role: role, Name: name})
			hits = append(hits, hit{fmt.Sprintf("%s %q [%s]", role, name, ref), score})
		}
		return true
	}, 0)
	// ponytail: keyword overlap, not embeddings; fine for "search field"-style queries.
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	if len(hits) == 0 {
		return "No matching elements. Try read_page.", nil
	}
	var b strings.Builder
	for i, h := range hits {
		if i == 20 {
			break
		}
		b.WriteString(h.line + "\n")
	}
	return b.String(), nil
}

// LocateRoleName finds the first element with this role and name, the way a
// saved test addresses an element. An exact name wins over a substring.
func (tab *Tab) LocateRoleName(ctx context.Context, role, name string) (Element, error) {
	t, err := tab.axTree(ctx)
	if err != nil {
		return Element{}, err
	}
	var exact, partial *Element
	lname := strings.ToLower(name)
	t.walk(t.root, func(n *accessibility.Node, _ int) bool {
		if exact != nil {
			return false
		}
		if n.Ignored || n.BackendDOMNodeID == 0 || axString(n.Role) != role {
			return true
		}
		nm := clean(axString(n.Name), 200)
		el := Element{Backend: n.BackendDOMNodeID, Role: role, Name: nm}
		if nm == name {
			exact = &el
		} else if partial == nil && name != "" && strings.Contains(strings.ToLower(nm), lname) {
			partial = &el
		}
		return true
	}, 0)
	switch {
	case exact != nil:
		return *exact, nil
	case partial != nil:
		return *partial, nil
	}
	return Element{}, fmt.Errorf("no %s named %q on the page", role, name)
}

// Center scrolls the element into view and returns its center in viewport pixels.
func (tab *Tab) Center(ctx context.Context, id cdp.BackendNodeID) (float64, float64, error) {
	_, _ = cdp.Call(ctx, tab.t, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{BackendNodeID: id})
	res, err := cdp.Call(ctx, tab.t, dom.GetBoxModel, dom.GetBoxModelParams{BackendNodeID: id})
	if err != nil || res.Model == nil || len(res.Model.Border) < 8 {
		return 0, 0, errors.New("element is not visible")
	}
	q := res.Model.Border
	x := (q[0] + q[2] + q[4] + q[6]) / 4
	y := (q[1] + q[3] + q[5] + q[7]) / 4
	if x < 0 || y < 0 || x > ViewportW || y > ViewportH {
		return 0, 0, errors.New("element is outside the viewport")
	}
	return x, y, nil
}

// isolated returns an execution context the page's own scripts cannot see or
// tamper with (they could otherwise patch DOM getters we read).
func (tab *Tab) isolated(ctx context.Context) (runtime.ExecutionContextID, error) {
	ft, err := cdp.Call(ctx, tab.t, page.GetFrameTree, cdp.Empty{})
	if err != nil || ft.FrameTree == nil || ft.FrameTree.Frame == nil {
		return 0, fmt.Errorf("frame tree: %w", err)
	}
	w, err := cdp.Call(ctx, tab.t, page.CreateIsolatedWorld, page.CreateIsolatedWorldParams{FrameID: ft.FrameTree.Frame.ID, WorldName: "shiplog"})
	if err != nil {
		return 0, fmt.Errorf("isolated world: %w", err)
	}
	return w.ExecutionContextID, nil
}

func ptr[T any](v T) *T { return &v }

// eval runs a JS expression in the isolated world and decodes its JSON value.
func (tab *Tab) eval(ctx context.Context, expr string, out any) error {
	cid, err := tab.isolated(ctx)
	if err != nil {
		return err
	}
	res, err := cdp.Call(ctx, tab.t, runtime.Evaluate, runtime.EvaluateParams{Expression: expr, ContextID: cid, ReturnByValue: ptr(true), AwaitPromise: ptr(true)})
	if err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		return fmt.Errorf("script error: %s", res.ExceptionDetails.Text)
	}
	if out == nil || res.Result == nil || len(res.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(res.Result.Value, out)
}

// callOn runs fn (a JS function source) with the element as `this` in the
// isolated world, passing args, and decodes the JSON result.
func (tab *Tab) callOn(ctx context.Context, id cdp.BackendNodeID, fn string, out any, args ...any) error {
	cid, err := tab.isolated(ctx)
	if err != nil {
		return err
	}
	obj, err := cdp.Call(ctx, tab.t, dom.ResolveNode, dom.ResolveNodeParams{BackendNodeID: id, ExecutionContextID: cid})
	if err != nil || obj.Object == nil {
		return errors.New("element is gone")
	}
	var cargs []*runtime.CallArgument
	for _, a := range args {
		raw, err := json.Marshal(a)
		if err != nil {
			return err
		}
		cargs = append(cargs, &runtime.CallArgument{Value: raw})
	}
	res, err := cdp.Call(ctx, tab.t, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		FunctionDeclaration: fn, ObjectID: obj.Object.ObjectID, Arguments: cargs, ReturnByValue: ptr(true),
	})
	if err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		return fmt.Errorf("script error: %s", res.ExceptionDetails.Text)
	}
	if out == nil || res.Result == nil || len(res.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(res.Result.Value, out)
}

// sensitiveJS decides whether an element takes a secret: passwords, one-time
// codes, payment card fields. Labels are checked too, since many forms use
// plain text inputs for OTPs and card numbers.
const sensitiveJS = `function(){
  const el = this && this.nodeType === 1 ? this : null;
  if (!el) return false;
  const t = (el.getAttribute('type')||'').toLowerCase();
  const ac = (el.getAttribute('autocomplete')||'').toLowerCase();
  if (t === 'password') return true;
  if (/(^|\s)(cc-|current-password|new-password|one-time-code)/.test(ac)) return true;
  const label = [el.name, el.id, el.getAttribute('aria-label'), el.getAttribute('placeholder'),
    ...(el.labels ? Array.from(el.labels).map(l => l.textContent) : [])].join(' ').toLowerCase();
  return /pass(word|code)|\botp\b|one.?time|verification code|\bcvv\b|\bcvc\b|card.?number|security code|\bpin\b|\bssn\b|aadhaar|upi pin/.test(label);
}`

// Sensitive reports whether the element takes a secret.
func (tab *Tab) Sensitive(ctx context.Context, id cdp.BackendNodeID) bool {
	var yes bool
	if err := tab.callOn(ctx, id, sensitiveJS, &yes); err != nil {
		return false
	}
	return yes
}

// FocusedSensitive reports whether the focused element takes a secret.
func (tab *Tab) FocusedSensitive(ctx context.Context) bool {
	var yes bool
	expr := `(` + sensitiveJS + `).call(document.activeElement)`
	if err := tab.eval(ctx, expr, &yes); err != nil {
		return false
	}
	return yes
}

// PageText returns the page's visible text, main content first.
func (tab *Tab) PageText(ctx context.Context) (string, error) {
	var s string
	err := tab.eval(ctx, `(() => { const m = document.querySelector('main, article, [role=main]'); return ((m ? m.innerText + '\n\n' : '') + (document.body ? document.body.innerText : '')).slice(0, 60000); })()`, &s)
	if err != nil {
		return "", err
	}
	if r := []rune(s); len(r) > maxReadChars {
		s = string(r[:maxReadChars]) + "\n[truncated at 50,000 characters]"
	}
	return s, nil
}

// SetValue sets a form control's value the way a user would, firing input and change.
func (tab *Tab) SetValue(ctx context.Context, id cdp.BackendNodeID, value any) error {
	const fn = `function(v){
  const el = this;
  if (el.tagName === 'SELECT') {
    const o = Array.from(el.options).find(o => o.value === String(v) || o.text.trim() === String(v));
    if (!o) throw new Error('no option ' + v);
    el.value = o.value;
  } else if (el.type === 'checkbox' || el.type === 'radio') {
    el.checked = Boolean(v);
  } else if ('value' in el) {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(el, String(v));
  } else throw new Error('element is not a form control');
  el.dispatchEvent(new Event('input', {bubbles: true}));
  el.dispatchEvent(new Event('change', {bubbles: true}));
  return true;
}`
	return tab.callOn(ctx, id, fn, nil, value)
}

// Focus focuses an element.
func (tab *Tab) Focus(ctx context.Context, id cdp.BackendNodeID) error {
	_, err := cdp.Call(ctx, tab.t, dom.Focus, dom.FocusParams{BackendNodeID: id})
	return err
}
