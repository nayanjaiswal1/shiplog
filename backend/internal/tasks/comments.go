package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// The PR comment (contracts m5 §3.4): one comment per task, edited in place.

// jobPRComment writes a task's PR comment; key: the task id.
const (
	jobPRComment      = "task-pr-comment"
	prCommentAttempts = 5
)

// commentStates are the task states whose arrival rewrites the comment.
var commentStates = map[string]bool{
	runnerapi.StateStarting: true, runnerapi.StateReady: true, runnerapi.StateFailed: true,
	runnerapi.StateNeedsApproval: true, runnerapi.StateClosed: true,
}

type commentJob struct {
	TaskID string `json:"task_id"`
}

// enqueueComment queues a rewrite of the task's PR comment; one waiting
// already covers it.
func enqueueComment(ctx context.Context, q jobs.Execer, taskID string) error {
	return jobs.Enqueue(ctx, q, jobPRComment, taskID, commentJob{TaskID: taskID}, prCommentAttempts)
}

// Register adds the milestone 5 job handlers: the PR comment and the PR
// preview sync (ghsync.KindPRPreview).
func (s *Service) Register(q *jobs.Queue) {
	q.Handle(jobPRComment, s.commentJob)
	q.Handle(ghsync.KindPRPreview, s.prPreviewJob)
}

// commentTask is what the comment shows of a task.
type commentTask struct {
	id, kind, state, desired, detail, prState, head, approved string
	number                                                    int64
	fork                                                      bool
}

func (s *Service) commentJob(ctx context.Context, j jobs.Job) error {
	var in commentJob
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return jobs.Permanent(fmt.Errorf("decode payload: %w", err))
	}
	var t commentTask
	var workspaceID, repo string
	var prNumber *int
	var commentID int64
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, workspace_id::text, repo, pr_number, COALESCE(pr_comment_id, 0), number, kind, state, desired, detail,
		        pr_state, pr_head_sha, pr_approved_sha, pr_fork
		 FROM tasks WHERE id = $1`, in.TaskID,
	).Scan(&t.id, &workspaceID, &repo, &prNumber, &commentID, &t.number, &t.kind, &t.state, &t.desired, &t.detail,
		&t.prState, &t.head, &t.approved, &t.fork)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && prNumber == nil) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load task for comment: %w", err)
	}
	prov, err := s.provider(ctx, workspaceID)
	if err != nil {
		return jobs.Permanent(err)
	}
	marker := commentMarker(t.id)
	id, err := prov.UpsertComment(ctx, repo, *prNumber, commentID, marker, commentBody(s.opts.PublicURL, t))
	if errors.Is(err, gitprovider.ErrNoApp) || errors.Is(err, gitprovider.ErrPermission) || errors.Is(err, gitprovider.ErrNotFound) {
		return jobs.Permanent(err)
	}
	if err != nil {
		return fmt.Errorf("write comment: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE tasks SET pr_comment_id = $2 WHERE id = $1`, t.id, id); err != nil {
		return fmt.Errorf("store comment id: %w", err)
	}
	return nil
}

func commentMarker(taskID string) string { return "<!-- shiplog-preview:" + taskID + " -->" }

// commentBody is the comment's text.
func commentBody(publicURL string, t commentTask) string {
	body := commentMarker(t.id) + "\n**shiplog preview** for task #" + strconv.FormatInt(t.number, 10) +
		": [Open preview](" + publicURL + "/tasks/" + t.id + ") · " + commentState(t)
	if u, err := url.Parse(publicURL); err == nil {
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			body += "\nThis link works only on the computer that runs shiplog."
		}
	}
	return body
}

func commentState(t commentTask) string {
	switch {
	case t.prState == gitprovider.PRClosed || t.prState == gitprovider.PRMerged || t.desired == runnerapi.DesiredDeleted ||
		t.state == runnerapi.StateClosed:
		return "removed"
	case t.kind == runnerapi.KindPR && t.fork && len(t.head) >= 7 && t.head != t.approved:
		return "waiting for an admin to approve commit " + t.head[:7]
	case t.state == runnerapi.StateNeedsApproval:
		return "waiting for approval of the new preview config"
	case t.state == runnerapi.StateReady || t.state == runnerapi.StateAsleep:
		return "live" // opening the link wakes a sleeping preview
	case t.state == runnerapi.StateFailed:
		line, _, _ := strings.Cut(strings.TrimSpace(t.detail), "\n")
		if line == "" {
			return "broken"
		}
		return "broken: " + line
	}
	return "starting"
}
