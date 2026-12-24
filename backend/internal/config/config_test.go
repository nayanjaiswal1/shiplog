package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/kit/envconf"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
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
		// the local install's preview URL shape (RFC 6761 *.localhost)
		{"0.0.0.0:8080", "http://1-sl-x.preview.localhost:8080", true, "http://1-sl-x.preview.localhost:8080"},
		{"0.0.0.0:8080", "http://localhost.example.com", false, ""},
		{"0.0.0.0:8080", "http://x.nip.io", false, ""},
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

func TestTaskSettings(t *testing.T) {
	ok := plan.Instance{MemoryMiB: 4096, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}
	cases := []struct {
		name   string
		inst   plan.Instance
		queued int
		ok     bool
	}{
		{"defaults", ok, 20, true},
		{"default above ceiling", plan.Instance{MemoryMiB: 9000, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}, 20, false},
		{"tiny disk", plan.Instance{MemoryMiB: 4096, MaxMemoryMiB: 8192, DiskMiB: 100, MaxDiskMiB: 20480, IdleMinutes: 30}, 20, false},
		{"memory over the table's check", plan.Instance{MemoryMiB: 4096, MaxMemoryMiB: taskMemoryCeiling + 1, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}, 20, false},
		{"negative queue", ok, -1, false},
		{"idle too short", plan.Instance{MemoryMiB: 4096, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 4}, 20, false},
		{"idle too long", plan.Instance{MemoryMiB: 4096, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 1441}, 20, false},
	}
	for _, c := range cases {
		var r envconf.Reader
		cfg := Config{TaskInstance: c.inst, TaskMaxQueued: c.queued}
		cfg.validateTasks(&r)
		if err := r.Err(); (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestInstallAdmins(t *testing.T) {
	var r envconf.Reader
	got := installAdmins(&r, " 12, 345 ,,")
	if err := r.Err(); err != nil || !slices.Equal(got, []int64{12, 345}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if got := installAdmins(&r, ""); got == nil || len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	// Logins are refused: a login can be renamed and taken by someone else.
	for _, bad := range []string{"alice", "0", "-3", "1.5", "99999999999999999999"} {
		var r envconf.Reader
		installAdmins(&r, bad)
		if r.Err() == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPRCheckInterval(t *testing.T) {
	for v, want := range map[string]time.Duration{"1m": time.Minute, "0": 0, " 30s ": 30 * time.Second, "2h": 2 * time.Hour} {
		var r envconf.Reader
		if got := prCheckInterval(&r, v); got != want || r.Err() != nil {
			t.Errorf("%q: %v, %v", v, got, r.Err())
		}
	}
	for _, bad := range []string{"29s", "-1m", "soon", "0s1"} {
		var r envconf.Reader
		prCheckInterval(&r, bad)
		if r.Err() == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSetupToken(t *testing.T) {
	for k, v := range map[string]string{
		"SHIPLOG_DATABASE_URL": "postgres://x", "SHIPLOG_JWT_SECRET": "j", "SHIPLOG_COOKIE_SECRET": "c",
		"SHIPLOG_ENCRYPTION_KEY": "e", "SHIPLOG_ADDR": "127.0.0.1:8080", "SHIPLOG_DEV": "",
		"SHIPLOG_GITHUB_CLIENT_ID": "", "SHIPLOG_GITHUB_CLIENT_SECRET": "",
	} {
		t.Setenv(k, v)
	}
	for token, ok := range map[string]bool{
		"":                      false, // no GitHub, no dev login, no setup page
		strings.Repeat("t", 31): false,
		strings.Repeat("t", 32): true, // CLIENT_ID no longer required
	} {
		t.Setenv("SHIPLOG_SETUP_TOKEN", token)
		cfg, err := Load()
		if (err == nil) != ok {
			t.Errorf("token of %d: %v, want ok=%v", len(token), err, ok)
		} else if ok && cfg.SetupToken != token {
			t.Errorf("SetupToken %q", cfg.SetupToken)
		}
	}
}
