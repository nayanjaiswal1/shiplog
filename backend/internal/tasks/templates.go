package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Task templates (contracts m4 §3): saved settings layers. A workspace
// template (no project) is edited by owners and admins; a project template
// by its creator or an owner or admin. One template per project may be its
// default, applied before the chosen template.

// ErrTemplateExists means a template of that name exists in the same place.
var ErrTemplateExists = errors.New("tasks: template exists")

// errNoTemplate: the chosen template is unknown, invisible or another
// project's.
var errNoTemplate = fieldError("template", "No such template for this project.")

// Template is a task template as the dashboard shows it.
type Template struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Project     *ProjectRef  `json:"project"`
	Settings    plan.Partial `json:"settings"`
	IsDefault   bool         `json:"is_default"`
	Builtin     bool         `json:"builtin"`
	CreatedBy   *UserRef     `json:"created_by"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
	CanEdit     bool         `json:"can_edit"`
}

// TemplateRef names the template a task was made from; ID is
// "builtin:<slug>" for a built-in and "" for a deleted template.
type TemplateRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// builtinPrefix starts the id of a built-in template.
const builtinPrefix = "builtin:"

func strPtr(s string) *string { return &s }

// builtinTemplates are fixed in code (contracts m4 §3.3).
//
// ponytail: "Backend change" (needs the backend-only type) and "Try two
// agents" (needs a second agent) come with milestone 6.
var builtinTemplates = []Template{
	{ID: builtinPrefix + "ui-change", Name: "UI change", Description: "Only the frontend; the backend is shared.", Builtin: true,
		Settings: plan.Partial{Type: strPtr(runnerapi.TypeUI), Rules: []string{"Reuse existing components. Check the change at 375px wide and in dark mode."}}},
	{ID: builtinPrefix + "bug-fix", Name: "Bug fix", Description: "Full stack, test first.", Builtin: true,
		Settings: plan.Partial{Type: strPtr(runnerapi.TypeFull), Rules: []string{"Write a failing test first, then fix the cause."}}},
	{ID: builtinPrefix + "new-feature", Name: "New feature", Description: "Full stack, plan first.", Builtin: true,
		Settings: plan.Partial{Type: strPtr(runnerapi.TypeFull), Rules: []string{"Propose a short plan and wait for my answer before writing code."}}},
}

// builtinByName finds a built-in by name, case ignored. Other templates
// may not use these names, so a task's template_name with no template_id
// names a built-in or a deleted template unambiguously.
func builtinByName(name string) (Template, bool) {
	for _, t := range builtinTemplates {
		if strings.EqualFold(t.Name, name) {
			return t, true
		}
	}
	return Template{}, false
}

func builtinTemplate(id string) (Template, bool) {
	for _, t := range builtinTemplates {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

const templateCols = `tt.id::text, tt.name, tt.description, p.slug, p.name, tt.settings, tt.is_default,
	u.login, tt.created_by::text, tt.created_at, tt.updated_at`

const templateFrom = `FROM task_templates tt
	LEFT JOIN projects p ON p.id = tt.project_id
	LEFT JOIN users u ON u.id = tt.created_by`

// visibleTemplate is "member $2 of workspace $1 may see template tt": a
// workspace template, or one of a project they can see.
const visibleTemplate = `tt.workspace_id = $1 AND (tt.project_id IS NULL OR (p.id IS NOT NULL AND ` + projects.Visible + `))`

// canEditTemplate: workspace templates by owners and admins; project
// templates also by their creator.
func canEditTemplate(cur workspaces.Current, userID string, hasProject bool, createdBy *string) bool {
	return cur.CanManage() || (hasProject && createdBy != nil && *createdBy == userID)
}

func scanTemplate(row pgx.Row, cur workspaces.Current, userID string) (Template, error) {
	var t Template
	var slug, name, login, createdBy *string
	if err := row.Scan(&t.ID, &t.Name, &t.Description, &slug, &name, &t.Settings, &t.IsDefault,
		&login, &createdBy, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return t, err
	}
	if slug != nil {
		t.Project = &ProjectRef{Slug: *slug, Name: *name}
	}
	if login != nil {
		t.CreatedBy = &UserRef{Login: *login}
	}
	t.CanEdit = canEditTemplate(cur, userID, t.Project != nil, createdBy)
	return t, nil
}

// ListTemplates returns one page of the templates the caller can see,
// newest change first: workspace templates and those of every visible
// project, or with a project slug only that project's.
func (s *Service) ListTemplates(ctx context.Context, cur workspaces.Current, userID, project string, p pagination.Params) (pagination.Page[Template], error) {
	p.Limit = min(p.Limit, PageSize)
	where := visibleTemplate
	args := []any{cur.ID, userID}
	if project != "" {
		pr, err := s.projects.Get(ctx, cur.ID, userID, project)
		if errors.Is(err, projects.ErrNotFound) {
			return pagination.Page[Template]{}, ErrNoProject
		}
		if err != nil {
			return pagination.Page[Template]{}, fmt.Errorf("tasks: project: %w", err)
		}
		where += ` AND (tt.project_id IS NULL OR tt.project_id = $3)`
		args = append(args, pr.ID)
	}
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Template]{
		Select:  `SELECT ` + templateCols + ` ` + templateFrom + ` WHERE ` + where,
		Args:    args,
		TimeCol: "tt.updated_at", IDCol: "tt.id",
		Scan: func(r pgx.Rows) (Template, error) { return scanTemplate(r, cur, userID) },
		Key:  func(t Template) (time.Time, string) { return t.UpdatedAt, t.ID },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: list templates: %w", err)
	}
	if page.Items == nil {
		page.Items = []Template{}
	}
	return page, nil
}

// GetTemplate returns a template the caller can see.
func (s *Service) GetTemplate(ctx context.Context, cur workspaces.Current, userID, id string) (Template, error) {
	t, err := scanTemplate(s.pool.QueryRow(ctx,
		`SELECT `+templateCols+` `+templateFrom+` WHERE `+visibleTemplate+` AND tt.id = $3`, cur.ID, userID, id), cur, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("tasks: get template: %w", err)
	}
	return t, nil
}

// TemplateInput is a validated POST /api/task-templates body.
type TemplateInput struct {
	Name, Description string
	Project           string // slug; "" = a workspace template
	Settings          plan.Partial
	IsDefault         bool
}

// checkLayer refuses a layer plan.Merge would refuse, so a template never
// fails every task started from it.
func (s *Service) checkLayer(p plan.Partial) error {
	_, _, err := plan.Merge(s.opts.Instance, plan.Layer{Source: plan.SourceTemplate, Partial: p})
	return err
}

var errDefaultNeedsProject = fieldError("is_default", "Only a project's template can be its default.")

// CreateTemplate saves a template and returns it.
func (s *Service) CreateTemplate(ctx context.Context, cur workspaces.Current, userID string, in TemplateInput) (Template, error) {
	var projectID *string
	if in.Project == "" {
		if !cur.CanManage() {
			return Template{}, ErrForbidden
		}
		if in.IsDefault {
			return Template{}, errDefaultNeedsProject
		}
	} else {
		p, err := s.projects.Get(ctx, cur.ID, userID, in.Project)
		if errors.Is(err, projects.ErrNotFound) {
			return Template{}, ErrNoProject
		}
		if err != nil {
			return Template{}, fmt.Errorf("tasks: project: %w", err)
		}
		projectID = &p.ID
	}
	if in.IsDefault && !cur.CanManage() {
		return Template{}, ErrForbidden
	}
	if err := s.checkLayer(in.Settings); err != nil {
		return Template{}, err
	}
	settings, err := json.Marshal(in.Settings)
	if err != nil {
		return Template{}, fmt.Errorf("tasks: encode template settings: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Template{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if in.IsDefault {
		if err := clearDefault(ctx, tx, *projectID, ""); err != nil {
			return Template{}, err
		}
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO task_templates (workspace_id, project_id, name, description, settings, is_default, created_by)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7) RETURNING id::text`,
		cur.ID, projectID, in.Name, in.Description, string(settings), in.IsDefault, userID).Scan(&id)
	if db.IsUniqueViolation(err) {
		return Template{}, ErrTemplateExists
	}
	if err != nil {
		return Template{}, fmt.Errorf("tasks: create template: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Template{}, fmt.Errorf("tasks: commit template: %w", err)
	}
	return s.GetTemplate(ctx, cur, userID, id)
}

// clearDefault locks the project row (so two transactions making defaults
// take turns) and clears its default other than keep. The project row is
// always locked before any template row.
func clearDefault(ctx context.Context, tx pgx.Tx, projectID, keep string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id = $1 FOR UPDATE`, projectID); err != nil {
		return fmt.Errorf("tasks: lock project: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE task_templates SET is_default = false, updated_at = now()
		 WHERE project_id = $1 AND is_default AND id::text <> $2`, projectID, keep); err != nil {
		return fmt.Errorf("tasks: clear default: %w", err)
	}
	return nil
}

// TemplatePatch is a validated PATCH body; nil fields stay.
type TemplatePatch struct {
	Name, Description *string
	Settings          *plan.Partial // replaces the whole layer
	IsDefault         *bool
}

// UpdateTemplate changes a template and returns it. The project never
// changes.
func (s *Service) UpdateTemplate(ctx context.Context, cur workspaces.Current, userID, id string, in TemplatePatch) (Template, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Template{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	var projectID, createdBy *string
	err = tx.QueryRow(ctx,
		`SELECT tt.project_id::text, tt.created_by::text `+templateFrom+` WHERE `+visibleTemplate+` AND tt.id = $3`,
		cur.ID, userID, id).Scan(&projectID, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, fmt.Errorf("tasks: load template: %w", err)
	}
	if (in.Name != nil || in.Description != nil || in.Settings != nil) && !canEditTemplate(cur, userID, projectID != nil, createdBy) {
		return Template{}, ErrForbidden
	}
	if in.IsDefault != nil {
		if !cur.CanManage() {
			return Template{}, ErrForbidden
		}
		if *in.IsDefault && projectID == nil {
			return Template{}, errDefaultNeedsProject
		}
	}
	var settings *string
	if in.Settings != nil {
		if err := s.checkLayer(*in.Settings); err != nil {
			return Template{}, err
		}
		b, err := json.Marshal(*in.Settings)
		if err != nil {
			return Template{}, fmt.Errorf("tasks: encode template settings: %w", err)
		}
		settings = strPtr(string(b))
	}
	if in.IsDefault != nil && *in.IsDefault {
		if err := clearDefault(ctx, tx, *projectID, id); err != nil {
			return Template{}, err
		}
	}
	_, err = tx.Exec(ctx,
		`UPDATE task_templates SET name = COALESCE($2, name), description = COALESCE($3, description),
		        settings = COALESCE($4::jsonb, settings), is_default = COALESCE($5, is_default), updated_at = now()
		 WHERE id = $1`, id, in.Name, in.Description, settings, in.IsDefault)
	if db.IsUniqueViolation(err) {
		return Template{}, ErrTemplateExists
	}
	if err != nil {
		return Template{}, fmt.Errorf("tasks: update template: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Template{}, fmt.Errorf("tasks: commit template: %w", err)
	}
	return s.GetTemplate(ctx, cur, userID, id)
}

// DeleteTemplate removes a template; tasks made from it keep its name.
func (s *Service) DeleteTemplate(ctx context.Context, cur workspaces.Current, userID, id string) error {
	t, err := s.GetTemplate(ctx, cur, userID, id)
	if err != nil {
		return err
	}
	if !t.CanEdit {
		return ErrForbidden
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM task_templates WHERE id = $1 AND workspace_id = $2`, id, cur.ID); err != nil {
		return fmt.Errorf("tasks: delete template: %w", err)
	}
	return nil
}

// templateLayers returns the layers a task of the project gets before its
// own: the project's default (SourceProject) unless it is the chosen one,
// then the chosen template (SourceTemplate). chosen is nil without a
// choice; def is the project's default when it applies as its own layer,
// nil when the project has none or it is the chosen one.
func (s *Service) templateLayers(ctx context.Context, workspaceID, projectID, choice string) (layers []plan.Layer, chosen, def *TemplateRef, err error) {
	var d TemplateRef
	var dp plan.Partial
	err = s.pool.QueryRow(ctx,
		`SELECT id::text, name, settings FROM task_templates WHERE workspace_id = $1 AND project_id = $2 AND is_default`,
		workspaceID, projectID).Scan(&d.ID, &d.Name, &dp)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, nil, nil, fmt.Errorf("tasks: project default template: %w", err)
	default:
		def = &d
	}
	var c TemplateRef
	var cp plan.Partial
	switch {
	case choice == "":
	case strings.HasPrefix(choice, builtinPrefix):
		b, ok := builtinTemplate(choice)
		if !ok {
			return nil, nil, nil, errNoTemplate
		}
		c, cp = TemplateRef{ID: b.ID, Name: b.Name}, b.Settings
		chosen = &c
	case users.ValidUUID(choice):
		err := s.pool.QueryRow(ctx,
			`SELECT id::text, name, settings FROM task_templates
			 WHERE workspace_id = $1 AND id = $2 AND (project_id IS NULL OR project_id = $3)`,
			workspaceID, strings.ToLower(choice), projectID).Scan(&c.ID, &c.Name, &cp)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, nil, errNoTemplate
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("tasks: load template: %w", err)
		}
		chosen = &c
	default:
		return nil, nil, nil, errNoTemplate
	}
	if def != nil && chosen != nil && chosen.ID == def.ID {
		def = nil // applied once, as the chosen template
	}
	if def != nil {
		layers = append(layers, plan.Layer{Source: plan.SourceProject, Partial: dp})
	}
	if chosen != nil {
		layers = append(layers, plan.Layer{Source: plan.SourceTemplate, Partial: cp})
	}
	return layers, chosen, def, nil
}

// HTTP handlers of /api/task-templates.

func (s *Service) templateRoutes(r chi.Router) {
	r.Get("/", s.handleListTemplates)
	r.Post("/", s.handleCreateTemplate)
	r.Patch("/{id}", s.handleUpdateTemplate)
	r.Delete("/{id}", s.handleDeleteTemplate)
}

func (s *Service) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	project := r.URL.Query().Get("project")
	if project != "" && !manifest.ValidSlug(project) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"project": "No such project."})
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	page, err := s.ListTemplates(r.Context(), cur, uid(r), project, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor, "builtin": builtinTemplates})
}

// templateTextProblems checks a name and a description.
func templateTextProblems(name, description *string, fields map[string]string) {
	if name != nil {
		*name = strings.TrimSpace(*name)
		if *name == "" || utf8.RuneCountInString(*name) > 100 || !utf8.ValidString(*name) || strings.ContainsRune(*name, 0) {
			fields["name"] = "Name is required (max 100 characters)."
		} else if _, ok := builtinByName(*name); ok {
			fields["name"] = "A built-in template has this name."
		}
	}
	if description != nil {
		*description = strings.TrimSpace(*description)
		if utf8.RuneCountInString(*description) > 500 || !utf8.ValidString(*description) || strings.ContainsRune(*description, 0) {
			fields["description"] = "Use at most 500 characters."
		}
	}
}

// parseTemplateSettings reads a settings layer into fields on failure.
func parseTemplateSettings(raw json.RawMessage, fields map[string]string) plan.Partial {
	p, err := plan.ParseLayer(raw)
	var fe *plan.FieldError
	if errors.As(err, &fe) {
		fields[fe.Field] = fe.Message
	}
	return p
}

func (s *Service) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Project     string          `json:"project"`
		Settings    json.RawMessage `json:"settings"`
		IsDefault   bool            `json:"is_default"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	fields := map[string]string{}
	templateTextProblems(&req.Name, &req.Description, fields)
	in := TemplateInput{Name: req.Name, Description: req.Description, Project: strings.TrimSpace(req.Project), IsDefault: req.IsDefault,
		Settings: parseTemplateSettings(req.Settings, fields)}
	if in.Project != "" && !manifest.ValidSlug(in.Project) {
		fields["project"] = "No such project."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	t, err := s.CreateTemplate(r.Context(), cur, uid(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, t)
}

func (s *Service) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		Settings    json.RawMessage `json:"settings"`
		IsDefault   *bool           `json:"is_default"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	fields := map[string]string{}
	templateTextProblems(req.Name, req.Description, fields)
	in := TemplatePatch{Name: req.Name, Description: req.Description, IsDefault: req.IsDefault}
	if req.Settings != nil {
		p := parseTemplateSettings(req.Settings, fields)
		in.Settings = &p
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	t, err := s.UpdateTemplate(r.Context(), cur, uid(r), id, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, t)
}

func (s *Service) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.DeleteTemplate(r.Context(), cur, uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
