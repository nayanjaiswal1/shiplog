-- Milestone 5: GitHub PRs with preview links. The only schema change of
-- the milestone (openspec/changes/m5/contracts.md §2).

-- kind 'pr': the preview of a pull request opened elsewhere (design §12).
-- It has no agent and no creator, runs full stack, and its ref is
-- "pull/<number>", so it never shares the base branch's prepared archives
-- or receives prepare.secrets.
ALTER TABLE tasks
    DROP CONSTRAINT tasks_kind_check,
    ADD CONSTRAINT tasks_kind_check CHECK (kind IN ('task', 'backend', 'pr')),
    -- The task's branch on GitHub ("task/<number>-<slug>" unless the user
    -- chose another before the first push); '' until the first push request.
    -- Fixed once a push succeeded.
    ADD COLUMN branch TEXT NOT NULL DEFAULT '' CHECK (length(branch) <= 200),
    -- The pull request: opened by shiplog for a task (kind 'task'), or the
    -- one a kind 'pr' preview shows. The record stays after the PR closes.
    ADD COLUMN pr_number INT CHECK (pr_number > 0),
    ADD COLUMN pr_url TEXT NOT NULL DEFAULT '' CHECK (length(pr_url) <= 500),
    ADD COLUMN pr_state TEXT NOT NULL DEFAULT '' CHECK (pr_state IN ('', 'open', 'closed', 'merged')),
    -- Head commit GitHub last reported; a fork PR runs commit_sha until an
    -- admin approves this one.
    ADD COLUMN pr_head_sha TEXT NOT NULL DEFAULT '' CHECK (pr_head_sha ~ '^([0-9a-f]{40})?$'),
    ADD COLUMN pr_fork BOOLEAN NOT NULL DEFAULT false,
    -- Fork PRs: the last head an admin approved. The task is claimed and
    -- updated only to an approved commit, and never gets project secrets.
    ADD COLUMN pr_approved_sha TEXT NOT NULL DEFAULT '' CHECK (pr_approved_sha ~ '^([0-9a-f]{40})?$'),
    ADD COLUMN pr_approved_by UUID REFERENCES users(id) ON DELETE SET NULL,
    -- The one preview comment, edited in place; NULL until written.
    ADD COLUMN pr_comment_id BIGINT CHECK (pr_comment_id > 0),
    -- The agent's workspace, as the runner reports it after each turn:
    -- its local HEAD, and the files changed since the base commit (paths
    -- and line counts only, never content).
    ADD COLUMN work_head TEXT NOT NULL DEFAULT '' CHECK (work_head ~ '^([0-9a-f]{40})?$'),
    ADD COLUMN changes JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(changes) = 'array' AND octet_length(changes::text) <= 262144),
    ADD COLUMN changes_truncated BOOLEAN NOT NULL DEFAULT false,
    -- What the last successful push sent: the local HEAD it came from and
    -- the commit now at refs/heads/<branch>. work_head <> pushed_work_head
    -- with changes means unpushed work.
    ADD COLUMN pushed_work_head TEXT NOT NULL DEFAULT '' CHECK (pushed_work_head ~ '^([0-9a-f]{40})?$'),
    ADD COLUMN pushed_sha TEXT NOT NULL DEFAULT '' CHECK (pushed_sha ~ '^([0-9a-f]{40})?$'),
    ADD CONSTRAINT tasks_pr_kind_check CHECK (kind <> 'pr'
        OR (pr_number IS NOT NULL AND agent = '' AND created_by IS NULL AND type = 'full'));

-- One running preview per PR of a project repo.
CREATE UNIQUE INDEX tasks_pr_preview_idx ON tasks (project_id, repo, pr_number)
    WHERE kind = 'pr' AND desired = 'running';
-- A PR belongs to at most one task of a workspace, for ever.
CREATE UNIQUE INDEX tasks_task_pr_idx ON tasks (workspace_id, repo, pr_number)
    WHERE kind = 'task' AND pr_number IS NOT NULL;
-- An open task's branch is its own within the workspace.
CREATE UNIQUE INDEX tasks_branch_idx ON tasks (workspace_id, repo, branch)
    WHERE branch <> '' AND state <> 'closed';
-- Webhooks and the one-minute check find tasks by PR.
CREATE INDEX tasks_pr_idx ON tasks (repo, pr_number) WHERE pr_number IS NOT NULL;

-- Whether PRs opened on the project's repos get a preview (spec §6.5).
-- Changed by owners and admins.
ALTER TABLE projects
    ADD COLUMN pr_previews BOOLEAN NOT NULL DEFAULT false;

-- Push requests (design §11). The API queues one; the runner bundles the
-- workspace, pushes it from a clean Job with a short-lived single-repo
-- token and reports. At most one is queued or running per task.
CREATE TABLE task_pushes (
    id           BIGSERIAL PRIMARY KEY,
    task_id      UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    requested_by UUID REFERENCES users(id) ON DELETE SET NULL,
    status       TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed')),
    branch       TEXT NOT NULL CHECK (length(branch) BETWEEN 1 AND 200),
    -- Open a PR after the push, unless the task already has one.
    open_pr      BOOLEAN NOT NULL DEFAULT false,
    pr_title     TEXT NOT NULL DEFAULT '' CHECK (length(pr_title) <= 256),
    pr_body      TEXT NOT NULL DEFAULT '' CHECK (length(pr_body) <= 65536),
    pr_draft     BOOLEAN NOT NULL DEFAULT false,
    -- With failed: runnerapi.Push* reasons, or 'pr' when the push worked
    -- and opening the PR did not.
    reason       TEXT NOT NULL DEFAULT '' CHECK (reason IN ('', 'rejected', 'permission', 'workflow', 'empty', 'error', 'pr')),
    detail       TEXT NOT NULL DEFAULT '' CHECK (length(detail) <= 2000),
    head_sha     TEXT NOT NULL DEFAULT '' CHECK (head_sha ~ '^([0-9a-f]{40})?$'),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (open_pr OR (pr_title = '' AND pr_body = '' AND NOT pr_draft)),
    CHECK (NOT open_pr OR length(pr_title) >= 1)
);
CREATE UNIQUE INDEX task_pushes_active_idx ON task_pushes (task_id) WHERE status IN ('queued', 'running');
CREATE INDEX task_pushes_task_idx ON task_pushes (task_id, id DESC);
