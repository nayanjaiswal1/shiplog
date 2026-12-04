// Package agent runs the live browser agent: Claude drives a headless Chrome
// through the browser toolset while a user watches, and the steps that worked
// are saved as a replayable UI + API test.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// blockedPrefixes are address ranges the browser may never reach unless the
// host is explicitly allowed: loopback, private, link-local, CGNAT (Tailscale),
// documentation, benchmarking, multicast and reserved space.
var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001:db8::/32",
		"fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// PublicIP reports whether ip is a routable public address.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var errBlocked = errors.New("blocked by shiplog egress policy: only public websites are allowed")

// Egress is a local HTTP proxy that every browser connection goes through. It
// checks the IP it actually connects to, so DNS rebinding cannot reach an
// internal address after a name check passed.
type Egress struct {
	allow map[string]bool // host or host:port, lower-case, reachable even if private
	deny  map[string]bool // hosts never reachable, e.g. shiplog itself
	ln    net.Listener
	srv   *http.Server
	tr    *http.Transport
}

// NewEgress starts the proxy on a random loopback port. allowHosts lists hosts
// ("localhost:3999", "staging.internal") that may resolve to private addresses;
// denyHosts are never reachable, even on a public IP (shiplog's own site).
func NewEgress(allowHosts, denyHosts []string) (*Egress, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egress listen: %w", err)
	}
	e := &Egress{allow: map[string]bool{}, deny: map[string]bool{}, ln: ln}
	for _, h := range allowHosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			e.allow[h] = true
		}
	}
	for _, h := range denyHosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			e.deny[h] = true
		}
	}
	e.tr = &http.Transport{
		DialContext: e.dial, ForceAttemptHTTP2: true, MaxIdleConns: 100,
		IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.Out.URL = r.In.URL; r.Out.Host = r.In.Host },
		Transport: e.tr,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			status := http.StatusBadGateway
			if errors.Is(err, errBlocked) {
				status = http.StatusForbidden
			}
			http.Error(w, err.Error(), status)
		},
	}
	e.srv = &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodConnect {
				e.connect(w, r)
				return
			}
			if !r.URL.IsAbs() {
				http.Error(w, "proxy only", http.StatusBadRequest)
				return
			}
			rp.ServeHTTP(w, r)
		}),
	}
	go func() {
		if err := e.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("agent: egress proxy", "error", err)
		}
	}()
	return e, nil
}

// Addr is the proxy's host:port for Chrome's --proxy-server.
func (e *Egress) Addr() string { return e.ln.Addr().String() }

// Close stops the proxy.
func (e *Egress) Close() error {
	e.tr.CloseIdleConnections()
	return e.srv.Close()
}

func splitHost(hostport string) (string, string) {
	hostport = strings.ToLower(strings.TrimSuffix(hostport, "."))
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return hostport, strings.TrimSuffix(strings.Trim(host, "[]"), ".")
}

// Allowed reports whether hostport is on the explicit allowlist.
func (e *Egress) Allowed(hostport string) bool {
	hp, host := splitHost(hostport)
	return !e.Denied(hostport) && (e.allow[hp] || e.allow[host])
}

// Denied reports whether hostport is on the denylist; the denylist wins over
// the allowlist.
func (e *Egress) Denied(hostport string) bool {
	hp, host := splitHost(hostport)
	return e.deny[hp] || e.deny[host]
}

func (e *Egress) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if e.Denied(addr) {
		return nil, errBlocked
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	if !e.Allowed(addr) {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !PublicIP(ap.Addr()) {
				return errBlocked
			}
			return nil
		}
	}
	c, err := d.DialContext(ctx, network, addr)
	if err != nil && strings.Contains(err.Error(), errBlocked.Error()) {
		return nil, errBlocked
	}
	return c, err
}

func (e *Egress) connect(w http.ResponseWriter, r *http.Request) {
	upstream, err := e.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errBlocked) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() {
		defer upstream.Close()
		defer client.Close()
		if n := buf.Reader.Buffered(); n > 0 {
			b, _ := buf.Reader.Peek(n)
			_, _ = upstream.Write(b)
		}
		go func() { _, _ = io.Copy(upstream, client); upstream.Close() }()
		_, _ = io.Copy(client, upstream)
	}()
}

// CheckURL validates a URL the agent was asked to open: http(s) only, and the
// host must be public or explicitly allowed. A scheme-less URL is https.
func (e *Egress) CheckURL(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("scheme %q is not allowed; use http or https", u.Scheme)
	}
	if u.User != nil {
		return "", errors.New("URLs with credentials are not allowed")
	}
	if e.Denied(u.Host) {
		return "", errBlocked
	}
	if e.Allowed(u.Host) {
		return u.String(), nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil || len(ips) == 0 {
		return "", fmt.Errorf("cannot resolve %s", u.Hostname())
	}
	for _, ip := range ips {
		if !PublicIP(ip) {
			return "", errBlocked
		}
	}
	return u.String(), nil
}
