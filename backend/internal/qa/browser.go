package qa

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/chromedp/chromedp/remote"
)

// actionTimeout bounds one browser action; a page that never settles fails
// the step, not the whole test.
const actionTimeout = 30 * time.Second

// openBrowser connects to the shared headless Chrome (SHIPLOG_BROWSER_URL).
// Close the returned context to disconnect.
func openBrowser(ctx context.Context, addr string) (context.Context, context.CancelFunc, error) {
	alloc, cancelAlloc := remote.NewAllocator(ctx, addr)
	bctx, cancelBrowser := chromedp.NewContext(alloc)
	cancel := func() { cancelBrowser(); cancelAlloc() }
	if err := chromedp.Do(bctx); err != nil {
		cancel()
		return nil, nil, fmt.Errorf("qa: connect to browser: %w", err)
	}
	return bctx, cancel, nil
}

// Page is one tab in its own browser context: no cookies or storage shared
// with other tests.
type Page struct {
	ctx context.Context
}

func newPage(browser context.Context) (*Page, context.CancelFunc, error) {
	ctx, cancel := chromedp.NewContext(browser, chromedp.WithNewBrowserContext())
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1280, 800)); err != nil {
		cancel()
		return nil, nil, fmt.Errorf("qa: open tab: %w", err)
	}
	return &Page{ctx: ctx}, cancel, nil
}

func (p *Page) do(actions ...chromedp.Action[chromedp.Void]) error {
	ctx, cancel := context.WithTimeout(p.ctx, actionTimeout)
	defer cancel()
	return chromedp.Do(ctx, actions...)
}

func get[T any](p *Page, a chromedp.Action[T]) (T, error) {
	ctx, cancel := context.WithTimeout(p.ctx, actionTimeout)
	defer cancel()
	return chromedp.Run(ctx, a)
}

// Navigate opens an absolute http(s) URL.
func (p *Page) Navigate(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("use an absolute http(s) URL")
	}
	return p.do(chromedp.Navigate(u.String()))
}

// URL is the address of the current page.
func (p *Page) URL() (string, error) {
	return get(p, chromedp.Location())
}

func elementSelector(id int) chromedp.CSS {
	return chromedp.CSS(`[data-sl="` + strconv.Itoa(id) + `"]`)
}

// Click clicks element id from the last snapshot with a real mouse event,
// falling back to a DOM click when something covers it.
func (p *Page) Click(id int) error {
	sel := elementSelector(id)
	if err := p.exists(sel); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(p.ctx, 8*time.Second)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.ScrollIntoView(sel), chromedp.Click(sel, chromedp.NodeVisible)); err == nil {
		return nil
	}
	_, err := get(p, chromedp.Evaluate[any](`document.querySelector('`+string(sel)+`').click()`))
	return err
}

// Type replaces the value of element id with text, typed key by key so
// frameworks see real input events; submit presses Enter afterwards.
func (p *Page) Type(id int, text string, submit bool) error {
	sel := elementSelector(id)
	if err := p.exists(sel); err != nil {
		return err
	}
	actions := []chromedp.Action[chromedp.Void]{chromedp.ScrollIntoView(sel), chromedp.Clear(sel), chromedp.SendKeys(sel, text)}
	if submit {
		actions = append(actions, chromedp.SendKeys(sel, kb.Enter))
	}
	return p.do(actions...)
}

// Select picks the option of <select> element id whose value or label is value.
func (p *Page) Select(id int, value string) error {
	sel := elementSelector(id)
	if err := p.exists(sel); err != nil {
		return err
	}
	js := fmt.Sprintf(`(() => {
		const el = document.querySelector(%q), want = %q;
		if (!el || el.tagName !== 'SELECT') return false;
		const opt = [...el.options].find(o => o.value === want || o.text.trim() === want);
		if (!opt) return false;
		Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value').set.call(el, opt.value);
		el.dispatchEvent(new Event('input', {bubbles: true}));
		el.dispatchEvent(new Event('change', {bubbles: true}));
		return true;
	})()`, string(sel), value)
	ok, err := get(p, chromedp.Evaluate[bool](js))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("element %d is not a select with the option %q", id, value)
	}
	return nil
}

// Back goes one step back in history.
func (p *Page) Back() error { return p.do(chromedp.NavigateBack()) }

func (p *Page) exists(sel chromedp.CSS) error {
	n, err := get(p, chromedp.Evaluate[int](`document.querySelectorAll('`+string(sel)+`').length`))
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("no such element on the current page; read the latest snapshot for element numbers")
	}
	return nil
}

// snapshotJS numbers the visible interactive elements (data-sl) and returns
// them with the page's visible text. Element numbers change on every snapshot.
//
// ponytail: top document only; elements inside iframes and closed shadow roots
// are not listed. Walk frames via CDP when a tested site needs them.
const snapshotJS = `(() => {
	document.querySelectorAll('[data-sl]').forEach(e => e.removeAttribute('data-sl'));
	const sel = 'a[href],button,input,select,textarea,summary,[role=button],[role=link],[role=tab],[role=checkbox],[role=radio],[role=switch],[role=menuitem],[role=option],[role=combobox],[contenteditable=true]';
	const clean = s => (s || '').replace(/\s+/g, ' ').trim();
	const lines = [];
	let n = 0;
	for (const el of document.querySelectorAll(sel)) {
		if (n >= 300) { lines.push('(more elements not listed)'); break; }
		const r = el.getBoundingClientRect(), st = getComputedStyle(el);
		if (r.width === 0 || r.height === 0 || st.visibility === 'hidden' || el.type === 'hidden') continue;
		n++;
		el.setAttribute('data-sl', String(n));
		const tag = el.tagName.toLowerCase();
		const role = el.getAttribute('role') || (tag === 'a' ? 'link' : tag === 'input' ? 'input[' + (el.type || 'text') + ']' : tag);
		const name = clean(el.getAttribute('aria-label') || el.innerText || el.getAttribute('title') || el.getAttribute('alt')).slice(0, 80);
		let line = '[' + n + '] ' + role + (name ? ' "' + name + '"' : '');
		if (tag === 'input' || tag === 'textarea') {
			if (el.placeholder) line += ' placeholder="' + clean(el.placeholder).slice(0, 60) + '"';
			if (el.name) line += ' name="' + el.name + '"';
			if (el.type === 'checkbox' || el.type === 'radio') line += el.checked ? ' checked' : ' unchecked';
			else if (el.type === 'password') line += el.value ? ' (filled)' : ' (empty)';
			else if (el.value) line += ' value="' + clean(el.value).slice(0, 60) + '"';
		}
		if (tag === 'select') line += ' value="' + clean(el.value) + '" options=' + JSON.stringify([...el.options].slice(0, 15).map(o => clean(o.text)));
		if (tag === 'a') { const h = el.getAttribute('href'); if (h && !h.startsWith('javascript:')) line += ' href="' + h.slice(0, 100) + '"'; }
		if (el.disabled || el.getAttribute('aria-disabled') === 'true') line += ' (disabled)';
		const exp = el.getAttribute('aria-expanded'); if (exp) line += ' expanded=' + exp;
		lines.push(line);
	}
	const text = clean((document.body && document.body.innerText || '').replace(/\n+/g, ' | ')).slice(0, 6000);
	return 'URL: ' + location.href + '\nTitle: ' + document.title + '\n\nInteractive elements:\n' + (lines.join('\n') || '(none)') + '\n\nVisible text:\n' + (text || '(none)');
})()`

// Snapshot waits for the page to settle, then describes it for the agent.
func (p *Page) Snapshot() (string, error) {
	var err error
	// A click that navigates destroys the execution context mid-evaluate; retry once the new page is up.
	for attempt := 0; attempt < 4; attempt++ {
		if err = sleepCtx(p.ctx, 700*time.Millisecond); err != nil {
			return "", err
		}
		// A page that never reaches "complete" (long polling, streaming) is still described as it is.
		_, _ = get(p, chromedp.Poll[bool](`document.readyState === 'complete'`, chromedp.WithPollingTimeout(5*time.Second)))
		var out string
		if out, err = get(p, chromedp.Evaluate[string](snapshotJS)); err == nil {
			return out, nil
		}
	}
	return "", fmt.Errorf("qa: snapshot: %w", err)
}

// Screenshot returns a JPEG of the viewport.
func (p *Page) Screenshot() ([]byte, error) {
	quality := int64(70)
	r, err := get(p, func(ctx context.Context, t *chromedp.Target) (page.CaptureScreenshotResult, error) {
		return cdp.Call(ctx, t, page.CaptureScreenshot, page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatJpeg, Quality: &quality})
	})
	if err != nil {
		return nil, fmt.Errorf("qa: screenshot: %w", err)
	}
	return r.Data, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
