-- Milestone 2: Claude in the task. The only schema change of the milestone
-- (openspec/changes/m2/contracts.md).

-- Model API keys for coding agents. The value is encrypted (kit secrets.Vault,
-- base64) and never shown again; the runner gets it only into its memory and
-- hands the agent a per-turn pass instead (docs/tasks/security.md §5).
-- user_id NULL: a workspace key, managed by owners and admins and usable by
-- every member's tasks. Otherwise a personal key, managed and used only by
-- that person.
CREATE TABLE agent_keys (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE CASCADE,
    provider     TEXT NOT NULL CHECK (provider IN ('claude')),
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    value_enc    TEXT NOT NULL CHECK (length(value_enc) BETWEEN 1 AND 4096),
    last4        TEXT NOT NULL CHECK (length(last4) = 4),
    -- Bumped by replace and by every change of limits or projects, so the
    -- runner fetches the key again (runnerapi.AgentKeyRef.Version).
    version      BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    paused_at    TIMESTAMPTZ,
    -- Limits; NULL = none. Tokens are input plus output.
    max_task_tokens BIGINT CHECK (max_task_tokens > 0),
    max_day_tokens  BIGINT CHECK (max_day_tokens > 0),
    max_rpm         INT    CHECK (max_rpm BETWEEN 1 AND 10000),
    models       TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(models) <= 20), -- {} = any model
    project_ids  UUID[] CHECK (cardinality(project_ids) BETWEEN 1 AND 100),    -- NULL = every project
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (workspace_id, user_id, name)
);
CREATE INDEX agent_keys_workspace_idx ON agent_keys (workspace_id, created_at DESC, id DESC);

-- The coding agent of a task. agent = '' is a preview without an agent (1a);
-- the first message (or a create with a prompt) sets it.
ALTER TABLE tasks
    ADD COLUMN agent         TEXT NOT NULL DEFAULT '' CHECK (agent IN ('', 'claude')),
    -- SET NULL: deleting a key leaves its tasks needing a new one.
    ADD COLUMN agent_key_id  UUID REFERENCES agent_keys(id) ON DELETE SET NULL,
    ADD COLUMN agent_model   TEXT NOT NULL DEFAULT '' CHECK (agent_model ~ '^[A-Za-z0-9._\[\]-]{0,100}$'),
    -- Session id the CLI reported; the next turn continues it (--resume).
    ADD COLUMN agent_session TEXT NOT NULL DEFAULT '' CHECK (agent_session ~ '^[A-Za-z0-9_-]{0,100}$');
CREATE INDEX tasks_agent_key_idx ON tasks (agent_key_id) WHERE agent_key_id IS NOT NULL AND state <> 'closed';

-- What users asked the agent, one turn each, in order.
CREATE TABLE task_messages (
    id          BIGSERIAL PRIMARY KEY,
    task_id     UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id     UUID REFERENCES users(id) ON DELETE SET NULL,
    body        TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 32768),
    model       TEXT NOT NULL DEFAULT '' CHECK (model ~ '^[A-Za-z0-9._\[\]-]{0,100}$'),
    status      TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed', 'stopped')),
    -- Why it failed: '' (the agent's own error), 'limit' (a key limit) or
    -- 'key' (the key was paused, removed or refused).
    reason      TEXT NOT NULL DEFAULT '' CHECK (reason IN ('', 'limit', 'key')),
    detail      TEXT NOT NULL DEFAULT '' CHECK (length(detail) <= 2000),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at  TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX task_messages_task_idx ON task_messages (task_id, id);
CREATE INDEX task_messages_open_idx ON task_messages (task_id, id) WHERE status IN ('queued', 'running');
CREATE INDEX task_messages_updated_idx ON task_messages (task_id, updated_at);

-- The agent's output, as common events (coding.Event), kept as long as the
-- task. They can quote code, so they go when the task's workspace goes.
CREATE TABLE task_agent_events (
    id         BIGSERIAL PRIMARY KEY,
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL REFERENCES task_messages(id) ON DELETE CASCADE,
    -- Position in the turn, given by the runner; a repeated report is ignored.
    idx        INT NOT NULL CHECK (idx >= 0),
    at         TIMESTAMPTZ NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('started', 'message', 'thinking', 'tool_started', 'tool_finished',
                   'file_changed', 'turn_finished', 'error', 'raw')),
    body       JSONB NOT NULL CHECK (octet_length(body::text) <= 65536),
    UNIQUE (message_id, idx)
);
CREATE INDEX task_agent_events_task_idx ON task_agent_events (task_id, id);

-- Requests and tokens through the runner's gateway, per key, task, person,
-- model and UTC day. Written from runner usage reports; read for a key's
-- Usage and its limits.
CREATE TABLE agent_usage (
    id         BIGSERIAL PRIMARY KEY,
    key_id     UUID NOT NULL REFERENCES agent_keys(id) ON DELETE CASCADE,
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    model      TEXT NOT NULL CHECK (model ~ '^[A-Za-z0-9._\[\]-]{1,100}$'),
    day        DATE NOT NULL,
    requests   BIGINT NOT NULL DEFAULT 0 CHECK (requests >= 0),
    input_tokens  BIGINT NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens BIGINT NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    UNIQUE NULLS NOT DISTINCT (key_id, task_id, user_id, model, day)
);
CREATE INDEX agent_usage_key_idx ON agent_usage (key_id, day DESC, id DESC);
