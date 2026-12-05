package config

import (
	"testing"

	"github.com/nayanjaiswal1/kit/envconf"
)

func TestDevLoginOnlyOnLoopbackWithoutOAuth(t *testing.T) {
	cases := []struct {
		addr     string
		dev      bool
		clientID string
		want     bool
	}{
		{"127.0.0.1:8080", true, "", true},
		{"localhost:8080", true, "", true},
		{"[::1]:8080", true, "", true},
		{"0.0.0.0:8080", true, "", false},
		{":8080", true, "", false},
		{"10.0.0.5:8080", true, "", false},
		{"127.0.0.1:8080", false, "", false},
		{"127.0.0.1:8080", true, "id", false},
	}
	for _, c := range cases {
		cfg := Config{Addr: c.addr, Dev: c.dev, GitHubClientID: c.clientID}
		if got := cfg.DevLoginEnabled(); got != c.want {
			t.Errorf("%+v: got %v want %v", c, got, c.want)
		}
	}
}

func TestPublicURLHostedNeedsHTTPS(t *testing.T) {
	cases := []struct {
		addr, url string
		ok        bool
		want      string // PublicURL after validation, when ok
	}{
		{"127.0.0.1:8080", "", true, "http://localhost:3000"},
		{"0.0.0.0:8080", "", false, ""},
		{"0.0.0.0:8080", "https://shiplog.example.com", true, "https://shiplog.example.com"},
		{"0.0.0.0:8080", "http://shiplog.example.com", false, ""},
		{"127.0.0.1:8080", "http://192.168.1.5:3000", false, ""},
		{"127.0.0.1:8080", "http://127.0.0.1:3000", true, "http://127.0.0.1:3000"},
		{"0.0.0.0:8080", "http://localhost:3000", true, "http://localhost:3000"},
		{"0.0.0.0:8080", "https://shiplog.example.com/app", false, ""},
		{"0.0.0.0:8080", "shiplog.example.com", false, ""},
	}
	for _, c := range cases {
		var r envconf.Reader
		cfg := Config{Addr: c.addr, PublicURL: c.url}
		cfg.validatePublicURL(&r)
		if err := r.Err(); (err == nil) != c.ok {
			t.Errorf("%s %q: err %v, want ok=%v", c.addr, c.url, err, c.ok)
		} else if c.ok && cfg.PublicURL != c.want {
			t.Errorf("%s %q: PublicURL %q, want %q", c.addr, c.url, cfg.PublicURL, c.want)
		}
	}
}
