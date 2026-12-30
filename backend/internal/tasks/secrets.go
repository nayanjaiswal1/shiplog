package tasks

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	previewconfig "github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// ErrTooManySecrets means the project already holds runnerapi.MaxSecrets.
var ErrTooManySecrets = errors.New("tasks: project holds the most secrets allowed")

// ProjectSecret is a secret as the dashboard lists it; values are never
// read back.
type ProjectSecret struct {
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy *UserRef  `json:"updated_by"`
}

// secretProject finds the project the caller may see; ErrNotFound otherwise.
func (s *Service) secretProject(ctx context.Context, cur workspaces.Current, userID, slug string) (string, error) {
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("tasks: project: %w", err)
	}
	return p.ID, nil
}

// ListSecrets returns the names of the project's secrets, sorted. A project
// holds at most runnerapi.MaxSecrets, so this is the whole list.
func (s *Service) ListSecrets(ctx context.Context, cur workspaces.Current, userID, slug string) ([]ProjectSecret, error) {
	projectID, err := s.secretProject(ctx, cur, userID, slug)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT ps.name, ps.updated_at, u.login FROM project_secrets ps
		 LEFT JOIN users u ON u.id = ps.updated_by
		 WHERE ps.project_id = $1 ORDER BY ps.name LIMIT $2`, projectID, runnerapi.MaxSecrets)
	if err != nil {
		return nil, fmt.Errorf("tasks: list secrets: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ProjectSecret, error) {
		var ps ProjectSecret
		var login *string
		if err := r.Scan(&ps.Name, &ps.UpdatedAt, &login); err != nil {
			return ps, err
		}
		if login != nil {
			ps.UpdatedBy = &UserRef{Login: *login}
		}
		return ps, nil
	})
	if err != nil {
		return nil, fmt.Errorf("tasks: scan secrets: %w", err)
	}
	if out == nil {
		out = []ProjectSecret{}
	}
	return out, nil
}

// PutSecret sets a project secret and wakes the project's open tasks, so a
// task that failed for a missing secret is tried again and running ones get
// the new value. name and value are already validated.
func (s *Service) PutSecret(ctx context.Context, cur workspaces.Current, userID, slug, name, value string) error {
	sealed, err := s.vault.Encrypt([]byte(value))
	if err != nil {
		return fmt.Errorf("tasks: encrypt secret: %w", err)
	}
	return s.changeSecret(ctx, cur, userID, slug, func(tx pgx.Tx, projectID string) error {
		// The generation lock serialises every secret write, so this count
		// cannot race another PUT past the limit.
		var count int
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT count(*), COALESCE(bool_or(name = $2), false) FROM project_secrets WHERE project_id = $1`,
			projectID, name).Scan(&count, &exists); err != nil {
			return fmt.Errorf("tasks: count secrets: %w", err)
		}
		if !exists && count >= runnerapi.MaxSecrets {
			return ErrTooManySecrets
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO project_secrets (project_id, name, value_enc, updated_by) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (project_id, name) DO UPDATE
			 SET value_enc = EXCLUDED.value_enc, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			projectID, name, base64.StdEncoding.EncodeToString(sealed), userID); err != nil {
			return fmt.Errorf("tasks: save secret: %w", err)
		}
		return nil
	})
}

// DeleteSecret removes a project secret (ErrNotFound when absent) and wakes
// the project's open tasks.
func (s *Service) DeleteSecret(ctx context.Context, cur workspaces.Current, userID, slug, name string) error {
	return s.changeSecret(ctx, cur, userID, slug, func(tx pgx.Tx, projectID string) error {
		tag, err := tx.Exec(ctx, `DELETE FROM project_secrets WHERE project_id = $1 AND name = $2`, projectID, name)
		if err != nil {
			return fmt.Errorf("tasks: delete secret: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// changeSecret runs change for an owner or admin and bumps the generation of
// the project's tasks that are not closed, in one transaction, as Approve.
func (s *Service) changeSecret(ctx context.Context, cur workspaces.Current, userID, slug string, change func(pgx.Tx, string) error) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	projectID, err := s.secretProject(ctx, cur, userID, slug)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	if err := change(tx, projectID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET generation = nextval('task_generation_seq'), updated_at = now() WHERE project_id = $1 AND state <> 'closed'`,
		projectID); err != nil {
		return fmt.Errorf("tasks: wake tasks: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit secret: %w", err)
	}
	return nil
}

// errConflict is a runner request the task's state does not allow (409);
// the message says why.
type errConflict struct{ msg string }

func (e errConflict) Error() string { return e.msg }

// validateSecretsRequest checks the request's shape (400).
func validateSecretsRequest(req runnerapi.SecretsRequest) error {
	if !sha256RE.MatchString(req.ConfigSHA256) {
		return badReport("config_sha256 must be 64 lower-case hex characters")
	}
	if len(req.Names) == 0 || len(req.Names) > runnerapi.MaxSecrets {
		return badReport("names must hold 1 to %d secret names", runnerapi.MaxSecrets)
	}
	seen := make(map[string]bool, len(req.Names))
	for _, n := range req.Names {
		if !runnerapi.ValidSecretName(n) {
			return badReport("%q is not a valid secret name", cutBytes(n, 100))
		}
		if seen[n] {
			return badReport("%q is listed twice", n)
		}
		seen[n] = true
	}
	return nil
}

// RunnerSecrets returns the project secrets the task's approved config
// names. Values never go to logs or events: errors here name secrets, never
// their values.
func (s *Service) RunnerSecrets(ctx context.Context, c caller, taskID string, req runnerapi.SecretsRequest) (runnerapi.SecretsResponse, error) {
	var none runnerapi.SecretsResponse
	if err := validateSecretsRequest(req); err != nil {
		return none, err
	}
	projectID, cfg, err := s.approvedConfig(ctx, c, taskID, req.ConfigSHA256)
	if err != nil {
		return none, err
	}
	named := cfg.SecretNames()
	for _, n := range req.Names {
		if _, found := slices.BinarySearch(named, n); !found {
			return none, badReport("the approved config does not name the secret %s", n)
		}
	}
	rows, err := s.pool.Query(ctx,
		`SELECT name, value_enc FROM project_secrets WHERE project_id = $1 AND name = ANY($2)`, projectID, req.Names)
	if err != nil {
		return none, fmt.Errorf("tasks: load secrets: %w", err)
	}
	type sealed struct{ name, enc string }
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sealed, error) {
		var x sealed
		return x, r.Scan(&x.name, &x.enc)
	})
	if err != nil {
		return none, fmt.Errorf("tasks: scan secrets: %w", err)
	}
	resp := runnerapi.SecretsResponse{Values: make(map[string]string, len(found)), Missing: []string{}}
	for _, x := range found {
		raw, err := base64.StdEncoding.DecodeString(x.enc)
		if err != nil {
			return none, fmt.Errorf("tasks: decode secret %s: %w", x.name, err)
		}
		val, err := s.vault.Decrypt(raw)
		if err != nil {
			return none, fmt.Errorf("tasks: decrypt secret %s: %w", x.name, err)
		}
		resp.Values[x.name] = string(val)
	}
	for _, n := range req.Names {
		if _, ok := resp.Values[n]; !ok {
			resp.Missing = append(resp.Missing, n)
		}
	}
	slices.Sort(resp.Missing)
	return resp, nil
}

// approvedConfig returns the project and parsed preview.yml of a running
// task of the runner. The file must be approved by hash; a fork PR preview
// is refused (errConflict), so it gets neither secrets nor repo tokens.
func (s *Service) approvedConfig(ctx context.Context, c caller, taskID, sha string) (string, *previewconfig.Config, error) {
	var desired, state string
	var projectID *string
	var fork bool
	err := s.pool.QueryRow(ctx,
		`SELECT desired, state, project_id::text, pr_fork FROM tasks WHERE id = $1 AND runner_id = $2`, taskID, c.ID,
	).Scan(&desired, &state, &projectID, &fork)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("tasks: load for secrets: %w", err)
	}
	if fork {
		return "", nil, errConflict{"a fork PR preview gets no project secrets"}
	}
	if desired != runnerapi.DesiredRunning || state == runnerapi.StateClosed || projectID == nil {
		return "", nil, errConflict{"secrets are given only to a running task that has a project"}
	}
	var body string
	err = s.pool.QueryRow(ctx,
		`SELECT body FROM preview_configs WHERE project_id = $1 AND sha256 = $2 AND approved_at IS NOT NULL`,
		*projectID, sha).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, errConflict{"config_sha256 is not approved for the task's project"}
	}
	if err != nil {
		return "", nil, fmt.Errorf("tasks: load config for secrets: %w", err)
	}
	cfg, err := previewconfig.Parse([]byte(body))
	if err != nil {
		return "", nil, errConflict{"the approved config does not parse; fix preview.yml"}
	}
	return *projectID, cfg, nil
}

// RunnerRepoTokens mints a read-only token for each repo in the approved
// config's prepare.private_repos. Tokens are never logged or stored.
func (s *Service) RunnerRepoTokens(ctx context.Context, c caller, taskID string, req runnerapi.RepoTokensRequest) (runnerapi.RepoTokens, error) {
	none := runnerapi.RepoTokens{Tokens: []runnerapi.RepoToken{}}
	if !sha256RE.MatchString(req.ConfigSHA256) {
		return none, badReport("config_sha256 must be 64 lower-case hex characters")
	}
	projectID, cfg, err := s.approvedConfig(ctx, c, taskID, req.ConfigSHA256)
	if err != nil {
		return none, err
	}
	if cfg.Prepare == nil || len(cfg.Prepare.PrivateRepos) == 0 {
		return none, nil
	}
	var workspaceID, account string
	if err := s.pool.QueryRow(ctx,
		`SELECT w.id::text, w.github_account FROM projects p JOIN workspaces w ON w.id = p.workspace_id WHERE p.id = $1`,
		projectID).Scan(&workspaceID, &account); err != nil {
		return none, fmt.Errorf("tasks: load workspace for repo tokens: %w", err)
	}
	prov, err := s.provider(ctx, workspaceID)
	if errors.Is(err, gitprovider.ErrNoApp) {
		return none, errConflict{"prepare.private_repos needs shiplog's GitHub App: install it on " +
			strings.Join(cfg.Prepare.PrivateRepos, ", ") + " and link it to this workspace, then start the preview again"}
	}
	if err != nil {
		return none, err
	}
	out := none
	for _, repo := range cfg.Prepare.PrivateRepos {
		cannot := errConflict{"shiplog's GitHub App cannot read " + repo + " (prepare.private_repos): add the repo to the App's installation on GitHub, then start the preview again"}
		// An installation covers one account, and GitHub picks the repo by
		// name alone: another owner's repo must not become ours of that name.
		if owner, _, _ := strings.Cut(repo, "/"); !strings.EqualFold(owner, account) {
			return none, cannot
		}
		tok, err := prov.CloneToken(ctx, strings.ToLower(repo))
		if errors.Is(err, gitprovider.ErrPermission) || errors.Is(err, gitprovider.ErrNotFound) {
			return none, cannot
		}
		if err != nil {
			return none, fmt.Errorf("tasks: token for private repo %s: %w", repo, err)
		}
		out.Tokens = append(out.Tokens, runnerapi.RepoToken{Repo: repo,
			CloneToken: runnerapi.CloneToken{Token: tok.Token, ExpiresAt: tok.ExpiresAt, Username: tok.Username, Remote: tok.Remote}})
	}
	return out, nil
}

// HTTP handlers.

// secretParams reads {slug} and {name}; an invalid slug is 404.
func secretParams(w http.ResponseWriter, r *http.Request) (slug, name string, ok bool) {
	slug = chi.URLParam(r, "slug")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return "", "", false
	}
	return slug, chi.URLParam(r, "name"), true
}

// secretValueProblem explains what is wrong with a secret value; "" = fine.
func secretValueProblem(v string) string {
	if v == "" || len(v) > runnerapi.MaxSecretValue || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return fmt.Sprintf("Enter a value of 1 to %d bytes of text, without NUL characters.", runnerapi.MaxSecretValue)
	}
	return ""
}

func (s *Service) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	slug, _, ok := secretParams(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	items, err := s.ListSecrets(r.Context(), cur, uid(r), slug)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": ""})
}

func (s *Service) handlePutSecret(w http.ResponseWriter, r *http.Request) {
	slug, name, ok := secretParams(w, r)
	if !ok {
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	fields := map[string]string{}
	if !runnerapi.ValidSecretName(name) {
		fields["name"] = "Use A-Z, 0-9 and _, starting with a letter (max 100 characters)."
	}
	if msg := secretValueProblem(req.Value); msg != "" {
		fields["value"] = msg
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.PutSecret(r.Context(), cur, uid(r), slug, name, req.Value); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	slug, name, ok := secretParams(w, r)
	if !ok {
		return
	}
	if !runnerapi.ValidSecretName(name) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.DeleteSecret(r.Context(), cur, uid(r), slug, name); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRunnerSecrets(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req runnerapi.SecretsRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	resp, err := s.RunnerSecrets(r.Context(), runnerFrom(r.Context()), id, req)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, resp)
}

func (s *Service) handleRunnerRepoTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req runnerapi.RepoTokensRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	resp, err := s.RunnerRepoTokens(r.Context(), runnerFrom(r.Context()), id, req)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, resp)
}
