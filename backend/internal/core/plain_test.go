package core

import "testing"

func TestPlainSummary(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"none":             {"## What changed\n- code", ""},
		"last section":     {"Intro\n\n## In plain words\n\nTests can be assigned.\n\nWhy: it failed.\n", "Tests can be assigned.\n\nWhy: it failed."},
		"stops at heading": {"## In plain English\r\nWhat:\r\n- a\r\n### Detail\r\n- b\r\n## Checks\r\n- c", "What:\n- a\n### Detail\n- b"},
		"stops at rule":    {"# In plain words\nOne.\n\n---\n_Generated_", "One."},
		"empty section":    {"## In plain words\n\n## Next\ntext", ""},
	} {
		if got := PlainSummary(tc.body); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}
