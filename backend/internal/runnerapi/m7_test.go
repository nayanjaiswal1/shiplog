package runnerapi

import (
	"strings"
	"testing"
)

func TestValidChecks(t *testing.T) {
	ok := CheckResult{Status: CheckOK, Detail: "NetworkPolicy enforced"}
	for name, c := range map[string]struct {
		c    Checks
		want bool
	}{
		"zero (older runner)": {Checks{}, true},
		"ok and skipped":      {Checks{Isolation: ok, Data: CheckResult{Status: CheckSkipped}}, true},
		"unknown status":      {Checks{Isolation: CheckResult{Status: "great"}}, false},
		"long detail":         {Checks{Data: CheckResult{Status: CheckFailed, Detail: strings.Repeat("x", MaxCheckDetail+1)}}, false},
		"NUL in detail":       {Checks{Isolation: CheckResult{Status: CheckFailed, Detail: "x\x00y"}}, false},
		"bad utf8":            {Checks{Data: CheckResult{Status: CheckFailed, Detail: "\xff"}}, false},
	} {
		if got := ValidChecks(c.c); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}
