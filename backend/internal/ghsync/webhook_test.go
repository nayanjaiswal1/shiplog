package ghsync

import (
	"slices"
	"testing"
)

func TestRoute(t *testing.T) {
	cases := []struct {
		name, action string
		merged       bool
		ref, refType string
		want         []Resource
	}{
		{"pull_request", "closed", true, "", "", []Resource{Pulls}},
		{"pull_request", "labeled", true, "", "", []Resource{Pulls}},
		{"pull_request", "closed", false, "", "", nil}, // closed without merging
		{"pull_request", "opened", false, "", "", nil},
		{"push", "", false, "refs/tags/v1.2.0", "", []Resource{Tags}},
		{"push", "", false, "refs/heads/main", "", nil},
		{"create", "", false, "v1.2.0", "tag", []Resource{Tags}},
		{"delete", "", false, "feature-x", "branch", nil},
		{"release", "published", false, "", "", []Resource{Tags}},
		{"issues", "closed", false, "", "", []Resource{Issues}},
		{"workflow_run", "completed", false, "", "", []Resource{Runs}},
		{"workflow_run", "requested", false, "", "", nil},
		{"check_suite", "completed", false, "", "", []Resource{Runs}},
		{"check_run", "completed", false, "", "", nil},
		{"star", "created", false, "", "", nil},
	}
	for _, c := range cases {
		if got := route(c.name, c.action, c.merged, c.ref, c.refType); !slices.Equal(got, c.want) {
			t.Errorf("route(%s %s merged=%v %s %s) = %v, want %v", c.name, c.action, c.merged, c.ref, c.refType, got, c.want)
		}
	}
}
