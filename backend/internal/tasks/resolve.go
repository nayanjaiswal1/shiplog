package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	previewconfig "github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// ResolveConfig is what resolve found of the preview.yml at the ref.
type ResolveConfig struct {
	Found    bool   `json:"found"`
	SHA256   string `json:"sha256"`
	Approved bool   `json:"approved"`
}

// ResolveResult is POST /api/tasks/resolve: the final settings, where each
// came from, and what the task would get, before it starts.
type ResolveResult struct {
	Settings runnerapi.Settings `json:"settings"`
	Sources  plan.Sources       `json:"sources"`
	Choices  []runnerapi.Choice `json:"choices"`
	Config   ResolveConfig      `json:"config"`
	Problems []string           `json:"problems"`
	// Template is the chosen template and ProjectDefault the project's
	// default when it applies under it (milestone 4); nil when none or
	// when the default is the chosen template. Template.ID is "builtin:<slug>" for a
	// built-in.
	Template       *TemplateRef `json:"template"`
	ProjectDefault *TemplateRef `json:"project_default"`
}

// Resolve merges in's settings and plans its data as a runner would
// (contracts m3 §5.6). What would make the task fail later is a sentence in
// Problems, not an error.
//
// ponytail: with several runners, resolve uses the servers of the
// latest-seen usable runner with the task's labels; the claiming runner's
// report is the truth.
func (s *Service) Resolve(ctx context.Context, cur workspaces.Current, userID string, in CreateInput) (ResolveResult, error) {
	p, repo, err := s.projectRepo(ctx, cur, userID, in.Project, in.Repo)
	if err != nil {
		return ResolveResult{}, err
	}
	settings, sources, chosen, def, err := s.merge(ctx, cur.ID, p.ID, in)
	if err != nil {
		return ResolveResult{}, err
	}
	res := ResolveResult{Settings: settings, Sources: sources, Choices: []runnerapi.Choice{}, Problems: []string{},
		Template: chosen, ProjectDefault: def}
	gh, err := s.ws.GitHub(ctx, cur.ID, userID)
	if err != nil {
		return res, fmt.Errorf("tasks: github client: %w", err)
	}
	commit, err := refCommit(ctx, gh, repo.FullName, in.Ref)
	if err != nil {
		return res, err
	}
	var hasLabels bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runners r WHERE `+usableRunner+` AND r.labels @> $2::text[])`,
		cur.ID, settings.Labels).Scan(&hasLabels); err != nil {
		return res, fmt.Errorf("tasks: runner labels: %w", err)
	}
	if !hasLabels && len(settings.Labels) > 0 {
		res.Problems = append(res.Problems, noLabelsMessage(settings.Labels))
	}
	if settings.Type == runnerapi.TypeUI && repo.DefaultBranch == "" {
		res.Problems = append(res.Problems, "The repo's default branch is not known yet; sync the project first.")
	}
	body, err := gh.FileAt(ctx, repo.FullName, commit, previewconfig.Path, maxConfigBody)
	switch {
	case errors.Is(err, github.ErrNotFound):
		res.Problems = append(res.Problems, fmt.Sprintf("There is no %s at %s; the task fails until one is added.", previewconfig.Path, in.Ref))
		return res, nil
	case errors.Is(err, github.ErrTooLarge):
		res.Problems = append(res.Problems, fmt.Sprintf("%s at %s is larger than %d KiB.", previewconfig.Path, in.Ref, maxConfigBody>>10))
		return res, nil
	case err != nil:
		return res, fmt.Errorf("tasks: read config: %w", err)
	}
	sum := sha256.Sum256(body)
	res.Config = ResolveConfig{Found: true, SHA256: hex.EncodeToString(sum[:])}
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM preview_configs WHERE project_id = $1 AND sha256 = $2 AND approved_at IS NOT NULL)`,
		p.ID, res.Config.SHA256).Scan(&res.Config.Approved); err != nil {
		return res, fmt.Errorf("tasks: config approval: %w", err)
	}
	cfg, err := previewconfig.Parse(body)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("%s at %s is not valid: %v", previewconfig.Path, in.Ref, err))
		return res, nil
	}
	var servers runnerapi.Servers
	err = s.pool.QueryRow(ctx,
		`SELECT servers FROM runners r WHERE `+usableRunner+` AND r.last_seen_at IS NOT NULL AND r.labels @> $2::text[]
		 ORDER BY r.last_seen_at DESC, r.id LIMIT 1`,
		cur.ID, settings.Labels).Scan(&servers)
	if errors.Is(err, pgx.ErrNoRows) {
		if hasLabels || len(settings.Labels) == 0 { // else the label sentence already says it
			res.Problems = append(res.Problems, "No runner of this workspace has checked in yet, so its data servers are not known.")
		}
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("tasks: runner servers: %w", err)
	}
	choices, err := plan.Data(cfg, settings, servers)
	var fe *plan.FieldError
	switch {
	case errors.As(err, &fe):
		res.Problems = append(res.Problems, fe.Message)
	case err != nil:
		res.Problems = append(res.Problems, err.Error())
	default:
		res.Choices = choices
	}
	return res, nil
}

func (s *Service) handleResolve(w http.ResponseWriter, r *http.Request) {
	in, ok := s.decodeCreate(w, r, false)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	res, err := s.Resolve(r.Context(), cur, uid(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, res)
}
