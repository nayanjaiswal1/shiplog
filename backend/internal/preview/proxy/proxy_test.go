package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const label = "1-web-abcdefghij"

var key = []byte("0123456789abcdef0123456789abcdef")

// setup returns a proxy server for label and the upstream's last request.
func setup(t *testing.T, upstream http.Handler) (*httptest.Server, *Table) {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	tbl := NewTable()
	tbl.Put(label, Route{Address: strings.TrimPrefix(up.URL, "http://"), Key: key})
	px := httptest.NewServer(New(tbl, true))
	t.Cleanup(px.Close)
	return px, tbl
}

func get(t *testing.T, px *httptest.Server, host, path, cookie string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, px.URL+path, nil)
	req.Host = host
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func goodCookie() string {
	return runnerapi.CookieName + "=" + runnerapi.NewCookie(key, label, time.Now())
}

const host = label + ".preview.example.com"

func TestUnknownHost404(t *testing.T) {
	px, _ := setup(t, http.NotFoundHandler())
	if res := get(t, px, "nope.preview.example.com", "/", goodCookie()); res.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestNoCookie403(t *testing.T) {
	reached := false
	px, _ := setup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	res := get(t, px, host, "/", "")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "Open the preview again") || reached {
		t.Fatalf("status %d reached %v body %s", res.StatusCode, reached, b)
	}
}

func TestTicket(t *testing.T) {
	px, _ := setup(t, http.NotFoundHandler())
	tk := runnerapi.NewTicket(key, label, time.Now())
	res := get(t, px, host, runnerapi.TicketPath+"?t="+url.QueryEscape(tk), "")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
		t.Fatalf("status %d location %q", res.StatusCode, res.Header.Get("Location"))
	}
	cs := res.Cookies()
	if len(cs) != 1 {
		t.Fatalf("cookies %v", cs)
	}
	c := cs[0]
	if c.Name != runnerapi.CookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode ||
		c.Path != "/" || c.Domain != "" || c.MaxAge != int(runnerapi.CookieTTL/time.Second) {
		t.Fatalf("cookie %+v", c)
	}
	if runnerapi.CheckCookie(key, label, c.Value, time.Now()) != nil {
		t.Fatal("cookie does not verify")
	}

	expired := runnerapi.NewTicket(key, label, time.Now().Add(-2*runnerapi.TicketTTL))
	if res := get(t, px, host, runnerapi.TicketPath+"?t="+url.QueryEscape(expired), ""); res.StatusCode != http.StatusForbidden || len(res.Cookies()) != 0 {
		t.Fatalf("expired ticket: status %d", res.StatusCode)
	}
	// A cookie is not a ticket.
	ck := runnerapi.NewCookie(key, label, time.Now())
	if res := get(t, px, host, runnerapi.TicketPath+"?t="+url.QueryEscape(ck), ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie as ticket: status %d", res.StatusCode)
	}
}

func TestCookieForAnotherHostRefused(t *testing.T) {
	reached := false
	px, tbl := setup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	other := []byte("ffffffffffffffffffffffffffffffff")
	tbl.Put("2-web-zzzzzzzzzz", Route{Address: "127.0.0.1:1", Key: other})
	for name, c := range map[string]string{
		"other key and host":   runnerapi.NewCookie(other, "2-web-zzzzzzzzzz", time.Now()),
		"same key, other host": runnerapi.NewCookie(key, "2-web-zzzzzzzzzz", time.Now()),
		"expired":              runnerapi.NewCookie(key, label, time.Now().Add(-runnerapi.CookieTTL-time.Minute)),
	} {
		if res := get(t, px, host, "/", runnerapi.CookieName+"="+c); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d", name, res.StatusCode)
		}
	}
	if reached {
		t.Fatal("upstream reached")
	}
}

func TestForwarding(t *testing.T) {
	var got *http.Request
	px, _ := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		h := w.Header()
		h.Add("Set-Cookie", "a=1; Path=/")
		h.Add("Set-Cookie", "wide=1; Domain=preview.example.com")
		h.Add("Set-Cookie", "wider=1; Domain=.example.com")
		h.Add("Set-Cookie", "own=1; Domain="+host)
		h.Add("Set-Cookie", runnerapi.CookieName+"=x")
		w.WriteHeader(http.StatusTeapot)
	}))
	res := get(t, px, host+":443", "/x?y=1", "theirs=1; "+goodCookie()+"; other=2")
	if res.StatusCode != http.StatusTeapot {
		t.Fatalf("status %d", res.StatusCode)
	}
	if c := got.Header.Get("Cookie"); c != "theirs=1; other=2" {
		t.Fatalf("upstream cookie %q", c)
	}
	if got.URL.RequestURI() != "/x?y=1" || got.Header.Get("X-Forwarded-Proto") != "https" || got.Header.Get("X-Forwarded-Host") != host+":443" {
		t.Fatalf("upstream request %s %v", got.URL, got.Header)
	}
	sc := res.Header.Values("Set-Cookie")
	if len(sc) != 2 || sc[0] != "a=1; Path=/" || sc[1] != "own=1; Domain="+host {
		t.Fatalf("set-cookie %q", sc)
	}
}

func TestWebSocketPasses(t *testing.T) {
	px, _ := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Cookie") != "" {
			http.Error(w, "bad upgrade", http.StatusBadRequest)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		rw.Flush()
		line, _ := rw.ReadString('\n')
		fmt.Fprint(rw, "echo "+line)
		rw.Flush()
	}))
	conn, err := net.Dial("tcp", strings.TrimPrefix(px.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nCookie: %s\r\n\r\n", host, goodCookie())
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", res.StatusCode)
	}
	fmt.Fprint(conn, "hello\n")
	line, err := br.ReadString('\n')
	if err != nil || line != "echo hello\n" {
		t.Fatalf("got %q, %v", line, err)
	}
}
