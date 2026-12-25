package tasks

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	previewconfig "github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ratelimit"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// "Draft it for me" (contracts m7 §3.3): the API reads a few files of the
// repo through GitHub and asks the caller's model key for a preview.yml.
// Nothing from the repo runs.
//
// ponytail: a single model call over quoted files (plus one retry with the
// parser's errors), not an agent turn exploring the repo; it misses what the
// quoted files do not show. Upgrade path: an agent-only turn in a runner
// container without services, once the runner offers one.

//go:embed draft_prompt.md
var draftPromptFile string

// draftPrompt is the system prompt, with LF line ends whatever the checkout.
var draftPrompt = strings.ReplaceAll(draftPromptFile, "\r\n", "\n")

// Draft bounds besides those of m7.go.
const (
	draftDefaultClaude = "claude-opus-5-5" // config's and qa's default model
	draftFileMax       = 16 << 10          // bytes quoted of one file
	draftMaxQuoted     = 40                // files quoted at most
	draftDetailMax     = 2000              // bytes of parser errors answered
	draftURLMax        = 8000              // bytes of NewFileURL
	draftPerHour       = 10                // drafts per person per hour
)

// draftLimiter allows draftPerHour drafts per person.
// ponytail: in memory per API process (see package ratelimit); with N API
// replicas a person gets up to N×10 an hour. Move to a Postgres counter when
// the API scales out.
var draftLimiter = ratelimit.New(draftPerHour, time.Hour)

// draftError is a draft failure with its own status and code.
type draftError struct {
	status    int
	code, msg string
	detail    string // draft_invalid: the parser's errors
}

func (e draftError) Error() string { return "tasks: draft: " + e.code }

var (
	errKeyPaused  = draftError{status: http.StatusConflict, code: "key_paused", msg: "This key is paused. Resume it, or choose another key."}
	errKeyLimit   = draftError{status: http.StatusConflict, code: "key_limit", msg: "This key has used its tokens for today. Choose another key, or try tomorrow."}
	errDraftRate  = draftError{status: http.StatusTooManyRequests, code: "rate_limited", msg: fmt.Sprintf("At most %d drafts an hour. Try again later.", draftPerHour)}
	errDraftSlow  = draftError{status: http.StatusGatewayTimeout, code: "timeout", msg: "The model took too long to answer. Try again."}
	errDraftNoKey = fieldError("key_id", "Choose a key you may use for this project.")
)

func errDraftProvider(provider string) error {
	return draftError{status: http.StatusBadGateway, code: "provider", msg: "Could not get an answer from " + agentInfo[provider].company + ". Try again."}
}

// draftKey is the key a draft runs with.
type draftKey struct {
	id, provider, model string
	value               string
}

// draftKeyFor loads the key the caller asked for and picks the model
// (contracts m7 §3.3 step 1).
func (s *Service) draftKeyFor(ctx context.Context, cur workspaces.Current, userID, projectID, keyID, model string) (draftKey, error) {
	var k draftKey
	var enc string
	var paused bool
	var models []string
	var maxDay, used int64
	err := s.pool.QueryRow(ctx,
		`SELECT k.provider, k.value_enc, k.paused_at IS NOT NULL, k.models, COALESCE(k.max_day_tokens, 0), `+usedToday+`
		 FROM agent_keys k
		 WHERE `+keyVisible+` AND k.id = $3 AND (k.project_ids IS NULL OR $4::uuid = ANY(k.project_ids))`,
		cur.ID, userID, keyID, projectID).Scan(&k.provider, &enc, &paused, &models, &maxDay, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, errDraftNoKey
	}
	if err != nil {
		return k, fmt.Errorf("tasks: draft key: %w", err)
	}
	if _, ok := s.agents[k.provider].(coding.Completer); !ok {
		return k, errDraftNoKey
	}
	k.id, k.model = keyID, model
	switch {
	case model != "" && len(models) > 0 && !slices.Contains(models, model):
		return k, fieldError("model", "This key allows only "+strings.Join(models, ", ")+".")
	case model != "":
	case len(models) > 0:
		k.model = models[0]
	case k.provider == "claude":
		k.model = draftDefaultClaude
	default:
		return k, fieldError("model", "Name a model for this Codex key.")
	}
	if paused {
		return k, errKeyPaused
	}
	if maxDay > 0 && used >= maxDay {
		return k, errKeyLimit
	}
	value, err := s.previewKey(enc)
	if err != nil {
		return k, fmt.Errorf("tasks: draft key value: %w", err)
	}
	k.value = string(value)
	return k, nil
}

// DraftConfig drafts a preview.yml for a repo of a project, stores it and
// returns it. in is checked by the handler (shape); this checks the rest.
func (s *Service) DraftConfig(ctx context.Context, cur workspaces.Current, userID, slug string, in DraftRequest) (Draft, error) {
	p, repo, err := s.projectRepo(ctx, cur, userID, slug, in.Repo)
	if errors.Is(err, ErrNoProject) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, err
	}
	k, err := s.draftKeyFor(ctx, cur, userID, p.ID, strings.ToLower(in.KeyID), in.Model)
	if err != nil {
		return Draft{}, err
	}
	if ok, _ := draftLimiter.Allow(userID); !ok {
		return Draft{}, errDraftRate
	}
	ref := in.Ref
	if ref == "" {
		if ref = repo.DefaultBranch; ref == "" {
			return Draft{}, fieldError("ref", "The repo's default branch is not known yet; enter a branch.")
		}
	}

	ctx, cancel := context.WithTimeout(ctx, DraftTimeout)
	defer cancel()
	d, err := s.draft(ctx, cur.ID, userID, p.ID, repo.FullName, ref, k)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return Draft{}, errDraftSlow
	}
	return d, err
}

func (s *Service) draft(ctx context.Context, workspaceID, userID, projectID, repo, ref string, k draftKey) (Draft, error) {
	gh, err := s.ws.GitHub(ctx, workspaceID, userID)
	if err != nil {
		return Draft{}, fmt.Errorf("tasks: github client: %w", err)
	}
	commit, err := refCommit(ctx, gh, repo, ref)
	if err != nil {
		return Draft{}, err
	}
	prompt, err := draftRepoPrompt(ctx, gh, repo, ref, commit)
	if err != nil {
		return Draft{}, err
	}
	completer := s.agents[k.provider].(coding.Completer) // checked by draftKeyFor
	req := coding.CompleteRequest{Model: k.model, System: draftPrompt, Prompt: prompt, MaxTokens: DraftMaxOutput}
	var body string
	var parseErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt == 1 {
			req.Prompt = prompt + "\n\nYour previous answer was:\n\n" + body +
				"\n\nThe preview config check refused it:\n\n" + parseErr.Error() +
				"\n\nAnswer again with the corrected file only."
		}
		res, err := completer.Complete(ctx, k.value, req)
		switch {
		case errors.Is(err, coding.ErrKeyRefused):
			return Draft{}, fieldError("key_id", agentInfo[k.provider].company+" refused this key.")
		case err != nil && ctx.Err() != nil:
			return Draft{}, fmt.Errorf("tasks: draft: %w", ctx.Err())
		case err != nil:
			slog.Warn("tasks: draft model call", "provider", k.provider, "error", err)
			return Draft{}, errDraftProvider(k.provider)
		}
		// Recorded before the answer is used, also when it fails to parse.
		if err := s.recordDraftUsage(ctx, k, userID, res); err != nil {
			return Draft{}, err
		}
		body = stripFence(res.Text)
		if _, parseErr = previewconfig.Parse([]byte(body)); parseErr == nil {
			break
		}
	}
	if parseErr != nil {
		return Draft{}, draftError{status: http.StatusUnprocessableEntity, code: "draft_invalid",
			msg:    "The model's draft did not pass the preview config check. Try again, or another model.",
			detail: coding.Cut(parseErr.Error(), draftDetailMax)}
	}
	return s.storeDraft(ctx, userID, projectID, repo, ref, commit, body, k)
}

// recordDraftUsage adds one call to the key's usage, without a task. It
// runs even when ctx has expired, so a spent answer is always counted.
func (s *Service) recordDraftUsage(ctx context.Context, k draftKey, userID string, res coding.CompleteResult) error {
	model := res.Model
	if !coding.ValidModel(model) {
		model = k.model
	}
	if _, err := s.pool.Exec(context.WithoutCancel(ctx),
		`INSERT INTO agent_usage (key_id, task_id, user_id, model, day, requests, input_tokens, output_tokens)
		 VALUES ($1, NULL, $2, $3, (now() AT TIME ZONE 'UTC')::date, 1, $4, $5)
		 ON CONFLICT (key_id, task_id, user_id, model, day) DO UPDATE SET
		   requests = agent_usage.requests + 1,
		   input_tokens = agent_usage.input_tokens + EXCLUDED.input_tokens,
		   output_tokens = agent_usage.output_tokens + EXCLUDED.output_tokens`,
		k.id, userID, model, max(res.InputTokens, 0), max(res.OutputTokens, 0)); err != nil {
		return fmt.Errorf("tasks: draft usage: %w", err)
	}
	return nil
}

func (s *Service) storeDraft(ctx context.Context, userID, projectID, repo, ref, commit, body string, k draftKey) (Draft, error) {
	d := Draft{Repo: repo, Ref: ref, Commit: commit, Body: body, Agent: k.provider, Model: k.model}
	var login *string
	if err := s.pool.QueryRow(ctx,
		`INSERT INTO preview_config_drafts (project_id, repo, ref, commit_sha, body, agent, model, key_id, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (project_id, repo) DO UPDATE SET ref = EXCLUDED.ref, commit_sha = EXCLUDED.commit_sha,
		   body = EXCLUDED.body, agent = EXCLUDED.agent, model = EXCLUDED.model, key_id = EXCLUDED.key_id,
		   created_by = EXCLUDED.created_by, created_at = now()
		 RETURNING created_at, (SELECT login FROM users WHERE id = $9)`,
		projectID, repo, ref, commit, body, k.provider, k.model, k.id, userID).Scan(&d.CreatedAt, &login); err != nil {
		return Draft{}, fmt.Errorf("tasks: store draft: %w", err)
	}
	if login != nil {
		d.CreatedBy = &UserRef{Login: *login}
	}
	s.finishDraft(&d)
	return d, nil
}

// GetDraft returns the stored draft of a repo of a project; ErrNotFound
// when there is none or the project is not visible.
func (s *Service) GetDraft(ctx context.Context, cur workspaces.Current, userID, slug, repo string) (Draft, error) {
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, fmt.Errorf("tasks: project: %w", err)
	}
	var d Draft
	var login *string
	err = s.pool.QueryRow(ctx,
		`SELECT d.repo, d.ref, d.commit_sha, d.body, d.agent, d.model, u.login, d.created_at
		 FROM preview_config_drafts d LEFT JOIN users u ON u.id = d.created_by
		 WHERE d.project_id = $1 AND d.repo = $2`, p.ID, strings.ToLower(repo),
	).Scan(&d.Repo, &d.Ref, &d.Commit, &d.Body, &d.Agent, &d.Model, &login, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, fmt.Errorf("tasks: get draft: %w", err)
	}
	if login != nil {
		d.CreatedBy = &UserRef{Login: *login}
	}
	s.finishDraft(&d)
	return d, nil
}

// finishDraft fills Summary and NewFileURL from the stored fields.
func (s *Service) finishDraft(d *Draft) {
	c, err := previewconfig.Parse([]byte(d.Body))
	if err != nil {
		// Stored drafts passed Parse; a later, stricter parser may refuse one.
		c = &previewconfig.Config{}
	}
	d.Summary = draftSummary(c)
	d.NewFileURL = newFileURL(s.opts.GitHubWebURL, d.Repo, d.Ref, d.Body)
}

// draftSummary is the config in plain words; lists are never nil.
func draftSummary(c *previewconfig.Config) DraftSummary {
	out := DraftSummary{Services: []DraftService{}, Prepare: []string{}, Data: []string{}, Secrets: c.SecretNames(),
		// ponytail: previewconfig.Parse refuses `checks` until checks run, so there
		// is nothing to list yet; fill this when the parser accepts them.
		Checks: []string{}}
	for _, sv := range c.Services {
		out.Services = append(out.Services, DraftService{Name: sv.Name, Run: sv.Run, Port: sv.Port, Public: sv.Public})
	}
	if c.Prepare != nil {
		out.Prepare = append(out.Prepare, c.Prepare.Run...)
	}
	if pg := c.Data.Postgres; pg != nil {
		out.Data = append(out.Data, fmt.Sprintf("postgres %d", pg.Version))
	}
	if r := c.Data.Redis; r != nil {
		out.Data = append(out.Data, fmt.Sprintf("redis %d", r.Version))
	}
	if c.Data.MinIO != nil {
		out.Data = append(out.Data, "minio")
	}
	return out
}

// newFileURL is GitHub's "new file" page on ref with the draft filled in;
// "" without a web origin or when the URL would pass draftURLMax bytes.
func newFileURL(web, repo, ref, body string) string {
	if web == "" {
		return ""
	}
	segs := strings.Split(ref, "/")
	for i, sg := range segs {
		segs[i] = url.PathEscape(sg)
	}
	u := strings.TrimRight(web, "/") + "/" + repo + "/new/" + strings.Join(segs, "/") +
		"?filename=" + url.QueryEscape(previewconfig.Path) + "&value=" + url.QueryEscape(body)
	if len(u) > draftURLMax {
		return ""
	}
	return u
}

// stripFence removes one code fence around the whole answer, keeping a
// final newline.
func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if inner, ok := strings.CutSuffix(s, "```"); ok && strings.HasPrefix(s, "```") {
		if _, body, ok := strings.Cut(inner, "\n"); ok {
			s = strings.TrimSpace(body)
		}
	}
	return s + "\n"
}

// draftNames are the base names quoted at depth ≤ 2 (contracts m7 §3.3
// step 2), as path.Match patterns. An allow-list: .env and anything else
// never match.
var draftNames = []string{
	"README*", "package.json", "go.mod", "Makefile", "Procfile", "Dockerfile*", "docker-compose*.y*ml", "compose*.y*ml",
	".env.example", ".env.sample", "pyproject.toml", "requirements*.txt", "Gemfile", "Cargo.toml", "pom.xml",
	"build.gradle*", ".air.toml", "vite.config.*", "next.config.*", "manage.py",
}

// draftWanted reports whether a repo path is one the draft quotes.
func draftWanted(p string) bool {
	if p == previewconfig.Path {
		return true
	}
	if strings.Count(p, "/") > 2 {
		return false
	}
	base := path.Base(p)
	if base == ".env" {
		return false
	}
	if base == "schema.prisma" && path.Base(path.Dir(p)) == "prisma" {
		return true
	}
	for _, pat := range draftNames {
		if ok, _ := path.Match(pat, base); ok {
			return true
		}
	}
	return false
}

// draftFiles picks the files to quote: shallow first, within the byte caps.
func draftFiles(tree []github.TreeFile) []string {
	var picked []github.TreeFile
	for _, f := range tree {
		if draftWanted(f.Path) && f.Size <= draftFileMax {
			picked = append(picked, f)
		}
	}
	slices.SortStableFunc(picked, func(a, b github.TreeFile) int {
		if a.Path == previewconfig.Path || b.Path == previewconfig.Path {
			return boolCmp(b.Path == previewconfig.Path, a.Path == previewconfig.Path)
		}
		if da, db := strings.Count(a.Path, "/"), strings.Count(b.Path, "/"); da != db {
			return da - db
		}
		return strings.Compare(a.Path, b.Path)
	})
	var out []string
	var total int64
	for _, f := range picked {
		if len(out) == draftMaxQuoted {
			break
		}
		if total+f.Size > DraftMaxFiles {
			continue
		}
		total += f.Size
		out = append(out, f.Path)
	}
	return out
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// draftRepoPrompt is the user turn: the repo's paths and quoted files.
func draftRepoPrompt(ctx context.Context, gh *github.Client, repo, ref, commit string) (string, error) {
	tree, truncated, err := gh.Tree(ctx, repo, commit, DraftMaxTree)
	if err != nil {
		return "", fmt.Errorf("tasks: draft tree: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Write .shiplog/preview.yml for the repository %s at %s (commit %s).\n\nFiles in the repository", repo, ref, commit)
	if truncated {
		fmt.Fprintf(&b, " (the first %d)", len(tree))
	}
	b.WriteString(":\n\n")
	for _, f := range tree {
		b.WriteString(f.Path)
		b.WriteByte('\n')
	}
	for _, p := range draftFiles(tree) {
		body, err := gh.FileAt(ctx, repo, commit, p, draftFileMax)
		if errors.Is(err, github.ErrNotFound) || errors.Is(err, github.ErrTooLarge) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("tasks: draft file %s: %w", p, err)
		}
		fmt.Fprintf(&b, "\n----- %s -----\n%s\n", p, strings.ToValidUTF8(string(body), "\uFFFD"))
	}
	return b.String(), nil
}
