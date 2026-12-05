-- Workspaces: the tenant. A team workspace is usually one GitHub App
-- installation; every user also has a personal workspace. Projects and MCP
-- tokens move from users to workspaces; existing rows land in their owner's
-- personal workspace.

CREATE TABLE workspaces (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name                   TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    -- Set only on a user's personal workspace (one per user, never shared).
    personal_owner         UUID UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    -- The linked GitHub App installation; syncs use its token when set.
    github_installation_id BIGINT UNIQUE,
    -- Login of the account (org or user) the app is installed on.
    github_account         TEXT NOT NULL DEFAULT '',
    github_suspended_at    TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE workspace_members (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX workspace_members_user_idx ON workspace_members (user_id);

-- Invites are by GitHub account id, so a login rename does not break them.
CREATE TABLE workspace_invites (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    github_id    BIGINT NOT NULL,
    login        TEXT NOT NULL,
    role         TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    invited_by   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL DEFAULT now() + interval '14 days',
    PRIMARY KEY (workspace_id, github_id)
);
CREATE INDEX workspace_invites_github_idx ON workspace_invites (github_id);

-- Mirrored GitHub read access: one row per user and repo, refreshed when stale.
-- A project is visible to a member only if they can read every repo in it.
CREATE TABLE repo_access (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    full_name  TEXT NOT NULL CHECK (full_name = lower(full_name)),
    readable   BOOLEAN NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, full_name)
);

ALTER TABLE users ADD COLUMN active_workspace_id UUID REFERENCES workspaces(id) ON DELETE SET NULL;

INSERT INTO workspaces (name, personal_owner) SELECT login, id FROM users;
INSERT INTO workspace_members (workspace_id, user_id, role) SELECT id, personal_owner, 'owner' FROM workspaces;
UPDATE users u SET active_workspace_id = w.id FROM workspaces w WHERE w.personal_owner = u.id;

ALTER TABLE projects ADD COLUMN workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE;
UPDATE projects p SET workspace_id = w.id FROM workspaces w WHERE w.personal_owner = p.owner_id;
ALTER TABLE projects ALTER COLUMN workspace_id SET NOT NULL;
-- Drops the (owner_id, slug) unique constraint with the column.
ALTER TABLE projects DROP COLUMN owner_id;
ALTER TABLE projects ADD CONSTRAINT projects_workspace_slug_key UNIQUE (workspace_id, slug);

-- An MCP token reads one workspace, and dies with its owner's membership.
ALTER TABLE mcp_tokens ADD COLUMN workspace_id UUID;
UPDATE mcp_tokens t SET workspace_id = w.id FROM workspaces w WHERE w.personal_owner = t.user_id;
ALTER TABLE mcp_tokens ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_member_fk
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspace_members(workspace_id, user_id) ON DELETE CASCADE;
DROP INDEX mcp_tokens_user_idx;
CREATE INDEX mcp_tokens_member_idx ON mcp_tokens (workspace_id, user_id, created_at DESC);
