-- Milestone 3: many tasks and data choices. The only schema change of the
-- milestone (openspec/changes/m3/contracts.md).

-- Final settings (runnerapi.Settings) and their sources (plan.Sources).
-- The default (built-in settings with the install defaults of 4 GiB and
-- 10 GiB) fills rows from before this migration; the API always writes the
-- merged settings of a new task.
ALTER TABLE tasks
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'task' CHECK (kind IN ('task', 'backend')),
    ADD COLUMN settings JSONB NOT NULL
        DEFAULT '{"type":"full","data":{"postgres":"auto","redis":"auto","minio":"auto"},"env":{},"memory_mib":4096,"disk_mib":10240}'
        CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 65536),
    ADD COLUMN sources JSONB NOT NULL DEFAULT '{}'
        CHECK (jsonb_typeof(sources) = 'object' AND octet_length(sources::text) <= 16384),
    -- Derived from settings so filters and the claim query need no JSON.
    ADD COLUMN type TEXT NOT NULL GENERATED ALWAYS AS (settings->>'type') STORED,
    ADD COLUMN memory_mib INT NOT NULL GENERATED ALWAYS AS ((settings->>'memory_mib')::int) STORED,
    -- The data plan the runner made (runnerapi.Choice list); [] until then.
    ADD COLUMN choices JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(choices) = 'array' AND octet_length(choices::text) <= 16384),
    -- Last measured size of the task's code volume.
    ADD COLUMN disk_used_mib INT NOT NULL DEFAULT 0 CHECK (disk_used_mib >= 0),
    -- A UI-only task's shared backend (a kind 'backend' task). SET NULL keeps
    -- the record if the backend row ever goes first.
    ADD COLUMN backend_task_id UUID REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks
    ADD CONSTRAINT tasks_type_check CHECK (type IN ('full', 'ui')),
    ADD CONSTRAINT tasks_memory_check CHECK (memory_mib BETWEEN 256 AND 16777216),
    -- A shared backend belongs to no person and uses no other backend; it
    -- runs the base branch, full stack minus the UI services.
    ADD CONSTRAINT tasks_backend_check CHECK (kind = 'task'
        OR (created_by IS NULL AND backend_task_id IS NULL AND type = 'full')),
    ADD CONSTRAINT tasks_ui_backend_check CHECK (type = 'ui' OR backend_task_id IS NULL);
-- One running shared backend per project repo.
CREATE UNIQUE INDEX tasks_project_backend_idx ON tasks (project_id, repo) WHERE kind = 'backend' AND desired = 'running';
-- The open UI-only tasks of a backend.
CREATE INDEX tasks_backend_users_idx ON tasks (backend_task_id) WHERE backend_task_id IS NOT NULL AND state <> 'closed';
-- Fair claim (design §16.1): memory in use per workspace and person.
CREATE INDEX tasks_claimed_idx ON tasks (workspace_id, created_by) INCLUDE (memory_mib)
    WHERE runner_id IS NOT NULL AND state <> 'closed';

-- The cleanup ledger (design §13): one row per thing the runner makes for
-- a task, recorded before it is made. A task is closed only when every row
-- is deleted; rows stay as the record of what existed.
CREATE TABLE task_resources (
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('namespace', 'database', 'bucket', 'login')),
    name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    state      TEXT NOT NULL CHECK (state IN ('creating', 'created', 'deleting', 'deleted')),
    shared     BOOLEAN NOT NULL DEFAULT false,
    attempts   INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error TEXT NOT NULL DEFAULT '' CHECK (length(last_error) <= 2000),
    -- The runner's time of the entry; an older report never overwrites.
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (task_id, kind, name)
);

-- Limits of how many tasks run and how much memory they hold (design
-- §16.1). user_id NULL: the workspace row, whose max_running and
-- max_memory_mib bound the whole workspace and whose max_queued is the
-- default for each person. A person's row bounds that person (its
-- max_queued replaces the default). NULL column: no limit at that level
-- (max_queued then falls back to the install's SHIPLOG_TASK_MAX_QUEUED).
CREATE TABLE task_limits (
    workspace_id   UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id        UUID REFERENCES users(id) ON DELETE CASCADE,
    max_running    INT CHECK (max_running BETWEEN 0 AND 1000),
    max_memory_mib INT CHECK (max_memory_mib BETWEEN 0 AND 16777216),
    max_queued     INT CHECK (max_queued BETWEEN 0 AND 1000),
    updated_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (workspace_id, user_id)
);

-- What a runner reports on each poll (runnerapi.PollRequest).
ALTER TABLE runners
    ADD COLUMN max_memory_mib  INT NOT NULL DEFAULT 0 CHECK (max_memory_mib >= 0),
    ADD COLUMN task_memory_mib INT NOT NULL DEFAULT 0 CHECK (task_memory_mib >= 0),
    ADD COLUMN servers   JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(servers) = 'object' AND octet_length(servers::text) <= 16384),
    ADD COLUMN leftovers JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(leftovers) = 'array' AND octet_length(leftovers::text) <= 65536);
