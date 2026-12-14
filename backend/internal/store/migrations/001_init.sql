CREATE TABLE users (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    github_id        BIGINT NOT NULL UNIQUE,
    login            TEXT NOT NULL,
    name             TEXT NOT NULL DEFAULT '',
    avatar_url       TEXT NOT NULL DEFAULT '',
    -- AES-256-GCM sealed GitHub access token (pkg/secrets); never logged or returned.
    github_token_enc BYTEA NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE refresh_tokens (
    id         BIGSERIAL PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    family_id  UUID NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    rotated_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX refresh_tokens_family_idx ON refresh_tokens (family_id) WHERE revoked_at IS NULL;
CREATE INDEX refresh_tokens_user_idx ON refresh_tokens (user_id);

CREATE TABLE oauth_exchanges (
    token_hash  TEXT PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    nonce_hash  TEXT NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE mcp_tokens (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX mcp_tokens_user_idx ON mcp_tokens (user_id, created_at DESC);

CREATE TABLE projects (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    slug       TEXT NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    -- manifest.Settings: components and classification overrides.
    settings   JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, slug)
);

CREATE TABLE repos (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    full_name      TEXT NOT NULL,
    default_branch TEXT NOT NULL DEFAULT '',
    synced_at      TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX repos_project_name_idx ON repos (project_id, lower(full_name));

CREATE TABLE sync_runs (
    id          BIGSERIAL PRIMARY KEY,
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    started_by  UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status      TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    error       TEXT NOT NULL DEFAULT '',
    stats       JSONB NOT NULL DEFAULT '{}',
    started_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);
-- One sync per project at a time.
CREATE UNIQUE INDEX sync_runs_one_running_idx ON sync_runs (project_id) WHERE status = 'running';
CREATE INDEX sync_runs_project_idx ON sync_runs (project_id, id DESC);

-- Incremental-sync bookmarks per repo and resource (pulls, issues, ...).
CREATE TABLE sync_cursors (
    repo_id  UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    resource TEXT NOT NULL,
    etag     TEXT NOT NULL DEFAULT '',
    since    TIMESTAMPTZ,
    PRIMARY KEY (repo_id, resource)
);

CREATE TABLE pull_requests (
    repo_id      UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    number       INT NOT NULL,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    author       TEXT NOT NULL DEFAULT '',
    url          TEXT NOT NULL,
    labels       TEXT[] NOT NULL DEFAULT '{}',
    merged_at    TIMESTAMPTZ NOT NULL,
    merge_sha    TEXT NOT NULL DEFAULT '',
    additions    INT NOT NULL DEFAULT 0,
    deletions    INT NOT NULL DEFAULT 0,
    -- Derived by the classifier and linker; each link keeps its rule.
    type         TEXT NOT NULL DEFAULT '',
    scope        TEXT NOT NULL DEFAULT '',
    breaking     BOOLEAN NOT NULL DEFAULT false,
    type_rule    TEXT NOT NULL DEFAULT '',
    feature      TEXT NOT NULL DEFAULT '',
    feature_rule TEXT NOT NULL DEFAULT '',
    release_tag  TEXT NOT NULL DEFAULT '',
    release_rule TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (repo_id, number)
);
CREATE INDEX pull_requests_release_idx ON pull_requests (repo_id, release_tag);
CREATE INDEX pull_requests_feature_idx ON pull_requests (repo_id, feature, merged_at);

CREATE TABLE pr_files (
    repo_id   UUID NOT NULL,
    pr_number INT NOT NULL,
    path      TEXT NOT NULL,
    status    TEXT NOT NULL,
    additions INT NOT NULL DEFAULT 0,
    deletions INT NOT NULL DEFAULT 0,
    PRIMARY KEY (repo_id, pr_number, path),
    FOREIGN KEY (repo_id, pr_number) REFERENCES pull_requests(repo_id, number) ON DELETE CASCADE
);

CREATE TABLE pr_issues (
    repo_id      UUID NOT NULL,
    pr_number    INT NOT NULL,
    issue_number INT NOT NULL,
    rule         TEXT NOT NULL,
    PRIMARY KEY (repo_id, pr_number, issue_number),
    FOREIGN KEY (repo_id, pr_number) REFERENCES pull_requests(repo_id, number) ON DELETE CASCADE
);

CREATE TABLE tags (
    repo_id      UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    sha          TEXT NOT NULL,
    committed_at TIMESTAMPTZ NOT NULL,
    -- The tag the commit range below starts from ('' for the first version).
    prev_tag     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (repo_id, name)
);

CREATE TABLE tag_commits (
    repo_id UUID NOT NULL,
    tag     TEXT NOT NULL,
    sha     TEXT NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (repo_id, tag, sha),
    FOREIGN KEY (repo_id, tag) REFERENCES tags(repo_id, name) ON DELETE CASCADE
);

CREATE TABLE issues (
    repo_id      UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    number       INT NOT NULL,
    title        TEXT NOT NULL,
    state        TEXT NOT NULL,
    state_reason TEXT NOT NULL DEFAULT '',
    labels       TEXT[] NOT NULL DEFAULT '{}',
    url          TEXT NOT NULL,
    closed_at    TIMESTAMPTZ,
    updated_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (repo_id, number)
);

CREATE TABLE workflow_runs (
    repo_id    UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    id         BIGINT NOT NULL,
    name       TEXT NOT NULL,
    head_sha   TEXT NOT NULL,
    status     TEXT NOT NULL,
    conclusion TEXT NOT NULL DEFAULT '',
    url        TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (repo_id, id)
);
CREATE INDEX workflow_runs_sha_idx ON workflow_runs (repo_id, head_sha);
