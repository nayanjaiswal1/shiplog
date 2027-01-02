package runnerapi

import (
	"strings"
	"unicode/utf8"
)

// Milestone 7: one-command install. Contract:
// openspec/changes/m7/contracts.md. Change it there first. The only addition
// is PollRequest.Checks; an older runner leaves it zero (every status ""),
// which the API shows as "not reported", so Major stays "1".

// Check statuses. "" is a runner older than milestone 7.
const (
	CheckPending = "pending" // not run yet (the runner just started)
	CheckOK      = "ok"
	CheckFailed  = "failed"
	CheckSkipped = "skipped" // nothing to check, e.g. no shared data servers configured
)

// MaxCheckDetail bounds CheckResult.Detail, in bytes.
const MaxCheckDetail = 500

// CheckResult is one first-run check as the runner last saw it.
type CheckResult struct {
	Status string `json:"status"`
	// Detail says why it failed or what was checked; plain text, no secret.
	Detail string `json:"detail"`
}

// Checks is what the runner knows about its own health that the API cannot
// see: the setup page's "network blocking works" and "data servers" rows
// (spec §6.1 step 4). Sent on every poll, stored in runners.checks.
type Checks struct {
	// Isolation is CheckIsolation: NetworkPolicy is enforced, so task pods
	// cannot reach private addresses. The runner takes no task until ok.
	Isolation CheckResult `json:"isolation"`
	// Data is the shared Postgres and MinIO check; skipped when the runner
	// has neither.
	Data CheckResult `json:"data"`
}

// ValidCheckResult reports whether r has a known status and a short,
// valid UTF-8 detail with no NUL (Postgres JSONB rejects \u0000).
func ValidCheckResult(r CheckResult) bool {
	switch r.Status {
	case "", CheckPending, CheckOK, CheckFailed, CheckSkipped:
	default:
		return false
	}
	return len(r.Detail) <= MaxCheckDetail && utf8.ValidString(r.Detail) && !strings.ContainsRune(r.Detail, 0)
}

// ValidChecks reports whether every result of c is valid; the API answers
// 400 otherwise.
func ValidChecks(c Checks) bool {
	return ValidCheckResult(c.Isolation) && ValidCheckResult(c.Data)
}
