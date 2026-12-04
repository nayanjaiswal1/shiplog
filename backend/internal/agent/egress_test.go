package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestPublicIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.20.0.1": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.100.1.1": false, "0.0.0.0": false, "::1": false,
		"fd00::1": false, "fe80::1": false, "::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false,
		"64:ff9b::a00:1": false, "224.0.0.1": false,
	} {
		if got := PublicIP(netip.MustParseAddr(ip)); got != want {
			t.Errorf("PublicIP(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	e, err := NewEgress([]string{"127.0.0.1:3999"}, []string{"shiplog.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	for _, raw := range []string{
		"file:///etc/passwd", "javascript:alert(1)", "chrome://settings", "data:text/html,hi", "view-source:http://example.com",
		"http://user:pw@example.com/", "http://127.0.0.1:8080/", "http://localhost:8080/", "http://169.254.169.254/latest",
		"http://[::1]/", "http://10.0.0.1/", "http://0x7f000001/", "http://2130706433/", "http://127.1/",
		"https://shiplog.example.com/api/me", "https://SHIPLOG.example.com./", "http://127.0.0.1:4000/",
	} {
		if u, err := e.CheckURL(ctx, raw); err == nil {
			t.Errorf("CheckURL(%q) = %q, want blocked", raw, u)
		}
	}
	if u, err := e.CheckURL(ctx, "http://127.0.0.1:3999/"); err != nil || u != "http://127.0.0.1:3999/" {
		t.Errorf("allowlisted host: %q %v", u, err)
	}
}

// The proxy itself enforces the policy on the address it dials, so a page
// cannot reach internal hosts with fetch, redirects or DNS rebinding.
func TestProxyBlocksPrivateDial(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("secret")) }))
	defer internal.Close()
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer allowed.Close()

	e, err := NewEgress([]string{strings.TrimPrefix(allowed.URL, "http://")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	proxy, _ := url.Parse("http://" + e.Addr())
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}

	res, err := c.Get(internal.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("internal host via proxy: status %d, want 403", res.StatusCode)
	}
	res, err = c.Get(allowed.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("allowlisted host via proxy: status %d, want 200", res.StatusCode)
	}

	// CONNECT (https tunnels) to an internal host is refused too.
	req, _ := http.NewRequest(http.MethodConnect, "http://"+e.Addr(), nil)
	req.Host = strings.TrimPrefix(internal.URL, "http://")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("CONNECT to internal host: status %d, want 403", res.StatusCode)
	}
}

func TestPlaywrightEscapes(t *testing.T) {
	s := Spec{Name: "it's `x`", Steps: []Step{
		{Action: "navigate", URL: "https://example.com/?q='); process.exit(1); ('"},
		{Action: "click", Role: "link", Name: "a'b\nc"},
		{Action: "type", Text: `back\slash`},
		{Action: "expect_url", Text: "/product/2?x=1"},
		{Action: "expect_api", Method: "GET", Path: "/api/search", Status: 200},
	}}
	out := s.Playwright()
	for _, want := range []string{
		`page.goto("https://example.com/?q='); process.exit(1); ('")`,
		`getByRole("link", { name: "a'b\nc" })`,
		`keyboard.type("back\\slash")`,
		`new RegExp("/product/2\\?x=1")`,
		`apiStatus("GET", "/api/search")).toBe(200)`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if err := (Spec{Name: "x", Steps: []Step{{Action: "eval"}}}).Validate(); err == nil {
		t.Error("Validate accepted an unknown action")
	}
}
