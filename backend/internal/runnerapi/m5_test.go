package runnerapi

import (
	"strings"
	"testing"
)

func TestValidBranch(t *testing.T) {
	for b, want := range map[string]bool{
		"task/12-fix-login": true, "feature.x": true, "a": true,
		"": false, "-x": false, "a..b": false, "a//b": false, "a/": false, "a.": false, "a/.b": false,
		"x.lock": false, "a/b.lock/c": false, "a b": false, "a@{1}": false, "a~1": false, "/a": false,
		strings.Repeat("a", MaxBranch+1): false,
	} {
		if ValidBranch(b) != want {
			t.Errorf("ValidBranch(%q) = %v", b, !want)
		}
	}
}

func TestValidReports(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, c := range map[string]struct {
		r    PushReport
		want bool
	}{
		"running":         {PushReport{Status: PushRunning}, true},
		"done":            {PushReport{Status: PushDone, Head: sha, WorkHead: sha}, true},
		"done no head":    {PushReport{Status: PushDone, WorkHead: sha}, false},
		"failed":          {PushReport{Status: PushFailed, Reason: PushRejected, Detail: "moved"}, true},
		"failed noreason": {PushReport{Status: PushFailed}, false},
		"failed pr":       {PushReport{Status: PushFailed, Reason: "pr"}, false},
		"queued":          {PushReport{Status: PushQueued}, false},
	} {
		if ValidPushReport(c.r) != c.want {
			t.Errorf("%s: got %v", name, !c.want)
		}
	}
	ok := WorkReport{Head: sha, Changes: []FileChange{{Path: "a", Added: 1}, {Path: "b", Binary: true}}}
	if !ValidWorkReport(ok) {
		t.Error("valid work report refused")
	}
	for name, r := range map[string]WorkReport{
		"nil changes": {Head: sha},
		"unsorted":    {Head: sha, Changes: []FileChange{{Path: "b"}, {Path: "a"}}},
		"absolute":    {Head: sha, Changes: []FileChange{{Path: "/a"}}},
		"binary":      {Head: sha, Changes: []FileChange{{Path: "a", Binary: true, Added: 1}}},
		"head":        {Head: "x", Changes: []FileChange{}},
	} {
		if ValidWorkReport(r) {
			t.Errorf("%s accepted", name)
		}
	}
}
