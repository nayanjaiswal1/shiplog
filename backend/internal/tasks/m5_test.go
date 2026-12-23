package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider/gitprovidertest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	headA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	headC = "cccccccccccccccccccccccccccccccccccccccc"
	headD = "dddddddddddddddddddddddddddddddddddddddd"
)

// withGit gives the team workspace (installation 9) a fake git host.
func (e *env) withGit(t *testing.T) *gitprovidertest.Fake {
	t.Helper()
	fake := gitprovidertest.NewFake("acme/app")
	e.s.opts.Git = func(_ context.Context, workspaceID string) (gitprovider.Provider, error) {
		if workspaceID != e.team {
			return nil, gitprovider.ErrNoApp
		}
		return fake, nil
	}
	e.s.opts.PublicURL = "https://shiplog.example.com"
	dbtest.Exec(t, e.pool, `UPDATE workspaces SET github_installation_id = 9 WHERE id = $1`, e.team)
	return fake
}

// runJobs runs the queued milestone 5 jobs until none is left; it returns
// how many ran.
func (e *env) runJobs(t *testing.T) int {
	t.Helper()
	handlers := map[string]jobs.Handler{jobPRComment: e.s.commentJob, ghsync.KindPRPreview: e.s.prPreviewJob}
	ran := 0
	for range 100 {
		var j jobs.Job
		err := e.pool.QueryRow(e.ctx,
			`DELETE FROM jobs WHERE id = (SELECT id FROM jobs WHERE kind = ANY($1) ORDER BY id LIMIT 1) RETURNING id, kind, key, payload`,
			[]string{jobPRComment, ghsync.KindPRPreview}).Scan(&j.ID, &j.Kind, &j.Key, &j.Payload)
		if errors.Is(err, pgx.ErrNoRows) {
			return ran
		}
		if err != nil {
			t.Fatal(err)
		}
		j.Attempt, j.MaxAttempts = 1, 5
		if err := handlers[j.Kind](e.ctx, j); err != nil {
			t.Fatalf("job %s %s: %v", j.Kind, j.Key, err)
		}
		ran++
	}
	t.Fatal("jobs keep coming")
	return ran
}

func (e *env) queuedJobs(t *testing.T, kind string) []string {
	t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT key FROM jobs WHERE kind = $1 ORDER BY key`, kind)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func httpCode(err error) (int, string) {
	w := httptest.NewRecorder()
	writeErr(w, err)
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body.Code
}

// agentTask makes a task with an agent, claimed by runner a, whose first
// message is done with the reply "Fixed the bug.".
func (e *env) agentTask(t *testing.T, a caller) string {
	t.Helper()
	e.key(t, e.owner, e.alice, "team", true, nil)
	id := e.createWithPrompt(t, e.owner, e.alice, "Fix the login bug", "")
	msg := e.poll(t, a, 1).Tasks[0].Agent.Messages[0].ID
	reply := runnerapi.AgentEvent{Index: 0, At: time.Now(), Event: coding.Event{Kind: coding.KindMessage, Text: "Fixed the bug."}}
	for _, rep := range []runnerapi.MessageReport{{Status: "running", Events: []runnerapi.AgentEvent{reply}}, {Status: "done"}} {
		if err := e.s.ReportMessage(e.ctx, a, id, msg, rep); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func work(head string, paths ...string) runnerapi.WorkReport {
	rep := runnerapi.WorkReport{Head: head, Changes: []runnerapi.FileChange{}}
	for _, p := range paths {
		rep.Changes = append(rep.Changes, runnerapi.FileChange{Path: p, Added: 3, Removed: 1})
	}
	return rep
}

func TestPushAndPullRequest(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	id := e.agentTask(t, a)

	// The draft: default branch, the task's ref, the agent's reply and a link back.
	dr, err := e.s.Draft(e.ctx, e.owner, e.alice, id)
	if err != nil || dr.Branch != "task/1-main" || dr.Base != "main" ||
		dr.Body != "Fixed the bug.\n\n---\nshiplog task #1: https://shiplog.example.com/tasks/"+id {
		t.Fatalf("draft %+v %v", dr, err)
	}
	pr := PushInput{OpenPR: true, Title: "Fix login", Body: "body"}
	if _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr); !errors.Is(err, errNothingToPush) {
		t.Fatalf("push before work: %v", err)
	}

	// Work reports: the task's runner only, validated, bounded.
	if err := e.s.ReportWork(e.ctx, b, id, work(headA, "a.go")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's work: %v", err)
	}
	var bad errBadReport
	if err := e.s.ReportWork(e.ctx, a, id, work(headA, "b.go", "a.go")); !errors.As(err, &bad) {
		t.Fatalf("unsorted work: %v", err)
	}
	big := work(headA)
	for i := range runnerapi.MaxChanges {
		big.Changes = append(big.Changes, runnerapi.FileChange{Path: strings.Repeat("d/", 200) + string(rune('a'+i/26/26%26)) +
			string(rune('a'+i/26%26)) + string(rune('a'+i%26))})
	}
	if err := e.s.ReportWork(e.ctx, a, id, big); err != nil {
		t.Fatal(err)
	}
	if c, err := e.s.Changes(e.ctx, e.owner, e.alice, id); err != nil || !c.Truncated || len(c.Changes) == 0 || len(c.Changes) >= runnerapi.MaxChanges {
		t.Fatalf("bounded changes: %d %v %v", len(c.Changes), c.Truncated, err)
	}
	if err := e.s.ReportWork(e.ctx, a, id, work(headA, "a.go", "b.go")); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); !d.Unpushed || !d.CanPush || d.Push != nil || d.PullRequest != nil {
		t.Fatalf("before push %+v", d)
	}
	if code, c := httpCode(e.s.Delete(e.ctx, e.owner, e.alice, id, false)); code != http.StatusConflict || c != "unpushed" {
		t.Fatalf("delete unpushed: %d %s", code, c)
	}

	// Push and PR request: queued once, seen by the runner on poll.
	if _, err := e.s.RequestPush(e.ctx, e.member, e.bob, id, pr); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
		t.Fatalf("member's push: %v", err)
	}
	if _, err := e.s.RequestPush(e.ctx, e.otherOwner(), e.carol, id, pr); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace's push: %v", err)
	}
	if _, err := e.s.Draft(e.ctx, e.otherOwner(), e.carol, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace's draft: %v", err)
	}
	if _, err := e.s.Changes(e.ctx, e.otherOwner(), e.carol, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace's changes: %v", err)
	}
	// Never the PR's base branch, also not spelled as a ref (422).
	for _, base := range []string{"main", "refs/heads/main"} {
		onBase := pr
		onBase.Branch = base
		_, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, onBase)
		if code, _ := httpCode(err); code != http.StatusUnprocessableEntity || fieldOf(err) != "branch" {
			t.Fatalf("push to base %q: %d %v", base, code, err)
		}
	}
	p, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr)
	if err != nil || p.Status != "queued" || p.Branch != "task/1-main" || !p.OpenPR {
		t.Fatalf("push %+v %v", p, err)
	}
	if code, c := httpCode(func() error { _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr); return err }()); code != http.StatusConflict || c != "push_active" {
		t.Fatalf("second push: %d %s", code, c)
	}
	task := e.poll(t, a, 1).Tasks[0]
	if task.Push == nil || task.Push.ID != p.ID || task.Push.Branch != p.Branch || task.Push.Status != "queued" || !task.Push.NewBranch || task.Fork {
		t.Fatalf("poll push %+v", task.Push)
	}

	// The token: the task's runner, a running push only.
	var conflict errConflict
	if _, err := e.s.PushToken(e.ctx, a, id, p.ID); !errors.As(err, &conflict) {
		t.Fatalf("token of a queued push: %v", err)
	}
	if err := e.s.ReportPush(e.ctx, a, id, p.ID, runnerapi.PushReport{Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.PushToken(e.ctx, b, id, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's token: %v", err)
	}
	if err := e.s.ReportPush(e.ctx, b, id, p.ID, runnerapi.PushReport{Status: "running"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's report: %v", err)
	}
	if tok, err := e.s.PushToken(e.ctx, a, id, p.ID); err != nil || tok.Token == "" || tok.Remote == "" || len(fake.Tokens()) != 1 {
		t.Fatalf("token %+v %v", tok, err)
	}
	if err := e.s.ReportPush(e.ctx, a, id, p.ID, runnerapi.PushReport{Status: "failed", Reason: "pr"}); !errors.As(err, &bad) {
		t.Fatalf("reason pr from a runner: %v", err)
	}

	// Done: the PR opens once and the comment is written once, then edited.
	done := runnerapi.PushReport{Status: "done", Head: headB, WorkHead: headA}
	for range 2 {
		if err := e.s.ReportPush(e.ctx, a, id, p.ID, done); err != nil {
			t.Fatal(err)
		}
	}
	d := e.detail(t, id)
	if d.PullRequest == nil || d.PullRequest.Number != 1 || d.PullRequest.State != "open" || d.Push == nil || d.Push.Status != "done" ||
		d.Push.HeadSHA != headB || d.Unpushed {
		t.Fatalf("after push %+v %+v", d.PullRequest, d.Push)
	}
	if e.runJobs(t) != 1 {
		t.Fatal("no comment job")
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "ready"}); err != nil {
		t.Fatal(err)
	}
	e.runJobs(t)
	cs := fake.Comments("acme/app", 1)
	if len(cs) != 1 {
		t.Fatalf("comments %v", cs)
	}
	for _, body := range cs {
		if !strings.Contains(body, commentMarker(id)) || !strings.Contains(body, "live") {
			t.Fatalf("comment %q", body)
		}
	}
	if code, c := httpCode(func() error { _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr); return err }()); code != http.StatusConflict || c != "pr_exists" {
		t.Fatalf("second pr: %d %s", code, c)
	}
	if _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, PushInput{}); !errors.Is(err, errNothingToPush) {
		t.Fatalf("push of nothing new: %v", err)
	}

	// New work: a plain push to the same branch; a failure keeps its reason.
	if err := e.s.ReportWork(e.ctx, a, id, work(headC, "a.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, PushInput{Branch: "other"}); fieldOf(err) != "branch" {
		t.Fatalf("new branch after a push: %v", err)
	}
	p2, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, PushInput{})
	if err != nil {
		t.Fatal(err)
	}
	if task := e.poll(t, a, 1).Tasks[0]; task.Push == nil || task.Push.ID != p2.ID || task.Push.NewBranch {
		t.Fatalf("a later push makes no new branch: %+v", task.Push)
	}
	if err := e.s.ReportPush(e.ctx, a, id, p2.ID, runnerapi.PushReport{Status: "failed", Reason: "workflow", Detail: "needs workflows"}); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); d.Push.Reason != "workflow" || d.Push.Detail != "needs workflows" || !d.Unpushed {
		t.Fatalf("failed push %+v", d.Push)
	}

	// The guard gives way to discard=true.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, true); err != nil {
		t.Fatal(err)
	}
	e.runJobs(t)
}

func TestPullRequestFailure(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.agentTask(t, a)
	if err := e.s.ReportWork(e.ctx, a, id, work(headA, "a.go")); err != nil {
		t.Fatal(err)
	}

	// Without the App the request fails up front.
	git := e.s.opts.Git
	e.s.opts.Git = nil
	pr := PushInput{OpenPR: true, Title: "Fix", Branch: "fix/login"}
	if code, c := httpCode(func() error { _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr); return err }()); code != http.StatusConflict || c != "no_app" {
		t.Fatalf("no app: %d %s", code, c)
	}
	e.s.opts.Git = git

	// GitHub refusing the PR fails the push with reason pr; asking again
	// with nothing new to push opens it.
	p, err := e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr)
	if err != nil {
		t.Fatal(err)
	}
	fake.Deny("acme/app")
	if err := e.s.ReportPush(e.ctx, a, id, p.ID, runnerapi.PushReport{Status: "done", Head: headB, WorkHead: headA}); err != nil {
		t.Fatal(err)
	}
	d := e.detail(t, id)
	if d.Push.Status != "failed" || d.Push.Reason != "pr" || d.Push.Detail != permissionMessage || d.PullRequest != nil || d.Unpushed {
		t.Fatalf("pr failure %+v", d.Push)
	}
	if code, c := httpCode(gitprovider.ErrPermission); code != http.StatusConflict || c != "app_permissions" {
		t.Fatalf("permission: %d %s", code, c)
	}
	allowed := gitprovidertest.NewFake("acme/app")
	e.s.opts.Git = func(context.Context, string) (gitprovider.Provider, error) { return allowed, nil }
	p, err = e.s.RequestPush(e.ctx, e.owner, e.alice, id, pr)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.ReportPush(e.ctx, a, id, p.ID, runnerapi.PushReport{Status: "done", Head: headB, WorkHead: headA}); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); d.PullRequest == nil || d.Push.Status != "done" || d.Branch != "fix/login" {
		t.Fatalf("retry %+v %+v", d.PullRequest, d.Push)
	}

	// Another open task cannot take the branch.
	other := e.createWithPrompt(t, e.owner, e.alice, "more", "")
	if _, err := e.s.RequestPush(e.ctx, e.owner, e.alice, other, PushInput{Branch: "fix/login"}); !errors.Is(err, errNothingToPush) {
		t.Fatalf("other task without work: %v", err)
	}
}

func TestPRPreviews(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	a, _ := e.runner(t, e.owner, "a")
	sync := func(n int) {
		t.Helper()
		if err := ghsync.EnqueuePRPreview(e.ctx, e.pool, 9, "acme/app", n); err != nil {
			t.Fatal(err)
		}
		e.runJobs(t)
	}
	previewOf := func(n int) (id, commit, desired string) {
		t.Helper()
		err := e.pool.QueryRow(e.ctx,
			`SELECT id::text, commit_sha, desired FROM tasks WHERE kind = 'pr' AND pr_number = $1 ORDER BY created_at DESC LIMIT 1`, n).
			Scan(&id, &commit, &desired)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return id, commit, desired
	}

	// Off by default; owners and admins switch it.
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 5, Title: "Add dark mode", State: "open", HeadRef: "dark", HeadSHA: headA, BaseRef: "main"})
	sync(5)
	if id, _, _ := previewOf(5); id != "" {
		t.Fatal("preview while off")
	}
	if pp, err := e.s.GetPRPreviews(e.ctx, e.member, e.bob, "app"); err != nil || pp.Enabled || pp.CanEdit {
		t.Fatalf("member get %+v %v", pp, err)
	}
	if err := e.s.SetPRPreviews(e.ctx, e.member, e.bob, "app", true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member set: %v", err)
	}
	if err := e.s.SetPRPreviews(e.ctx, e.owner, e.alice, "nope", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	if err := e.s.SetPRPreviews(e.ctx, e.owner, e.alice, "app", true); err != nil {
		t.Fatal(err)
	}

	// An open PR gets a full-stack preview without an agent, and a comment.
	sync(5)
	id, commit, desired := previewOf(5)
	d := e.detail(t, id)
	if commit != headA || desired != "running" || d.Kind != "pr" || d.Ref != "pull/5" || d.Type != "full" || d.AgentName != "" ||
		d.Title != "PR #5: Add dark mode" || d.PullRequest == nil || d.PullRequest.Number != 5 {
		t.Fatalf("preview %+v", d)
	}
	if cs := fake.Comments("acme/app", 5); len(cs) != 1 {
		t.Fatalf("comments %v", cs)
	}
	var other int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM tasks WHERE workspace_id = $1`, e.other).Scan(&other); err != nil || other != 0 {
		t.Fatalf("other workspace got %d tasks: %v", other, err)
	}
	if got := e.poll(t, a, 2).Tasks; len(got) != 1 || got[0].ID != id || got[0].Commit != headA {
		t.Fatalf("claim %+v", got)
	}

	// A new head moves the preview; a skip label deletes it.
	gen := generation(t, e, id)
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 5, Title: "Add dark mode", State: "open", HeadRef: "dark", HeadSHA: headB, BaseRef: "main"})
	sync(5)
	if _, commit, _ := previewOf(5); commit != headB || generation(t, e, id) <= gen {
		t.Fatalf("new head %s", commit)
	}
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 5, State: "open", HeadRef: "dark", HeadSHA: headB, BaseRef: "main", Labels: []string{"no-preview"}})
	sync(5)
	if _, _, desired := previewOf(5); desired != "deleted" {
		t.Fatalf("labelled: %s", desired)
	}

	// A fork's preview waits for an owner or admin to approve each commit,
	// and gets no project secrets.
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 6, Title: "Typo", State: "open", HeadRef: "typo", HeadSHA: headC, BaseRef: "main", Fork: true})
	sync(6)
	fork, _, _ := previewOf(6)
	if d := e.detail(t, fork); !d.CanApproveCommit || d.PullRequest == nil || !d.PullRequest.Fork || d.PullRequest.HeadSHA != headC {
		t.Fatalf("fork preview %+v", d.PullRequest)
	}
	for _, task := range e.poll(t, a, 3).Tasks {
		if task.ID == fork {
			t.Fatal("unapproved fork claimed")
		}
	}
	if err := e.s.ApproveCommit(e.ctx, e.member, e.bob, fork, headC); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member approves: %v", err)
	}
	if err := e.s.ApproveCommit(e.ctx, e.otherOwner(), e.carol, fork, headC); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace approves: %v", err)
	}
	if code, c := httpCode(e.s.ApproveCommit(e.ctx, e.owner, e.alice, fork, headD)); code != http.StatusConflict || c != "stale" {
		t.Fatalf("stale: %d %s", code, c)
	}
	if code, c := httpCode(e.s.ApproveCommit(e.ctx, e.owner, e.alice, id, headB)); code != http.StatusConflict || c != "not_fork" {
		t.Fatalf("not fork: %d %s", code, c)
	}
	if err := e.s.ApproveCommit(e.ctx, e.owner, e.alice, fork, headC); err != nil {
		t.Fatal(err)
	}
	claimed := false
	for _, task := range e.poll(t, a, 3).Tasks {
		if task.ID == fork {
			claimed = task.Fork && task.Commit == headC
		}
	}
	if !claimed {
		t.Fatal("approved fork not claimed")
	}
	var conflict errConflict
	if _, err := e.s.RunnerSecrets(e.ctx, a, fork, runnerapi.SecretsRequest{ConfigSHA256: strings.Repeat("0", 64), Names: []string{"API_KEY"}}); !errors.As(err, &conflict) {
		t.Fatalf("fork secrets: %v", err)
	}
	// A new fork commit waits again; the old one keeps running.
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 6, Title: "Typo", State: "open", HeadRef: "typo", HeadSHA: headD, BaseRef: "main", Fork: true})
	sync(6)
	if _, commit, _ := previewOf(6); commit != headC || !e.detail(t, fork).CanApproveCommit {
		t.Fatalf("new fork head ran: %s", commit)
	}
	e.runJobs(t)
	for _, body := range fake.Comments("acme/app", 6) {
		if !strings.Contains(body, "approve commit ddddddd") {
			t.Fatalf("fork comment %q", body)
		}
	}

	// A PR a task opened gets no separate preview and closes the task's
	// preview when merged.
	e.key(t, e.owner, e.alice, "team2", true, nil)
	owned := e.createWithPrompt(t, e.owner, e.alice, "x", "")
	dbtest.Exec(t, e.pool, `UPDATE tasks SET branch = 'feature/x' WHERE id = $1`, owned)
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 7, Title: "X", State: "open", HeadRef: "feature/x", HeadSHA: headA, BaseRef: "main"})
	sync(7)
	if pid, _, _ := previewOf(7); pid != "" {
		t.Fatal("preview of a task's PR")
	}
	if d := e.detail(t, owned); d.PullRequest == nil || d.PullRequest.Number != 7 {
		t.Fatalf("task's pr %+v", d.PullRequest)
	}
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 7, Title: "X", State: "merged", HeadRef: "feature/x", HeadSHA: headA, BaseRef: "main"})
	sync(7)
	if d := e.detail(t, owned); d.Desired != "deleted" || d.PullRequest.State != "merged" {
		t.Fatalf("merged %s %+v", d.Desired, d.PullRequest)
	}

	// Closed: the preview goes. Off: every preview of the project goes.
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 8, Title: "Y", State: "open", HeadRef: "y", HeadSHA: headA, BaseRef: "main"})
	sync(8)
	if _, _, desired := previewOf(8); desired != "running" {
		t.Fatalf("pr 8: %s", desired)
	}
	if err := e.s.SetPRPreviews(e.ctx, e.owner, e.alice, "app", false); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{6, 8} {
		if _, _, desired := previewOf(n); desired != "deleted" {
			t.Fatalf("pr %d after off: %s", n, desired)
		}
	}
	e.runJobs(t)
	for _, body := range fake.Comments("acme/app", 8) {
		if !strings.Contains(body, "removed") {
			t.Fatalf("removed comment %q", body)
		}
	}
}

func TestPRCheck(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	if err := e.s.SetPRPreviews(e.ctx, e.owner, e.alice, "app", true); err != nil {
		t.Fatal(err)
	}
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 1, Title: "A", State: "open", HeadRef: "a", HeadSHA: headA, BaseRef: "main"})
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 2, Title: "B", State: "open", HeadRef: "b", HeadSHA: headB, BaseRef: "main",
		Labels: []string{"no preview"}})

	etags, err := e.s.checkPRs(e.ctx, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.queuedJobs(t, ghsync.KindPRPreview); strings.Join(got, ",") != "acme/app#1" {
		t.Fatalf("first check queued %v", got)
	}
	e.runJobs(t)

	// Unchanged (ETag): nothing; one PR's new head: that PR only.
	if etags, err = e.s.checkPRs(e.ctx, etags); err != nil || len(e.queuedJobs(t, ghsync.KindPRPreview)) != 0 {
		t.Fatalf("unchanged check queued: %v", err)
	}
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 1, Title: "A", State: "open", HeadRef: "a", HeadSHA: headC, BaseRef: "main"})
	if etags, err = e.s.checkPRs(e.ctx, etags); err != nil {
		t.Fatal(err)
	}
	if got := e.queuedJobs(t, ghsync.KindPRPreview); strings.Join(got, ",") != "acme/app#1" {
		t.Fatalf("changed check queued %v", got)
	}
	e.runJobs(t)

	// A stored open PR missing from the list (closed) is queued too.
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 1, Title: "A", State: "closed", HeadRef: "a", HeadSHA: headC, BaseRef: "main"})
	if _, err = e.s.checkPRs(e.ctx, etags); err != nil {
		t.Fatal(err)
	}
	if got := e.queuedJobs(t, ghsync.KindPRPreview); strings.Join(got, ",") != "acme/app#1" {
		t.Fatalf("closed check queued %v", got)
	}
	e.runJobs(t)
	var desired string
	if err := e.pool.QueryRow(e.ctx, `SELECT desired FROM tasks WHERE pr_number = 1`).Scan(&desired); err != nil || desired != "deleted" {
		t.Fatalf("closed preview %s %v", desired, err)
	}
}

// Turning previews on reaches PRs that are already open: the repo was in the
// check for a task's PR, so its list is unchanged (ETag) and no webhook comes.
func TestPRPreviewsOnOpenPRs(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	e.runner(t, e.owner, "a")
	e.key(t, e.owner, e.alice, "team2", true, nil)
	owned := e.createWithPrompt(t, e.owner, e.alice, "x", "")
	dbtest.Exec(t, e.pool, `UPDATE tasks SET branch = 'feature/x', pr_number = 7, pr_state = 'open', pr_head_sha = $2 WHERE id = $1`, owned, headA)
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 7, Title: "X", State: "open", HeadRef: "feature/x", HeadSHA: headA, BaseRef: "main"})
	fake.AddPR(gitprovider.PR{Repo: "acme/app", Number: 9, Title: "Y", State: "open", HeadRef: "y", HeadSHA: headB, BaseRef: "main"})

	etags, err := e.s.checkPRs(e.ctx, map[string]string{})
	if err != nil || len(e.queuedJobs(t, ghsync.KindPRPreview)) != 0 {
		t.Fatalf("check with previews off queued: %v %v", e.queuedJobs(t, ghsync.KindPRPreview), err)
	}

	// The check: the flag changed, so the unchanged list is read in full.
	dbtest.Exec(t, e.pool, `UPDATE projects SET pr_previews = true`)
	if _, err := e.s.checkPRs(e.ctx, etags); err != nil {
		t.Fatal(err)
	}
	if got := e.queuedJobs(t, ghsync.KindPRPreview); strings.Join(got, ",") != "acme/app#9" {
		t.Fatalf("check after on queued %v", got)
	}
	dbtest.Exec(t, e.pool, `DELETE FROM jobs WHERE kind = $1`, ghsync.KindPRPreview)

	// The switch itself queues them, with no check running.
	dbtest.Exec(t, e.pool, `UPDATE projects SET pr_previews = false`)
	if err := e.s.SetPRPreviews(e.ctx, e.owner, e.alice, "app", true); err != nil {
		t.Fatal(err)
	}
	if got := e.queuedJobs(t, ghsync.KindPRPreview); strings.Join(got, ",") != "acme/app#9" {
		t.Fatalf("switch on queued %v", got)
	}
}

func TestDefaultBranch(t *testing.T) {
	for title, want := range map[string]string{
		"Fix the login bug!":       "task/3-fix-the-login-bug",
		"  ---  ":                  "task/3",
		"Ünïcode → ascii only":     "task/3-n-code-ascii-only",
		strings.Repeat("abc ", 20): "task/3-abc-abc-abc-abc-abc-abc-abc-abc-abc-abc",
	} {
		if got := defaultBranch(3, title); got != want || !runnerapi.ValidBranch(got) {
			t.Errorf("%q: %q", title, got)
		}
	}
}
