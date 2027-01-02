-- Milestone 7: one-command install. The only schema change of the
-- milestone (openspec/changes/m7/contracts.md §2).

-- The GitHub App made by the first-run setup page through GitHub's app
-- manifest flow. One row at most; written once, by the setup callback, and
-- read at start when the SHIPLOG_GITHUB_* environment does not configure
-- GitHub. Secrets are encrypted with the install's vault (kit secrets,
-- base64), like agent keys; they are never sent to the browser.
CREATE TABLE install_github_app (
    id                 BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
    app_id             BIGINT NOT NULL CHECK (app_id > 0),
    slug               TEXT NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,99}$'),
    html_url           TEXT NOT NULL CHECK (html_url ~ '^https://' AND length(html_url) <= 300),
    -- The account that owns the App; owner_type 'User' makes owner_id an
    -- install admin (contracts §3.4).
    owner_login        TEXT NOT NULL CHECK (length(owner_login) BETWEEN 1 AND 100),
    owner_id           BIGINT NOT NULL CHECK (owner_id > 0),
    owner_type         TEXT NOT NULL CHECK (owner_type IN ('User', 'Organization')),
    client_id          TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 100),
    client_secret_enc  TEXT NOT NULL CHECK (length(client_secret_enc) BETWEEN 1 AND 4096),
    private_key_enc    TEXT NOT NULL CHECK (length(private_key_enc) BETWEEN 1 AND 16384),
    webhook_secret_enc TEXT NOT NULL CHECK (length(webhook_secret_enc) BETWEEN 1 AND 4096),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The last config "Draft it for me" wrote for a repo of a project (one per
-- project and repo; a new draft replaces it). Only a draft that passed the
-- preview config check is stored. Nothing runs from it: the user commits it
-- to the repo, and the runner's approval flow takes over from there.
CREATE TABLE preview_config_drafts (
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repo        TEXT NOT NULL CHECK (repo ~ '^[a-z0-9._-]+/[a-z0-9._-]+$'),
    ref         TEXT NOT NULL CHECK (length(ref) BETWEEN 1 AND 255),
    commit_sha  TEXT NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    body        TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 65536),
    agent       TEXT NOT NULL CHECK (agent IN ('claude', 'codex')),
    model       TEXT NOT NULL CHECK (model ~ '^[A-Za-z0-9._\[\]-]{1,100}$'),
    -- SET NULL: the draft stays readable after its key is deleted.
    key_id      UUID REFERENCES agent_keys(id) ON DELETE SET NULL,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, repo)
);

-- A draft's model call is counted on its key without a task: task_id NULL
-- is "Config draft" in the key's Usage, and counts toward the key's day
-- limit (not its per-task limit). The unique key already treats NULLs as
-- equal (NULLS NOT DISTINCT), so a person's drafts add up per model and day.
ALTER TABLE agent_usage ALTER COLUMN task_id DROP NOT NULL;

-- The runner's first-run checks (runnerapi.Checks), replaced on every poll.
-- '{}' until a runner of milestone 7 or later polls.
ALTER TABLE runners
    ADD COLUMN checks JSONB NOT NULL DEFAULT '{}'
        CHECK (jsonb_typeof(checks) = 'object' AND octet_length(checks::text) <= 8192);
