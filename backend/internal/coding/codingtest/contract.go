// Package codingtest is the contract test every coding.Agent passes. A
// provider's test calls Run with the agent and a recording of its CLI's
// output for one turn that edits a file, runs a tool and finishes.
package codingtest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
)

// Recording is one turn of real CLI output, one JSON event per line.
type Recording struct {
	Output []byte
	// Session is the session id the recording reports.
	Session string
	// EditedPath is the file the recorded turn changed, relative to /code.
	EditedPath string
}

// Run checks a against the contract. newAgent builds the agent with its API
// base URL (a test server for Check).
func Run(t *testing.T, newAgent func(baseURL string) coding.Agent, rec Recording) {
	t.Helper()
	a := newAgent("")

	t.Run("upstream", func(t *testing.T) {
		u := a.Upstream()
		if !strings.HasPrefix(u.BaseURL, "https://") || u.KeyHeader == "" || len(u.Paths) == 0 || u.BaseURLEnv == "" || u.KeyEnv == "" {
			t.Fatalf("incomplete upstream: %+v", u)
		}
		if u.BaseURLPath != "" && (!strings.HasPrefix(u.BaseURLPath, "/") || strings.HasSuffix(u.BaseURLPath, "/")) {
			t.Fatalf("BaseURLPath must start and not end with /: %q", u.BaseURLPath)
		}
		for _, p := range u.Paths {
			if !strings.HasPrefix(p, u.BaseURLPath+"/") {
				t.Fatalf("path %q is not under BaseURLPath %q", p, u.BaseURLPath)
			}
		}
	})

	t.Run("command", func(t *testing.T) {
		e, err := a.Command(coding.Turn{Prompt: "fix the bug", Session: rec.Session, Model: "m-1", Note: "note"})
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Args) == 0 || e.Stdin != "fix the bug" {
			t.Fatalf("prompt must go in on stdin: %+v", e)
		}
		if !slices.Contains(e.Args, rec.Session) {
			t.Fatalf("session not continued: %v", e.Args)
		}
		for _, arg := range e.Args {
			if strings.Contains(arg, "fix the bug") {
				t.Fatalf("prompt in argv: %v", e.Args)
			}
		}
		for k := range e.Env {
			if k == a.Upstream().KeyEnv {
				t.Fatalf("Command must not set the key env %s", k)
			}
		}
		for _, bad := range []coding.Turn{{}, {Prompt: "x", Session: "a b"}, {Prompt: "x", Model: "a;b"}, {Prompt: strings.Repeat("x", coding.MaxPrompt+1)}} {
			if _, err := a.Command(bad); err == nil {
				t.Fatalf("Command accepted %+v", bad)
			}
		}
	})

	t.Run("parse", func(t *testing.T) {
		var all []coding.Event
		sc := bufio.NewScanner(bytes.NewReader(rec.Output))
		sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
		for sc.Scan() {
			all = append(all, a.Parse(sc.Bytes())...)
		}
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
		kinds := map[string]int{}
		for _, e := range all {
			kinds[e.Kind]++
			if !slices.Contains(coding.Kinds, e.Kind) {
				t.Fatalf("unknown kind %q", e.Kind)
			}
			if len(e.Text) > coding.MaxField || len(e.Output) > coding.MaxField || len(e.Input) > coding.MaxField {
				t.Fatalf("event not clipped: %s", e.Kind)
			}
		}
		for _, k := range []string{coding.KindStarted, coding.KindMessage, coding.KindToolStarted, coding.KindToolFinished, coding.KindFileChanged, coding.KindTurnFinished} {
			if kinds[k] == 0 {
				t.Errorf("recording gave no %s event (got %v)", k, kinds)
			}
		}
		if all[0].Kind != coding.KindStarted || all[0].Session != rec.Session {
			t.Errorf("first event must be started with session %q, got %+v", rec.Session, all[0])
		}
		last := all[len(all)-1]
		// A CLI that names the session only at the start leaves it out here;
		// the runner keeps the started event's.
		if last.Kind != coding.KindTurnFinished || (last.Session != "" && last.Session != rec.Session) || last.Usage == nil {
			t.Errorf("last event must be turn_finished with usage (and the session, if any), got %+v", last)
		}
		if !slices.ContainsFunc(all, func(e coding.Event) bool { return e.Kind == coding.KindFileChanged && e.Path == rec.EditedPath }) {
			t.Errorf("no file_changed for %s", rec.EditedPath)
		}
		for _, junk := range [][]byte{[]byte("not json"), []byte(`{"type":"something_new"}`), []byte(strings.Repeat("x", 100<<10))} {
			got := a.Parse(junk)
			// Whole: the runner redacts secrets before it cuts.
			if len(got) != 1 || got[0].Kind != coding.KindRaw || got[0].Text != string(junk) {
				t.Errorf("unknown line must be one whole raw event, got %d events", len(got))
			}
		}
	})

	t.Run("check", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			up := a.Upstream()
			v, ok := strings.CutPrefix(r.Header.Get(up.KeyHeader), up.KeyPrefix)
			if !ok {
				v = ""
			}
			switch v {
			case "good":
				_, _ = w.Write([]byte(`{"data":[]}`))
			case "bad":
				w.WriteHeader(http.StatusUnauthorized)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
		defer srv.Close()
		b := newAgent(srv.URL)
		ctx := context.Background()
		if err := b.Check(ctx, "good"); err != nil {
			t.Fatalf("good key: %v", err)
		}
		if err := b.Check(ctx, "bad"); !errors.Is(err, coding.ErrKeyRefused) {
			t.Fatalf("bad key: %v", err)
		}
		if err := b.Check(ctx, "boom"); err == nil || errors.Is(err, coding.ErrKeyRefused) {
			t.Fatalf("server error must not read as refused: %v", err)
		}
	})
}
