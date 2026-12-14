package config

import "testing"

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
