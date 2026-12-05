package agent

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Viewport is the fixed page size. Screenshots are this size, so Claude's
// coordinates are page pixels with no scaling (under the 2576px image limit).
const (
	ViewportW = 1280
	ViewportH = 800
)

// Browser owns one Chrome process; every session gets its own browser context
// (separate cookies, storage and cache).
type Browser struct {
	allocCancel context.CancelFunc
	ctx         context.Context // the browser's root chromedp context
	cancel      context.CancelFunc
}

// NewBrowser starts headless Chrome with all traffic through the egress proxy.
// execPath may be empty to use the Chrome found on PATH.
func NewBrowser(execPath, proxyAddr string, noSandbox bool) (*Browser, error) {
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts,
		chromedp.ProxyServer("http://"+proxyAddr),
		// Chrome bypasses proxies for loopback unless told otherwise.
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("disable-quic", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-file-system", true),
		chromedp.Flag("disable-features", "Translate,MediaRouter,OptimizationHints"),
		chromedp.WindowSize(ViewportW, ViewportH),
	)
	if execPath != "" {
		opts = append(opts, chromedp.ExecPath(execPath))
	}
	if noSandbox {
		opts = append(opts, chromedp.NoSandbox)
	}
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(allocCtx)
	if err := chromedp.Do(ctx); err != nil {
		cancel()
		allocCancel()
		return nil, fmt.Errorf("start chrome: %w", err)
	}
	return &Browser{allocCancel: allocCancel, ctx: ctx, cancel: cancel}, nil
}

// Close stops Chrome.
func (b *Browser) Close() {
	b.cancel()
	b.allocCancel()
}

// Frame is one JPEG of the live view.
type Frame struct {
	JPEG string // base64
	W, H int64
}

// Tab is a session's page in its own browser context.
type Tab struct {
	ctx    context.Context
	cancel context.CancelFunc
	t      *chromedp.Target

	mu       sync.Mutex
	casting  bool
	onFrame  func(Frame)
	refs     *refTable
	netLog   []NetEntry
	openedTo string // URL of a popup the page tried to open, followed in-tab
}

// NetEntry is one fetch/XHR response the page received.
type NetEntry struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	Status int64  `json:"status"`
}

// NewTab opens a page in a fresh browser context.
func (b *Browser) NewTab() (*Tab, error) {
	ctx, cancel := chromedp.NewContext(b.ctx, chromedp.WithNewBrowserContext())
	t, err := chromedp.Run(ctx, func(_ context.Context, t *chromedp.Target) (*chromedp.Target, error) { return t, nil })
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open tab: %w", err)
	}
	tab := &Tab{ctx: ctx, cancel: cancel, t: t, refs: newRefTable()}
	if err := tab.setup(); err != nil {
		cancel()
		return nil, err
	}
	return tab, nil
}

func (tab *Tab) setup() error {
	ctx, t := tab.ctx, tab.t
	if _, err := cdp.Call(ctx, t, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
		Width: ViewportW, Height: ViewportH, DeviceScaleFactor: 1,
	}); err != nil {
		return fmt.Errorf("viewport: %w", err)
	}
	if _, err := cdp.Call(ctx, t, network.Enable, network.EnableParams{}); err != nil {
		return fmt.Errorf("network: %w", err)
	}
	if _, err := cdp.Call(ctx, t, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
		Behavior: browser.SetDownloadBehaviorBehaviorDeny,
	}); err != nil {
		slog.Debug("agent: deny downloads", "error", err)
	}
	go tab.watch()
	return nil
}

// watch handles page events for the tab's life: dismiss native dialogs (they
// would hang the page), follow popups in the same tab, log API responses and
// forward screencast frames.
func (tab *Tab) watch() {
	ctx, t := tab.ctx, tab.t
	go func() {
		for ev, err := range cdp.Events(ctx, t, page.JavascriptDialogOpening) {
			if err != nil {
				return
			}
			_ = ev
			_, _ = cdp.Call(ctx, t, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: false})
		}
	}()
	go func() {
		for ev, err := range cdp.Events(ctx, t, page.WindowOpen) {
			if err != nil {
				return
			}
			tab.mu.Lock()
			tab.openedTo = ev.URL
			tab.mu.Unlock()
		}
	}()
	go func() {
		for ev, err := range cdp.Events(ctx, t, target.TargetCreated) {
			if err != nil {
				return
			}
			// One tab per session: close popups; WindowOpen above recorded the URL.
			if ev.TargetInfo != nil && ev.TargetInfo.OpenerID == t.TargetID {
				_, _ = cdp.Call(ctx, t, target.CloseTarget, target.CloseTargetParams{TargetID: ev.TargetInfo.TargetID})
			}
		}
	}()
	methods := map[network.RequestID]string{}
	go func() {
		for ev, err := range cdp.Events(ctx, t, network.RequestWillBeSent) {
			if err != nil {
				return
			}
			if ev.Request == nil || (ev.Type != network.ResourceTypeXHR && ev.Type != network.ResourceTypeFetch) {
				continue
			}
			tab.mu.Lock()
			if len(methods) > 1000 {
				clear(methods)
			}
			methods[ev.RequestID] = ev.Request.Method
			tab.mu.Unlock()
		}
	}()
	go func() {
		for ev, err := range cdp.Events(ctx, t, network.ResponseReceived) {
			if err != nil {
				return
			}
			if ev.Response == nil || (ev.Type != network.ResourceTypeXHR && ev.Type != network.ResourceTypeFetch) {
				continue
			}
			tab.mu.Lock()
			m := methods[ev.RequestID]
			delete(methods, ev.RequestID)
			if m == "" {
				m = "GET"
			}
			tab.netLog = append(tab.netLog, NetEntry{Method: m, URL: ev.Response.URL, Status: ev.Response.Status})
			if len(tab.netLog) > 500 {
				tab.netLog = tab.netLog[len(tab.netLog)-500:]
			}
			tab.mu.Unlock()
		}
	}()
	for ev, err := range cdp.Events(ctx, t, page.ScreencastFrame) {
		if err != nil {
			return
		}
		_, _ = cdp.Call(ctx, t, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: ev.SessionID})
		tab.mu.Lock()
		fn := tab.onFrame
		tab.mu.Unlock()
		if fn != nil && ev.Metadata != nil {
			fn(Frame{JPEG: base64.StdEncoding.EncodeToString(ev.Data), W: int64(ev.Metadata.DeviceWidth), H: int64(ev.Metadata.DeviceHeight)})
		}
	}
}

// TakeNetLog returns and clears the API responses seen since the last call.
func (tab *Tab) TakeNetLog() []NetEntry {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	out := tab.netLog
	tab.netLog = nil
	return out
}

// takePopup returns a URL the page tried to open in a new window, once.
func (tab *Tab) takePopup() string {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	u := tab.openedTo
	tab.openedTo = ""
	return u
}

// Cast starts or stops the screencast. Frames are produced only while someone
// watches, so background runs cost no encoding.
func (tab *Tab) Cast(on bool, fn func(Frame)) error {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	tab.onFrame = fn
	if on == tab.casting {
		return nil
	}
	tab.casting = on
	if !on {
		_, err := cdp.Call(tab.ctx, tab.t, page.StopScreencast, cdp.Empty{})
		return err
	}
	q := int64(60)
	_, err := cdp.Call(tab.ctx, tab.t, page.StartScreencast, page.StartScreencastParams{
		Format: page.StartScreencastFormatJpeg, Quality: &q, MaxWidth: ViewportW, MaxHeight: ViewportH, EveryNthFrame: 1,
	})
	return err
}

// Refresh sends the page as it is now to the live view. Chrome's screencast
// can miss the last paint after a navigation, leaving the view one page behind.
func (tab *Tab) Refresh(ctx context.Context) {
	tab.mu.Lock()
	fn := tab.onFrame
	tab.mu.Unlock()
	if fn == nil {
		return
	}
	q := int64(60)
	res, err := cdp.Call(ctx, tab.t, page.CaptureScreenshot, page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatJpeg, Quality: &q})
	if err != nil {
		return
	}
	fn(Frame{JPEG: base64.StdEncoding.EncodeToString(res.Data), W: ViewportW, H: ViewportH})
}

// Close closes the tab and its browser context.
func (tab *Tab) Close() { tab.cancel() }

// Screenshot captures the viewport, or the clip region, as base64 PNG.
func (tab *Tab) Screenshot(ctx context.Context, clip *page.Viewport) (string, error) {
	p := page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatPng, Clip: clip}
	res, err := cdp.Call(ctx, tab.t, page.CaptureScreenshot, p)
	if err != nil {
		return "", fmt.Errorf("screenshot: %w", err)
	}
	return base64.StdEncoding.EncodeToString(res.Data), nil
}

// Navigate loads url and waits for the load event (bounded).
func (tab *Tab) Navigate(ctx context.Context, url string) error {
	loaded := make(chan struct{}, 1)
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	go func() {
		for _, err := range cdp.Events(lctx, tab.t, page.LoadEventFired) {
			if err == nil {
				loaded <- struct{}{}
			}
			return
		}
	}()
	res, err := cdp.Call(ctx, tab.t, page.Navigate, page.NavigateParams{URL: url})
	if err != nil {
		return fmt.Errorf("navigate: %w", err)
	}
	if res.ErrorText != "" {
		return fmt.Errorf("could not load %s: %s", url, res.ErrorText)
	}
	tab.refs.reset()
	select {
	case <-loaded:
	case <-lctx.Done():
	}
	return nil
}

// History moves back, forward or reloads.
func (tab *Tab) History(ctx context.Context, dir string) error {
	defer tab.refs.reset()
	if dir == "reload" {
		_, err := cdp.Call(ctx, tab.t, page.Reload, page.ReloadParams{})
		return err
	}
	h, err := cdp.Call(ctx, tab.t, page.GetNavigationHistory, cdp.Empty{})
	if err != nil {
		return err
	}
	i := h.CurrentIndex - 1
	if dir == "forward" {
		i = h.CurrentIndex + 1
	}
	if i < 0 || int(i) >= len(h.Entries) {
		return fmt.Errorf("no %s history", dir)
	}
	_, err = cdp.Call(ctx, tab.t, page.NavigateToHistoryEntry, page.NavigateToHistoryEntryParams{EntryID: h.Entries[i].ID})
	return err
}

// URL returns the current page URL and title.
func (tab *Tab) URL(ctx context.Context) (string, string) {
	h, err := cdp.Call(ctx, tab.t, page.GetNavigationHistory, cdp.Empty{})
	if err != nil || len(h.Entries) == 0 {
		return "", ""
	}
	e := h.Entries[h.CurrentIndex]
	return e.URL, e.Title
}

// Mouse sends one mouse event.
func (tab *Tab) Mouse(ctx context.Context, typ input.DispatchMouseEventType, x, y float64, btn input.MouseButton, clicks int64, mods int64) error {
	p := input.DispatchMouseEventParams{Type: typ, X: x, Y: y, Button: btn, ClickCount: clicks, Modifiers: mods}
	if typ == input.DispatchMouseEventTypeMouseMoved && btn == input.MouseButtonLeft {
		p.Buttons = 1
	}
	_, err := cdp.Call(ctx, tab.t, input.DispatchMouseEvent, p)
	return err
}

// Click presses and releases a button clicks times at x,y.
func (tab *Tab) Click(ctx context.Context, x, y float64, btn input.MouseButton, clicks int64, mods int64) error {
	if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMouseMoved, x, y, input.MouseButtonNone, 0, mods); err != nil {
		return err
	}
	for i := int64(1); i <= clicks; i++ {
		if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMousePressed, x, y, btn, i, mods); err != nil {
			return err
		}
		if err := tab.Mouse(ctx, input.DispatchMouseEventTypeMouseReleased, x, y, btn, i, mods); err != nil {
			return err
		}
	}
	return nil
}

// Wheel scrolls at x,y by dx,dy CSS pixels.
func (tab *Tab) Wheel(ctx context.Context, x, y, dx, dy float64) error {
	_, err := cdp.Call(ctx, tab.t, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type: input.DispatchMouseEventTypeMouseWheel, X: x, Y: y, DeltaX: dx, DeltaY: dy,
	})
	return err
}

// InsertText types literal text at the focus.
func (tab *Tab) InsertText(ctx context.Context, text string) error {
	_, err := cdp.Call(ctx, tab.t, input.InsertText, input.InsertTextParams{Text: text})
	return err
}
