package coding

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCut(t *testing.T) {
	if got := Cut("short", 10); got != "short" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", 100) // 2 bytes each
	got := Cut(long, 51)
	if len(got) > 51 || !utf8.ValidString(got) || !strings.HasSuffix(got, cutMark) {
		t.Fatalf("got %q (%d bytes)", got, len(got))
	}
	if got := Cut("a\xffb", 10); !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 kept: %q", got)
	}
}
