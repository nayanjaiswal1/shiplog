-- Tasks: a live preview of a project's repo at one commit, run by a runner
-- in its own Kubernetes namespace. The API stores what the user wants
-- (desired); the runner reports what is (state) and makes the two match.

-- A runner is a program in a cluster that runs one workspace's tasks. It
-- calls out to the API with its own token; the API never calls it.
CREATE TABLE runners (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    -- Prefix of every namespace it makes: sl-<instance>-. Unique so two
    -- runners in one cluster never touch each other's namespaces.
    instance     TEXT NOT NULL UNIQUE CHECK (instance ~ '^[a-z0-9]{1,8}$'),
    token_hash   TEXT NOT NULL UNIQUE,
    -- Reported by the runner on each poll.
    preview_url  TEXT NOT NULL DEFAULT '',   -- template with {host}, e.g. https://{host}.preview.example.com
    max_tasks    INT NOT NULL DEFAULT 0 CHECK (max_tasks >= 0),
    version      TEXT NOT NULL DEFAULT '',
    last_seen_at TIMESTAMPTZ,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX runners_workspace_idx ON runners (workspace_id, created_at, id);

-- A .shiplog/preview.yml as found at a commit. Nothing runs until an owner
-- or admin approved that exact file (by hash) for the project.
CREATE TABLE preview_configs (
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    sha256      TEXT NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body        TEXT NOT NULL CHECK (length(body) <= 65536),
    seen_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    approved_by UUID REFERENCES users(id) ON DELETE SET NULL,
    approved_at TIMESTAMPTZ,
    PRIMARY KEY (project_id, sha256)
);

CREATE TABLE tasks (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    -- SET NULL: deleting a project must not drop the record of a namespace
    -- that still exists; the runner deletes it first.
    project_id    UUID REFERENCES projects(id) ON DELETE SET NULL,
    number        BIGINT NOT NULL,
    title         TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    created_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    repo          TEXT NOT NULL CHECK (repo = lower(repo)),
    ref           TEXT NOT NULL CHECK (length(ref) BETWEEN 1 AND 255),
    commit_sha    TEXT NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    desired       TEXT NOT NULL DEFAULT 'running' CHECK (desired IN ('running', 'deleted')),
    state         TEXT NOT NULL DEFAULT 'queued' CHECK (state IN
                    ('queued', 'preparing', 'needs_approval', 'starting', 'ready', 'failed', 'deleting', 'closed')),
    detail        TEXT NOT NULL DEFAULT '' CHECK (length(detail) <= 2000),
    runner_id     UUID REFERENCES runners(id) ON DELETE SET NULL,
    -- First DNS label of the preview link: <number>-<project slug>-<random>.
    preview_host  TEXT NOT NULL UNIQUE CHECK (preview_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    -- Signs preview tickets and derives per-task values; encrypted (kit secrets).
    preview_key_enc TEXT NOT NULL,
    config_sha256 TEXT NOT NULL DEFAULT '',
    -- Bumped whenever desired or the approval changes, so a waiting poll wakes.
    generation    BIGINT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at     TIMESTAMPTZ,
    UNIQUE (workspace_id, number)
);
CREATE INDEX tasks_workspace_idx ON tasks (workspace_id, created_at DESC, id DESC);
CREATE INDEX tasks_unclaimed_idx ON tasks (workspace_id, created_at) WHERE runner_id IS NULL AND state = 'queued';
CREATE INDEX tasks_runner_idx ON tasks (runner_id) WHERE state <> 'closed';

CREATE TABLE task_events (
    id      BIGSERIAL PRIMARY KEY,
    task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    level   TEXT NOT NULL CHECK (level IN ('info', 'warn', 'error')),
    message TEXT NOT NULL CHECK (length(message) <= 2000)
);
CREATE INDEX task_events_task_idx ON task_events (task_id, id);
