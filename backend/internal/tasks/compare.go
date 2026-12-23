package tasks

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// maxCompareFiles bounds the changed files of one side.
const maxCompareFiles = 500

// ChangedFile is a file the agent changed: with the runner's work report
// (milestone 5) Changes is its added plus removed lines (at least 1, so a
// binary file shows as changed), for older tasks how
// many times the agent changed it.
type ChangedFile struct {
	Path    string `json:"path"`
	Changes int    `json:"changes"`
}

// CompareSide is one task of GET /api/tasks/compare.
type CompareSide struct {
	Task         Detail        `json:"task"`
	Files        []ChangedFile `json:"files"`
	FilesMore    bool          `json:"files_more"`
	AgentSeconds int64         `json:"agent_seconds"`
	Turns        int           `json:"turns"`
}

// Compare returns two visible tasks side by side (contracts m4 §4), with
// the files of the runner's last work report (contracts m5 §6), or for a
// task without one the agent's file_changed events.
func (s *Service) Compare(ctx context.Context, cur workspaces.Current, userID, a, b string) (CompareSide, CompareSide, error) {
	sa, err := s.compareSide(ctx, cur, userID, a)
	if err != nil {
		return sa, CompareSide{}, err
	}
	sb, err := s.compareSide(ctx, cur, userID, b)
	return sa, sb, err
}

func (s *Service) compareSide(ctx context.Context, cur workspaces.Current, userID, id string) (CompareSide, error) {
	var side CompareSide
	var err error
	if side.Task, err = s.Get(ctx, cur, userID, id); err != nil {
		return side, err
	}
	var reported, truncated bool
	var changes []runnerapi.FileChange
	if err := s.pool.QueryRow(ctx, `SELECT work_head <> '', changes, changes_truncated FROM tasks WHERE id = $1`, id).
		Scan(&reported, &changes, &truncated); err != nil {
		return side, fmt.Errorf("tasks: work report: %w", err)
	}
	if reported {
		side.Files, side.FilesMore = make([]ChangedFile, 0, min(len(changes), maxCompareFiles)), truncated
		for i, c := range changes {
			if i == maxCompareFiles {
				side.FilesMore = true
				break
			}
			side.Files = append(side.Files, ChangedFile{Path: c.Path, Changes: max(c.Added+c.Removed, 1)})
		}
		return side, s.agentTime(ctx, id, &side)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT body->>'path', count(*) FROM task_agent_events
		 WHERE task_id = $1 AND kind = $2 AND COALESCE(body->>'path', '') <> ''
		 GROUP BY 1 ORDER BY 1 LIMIT $3`, id, coding.KindFileChanged, maxCompareFiles+1)
	if err != nil {
		return side, fmt.Errorf("tasks: changed files: %w", err)
	}
	side.Files, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChangedFile, error) {
		var f ChangedFile
		return f, r.Scan(&f.Path, &f.Changes)
	})
	if err != nil {
		return side, fmt.Errorf("tasks: scan changed files: %w", err)
	}
	if len(side.Files) > maxCompareFiles {
		side.Files, side.FilesMore = side.Files[:maxCompareFiles], true
	}
	if side.Files == nil {
		side.Files = []ChangedFile{}
	}
	return side, s.agentTime(ctx, id, &side)
}

// agentTime fills the side's agent seconds and turns.
func (s *Service) agentTime(ctx context.Context, id string, side *CompareSide) error {
	if err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(sum(floor(extract(epoch FROM finished_at - started_at))), 0)::bigint, count(*)
		 FROM task_messages WHERE task_id = $1 AND started_at IS NOT NULL AND finished_at IS NOT NULL`, id,
	).Scan(&side.AgentSeconds, &side.Turns); err != nil {
		return fmt.Errorf("tasks: agent time: %w", err)
	}
	return nil
}

func (s *Service) handleCompare(w http.ResponseWriter, r *http.Request) {
	a, b := strings.ToLower(r.URL.Query().Get("a")), strings.ToLower(r.URL.Query().Get("b"))
	fields := map[string]string{}
	if !users.ValidUUID(a) {
		fields["a"] = "Choose a task."
	}
	switch {
	case !users.ValidUUID(b):
		fields["b"] = "Choose a task."
	case a == b:
		fields["b"] = "Choose a different task."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	sa, sb, err := s.Compare(r.Context(), cur, uid(r), a, b)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]CompareSide{"a": sa, "b": sb})
}
