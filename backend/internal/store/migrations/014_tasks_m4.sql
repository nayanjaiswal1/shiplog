-- Milestone 4: templates, settings, compare, many machines. The only
-- schema change of the milestone (openspec/changes/m4/contracts.md).

-- Saved task settings (spec §8). settings is a plan.Partial layer: a field
-- left out means "no opinion". project_id NULL: a workspace template, edited
-- by owners and admins; otherwise a project template, edited by its creator
-- or an owner or admin. One default per project, applied before the chosen
-- template. Never holds secrets: env values are visible to every member.
CREATE TABLE task_templates (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID REFERENCES projects(id) ON DELETE CASCADE,
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    description  TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    settings     JSONB NOT NULL DEFAULT '{}'
        CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 65536),
    is_default   BOOLEAN NOT NULL DEFAULT false,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (NOT is_default OR project_id IS NOT NULL),
    UNIQUE NULLS NOT DISTINCT (workspace_id, project_id, name)
);
CREATE UNIQUE INDEX task_templates_default_idx ON task_templates (project_id) WHERE is_default;
CREATE INDEX task_templates_workspace_idx ON task_templates (workspace_id, updated_at DESC, id DESC);

-- The template a task was started from, for its details and Duplicate.
-- The task keeps its final settings; editing or deleting the template
-- never changes it. template_name is kept for built-in templates (no row)
-- and after the row is gone.
ALTER TABLE tasks
    ADD COLUMN template_id   UUID REFERENCES task_templates(id) ON DELETE SET NULL,
    ADD COLUMN template_name TEXT NOT NULL DEFAULT '' CHECK (length(template_name) <= 100);

-- Many machines (design §16.2). workspace_id NULL: an install runner,
-- created by an install admin (SHIPLOG_INSTALL_ADMINS) and shared by every
-- workspace that uses install runners. labels: set in the dashboard; a task
-- goes only to a runner with all of its settings.labels. accepting false:
-- the runner keeps its tasks but claims no new one (draining a machine).
ALTER TABLE runners
    ALTER COLUMN workspace_id DROP NOT NULL,
    ADD COLUMN labels    TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(labels) <= 10),
    ADD COLUMN accepting BOOLEAN NOT NULL DEFAULT true;
CREATE INDEX runners_install_idx ON runners (created_at, id) WHERE workspace_id IS NULL;

-- Whether install runners may take this workspace's tasks. Read and written
-- only by the tasks package (GET/PUT /api/task-limits).
ALTER TABLE workspaces
    ADD COLUMN install_runners BOOLEAN NOT NULL DEFAULT true;
