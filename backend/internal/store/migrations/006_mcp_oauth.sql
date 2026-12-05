-- Hosted MCP (#29): an OAuth 2.1 authorization server for remote MCP clients
-- (ChatGPT, claude.ai). Clients register themselves (RFC 7591), the user
-- grants one workspace, and the client gets short-lived access tokens plus a
-- rotating refresh token. Only hashes of codes and tokens are stored.

CREATE TABLE oauth_clients (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    redirect_uris TEXT[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- First grant; registrations never granted are pruned after a day.
    granted_at    TIMESTAMPTZ
);
CREATE INDEX oauth_clients_created_idx ON oauth_clients (created_at);

-- Single use: the token endpoint deletes the row it redeems.
CREATE TABLE oauth_codes (
    code_hash      TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id        UUID NOT NULL,
    workspace_id   UUID NOT NULL,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource       TEXT NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspace_members(workspace_id, user_id) ON DELETE CASCADE
);
CREATE INDEX oauth_codes_expires_idx ON oauth_codes (expires_at);

-- A connected app: one client's access to one workspace for one user.
-- Revoking deletes the row; leaving the workspace deletes it too.
CREATE TABLE oauth_grants (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id          TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id            UUID NOT NULL,
    workspace_id       UUID NOT NULL,
    -- The MCP endpoint (RFC 8707 resource) the tokens are for.
    resource           TEXT NOT NULL,
    access_hash        TEXT NOT NULL UNIQUE,
    access_expires_at  TIMESTAMPTZ NOT NULL,
    refresh_hash       TEXT NOT NULL UNIQUE,
    refresh_expires_at TIMESTAMPTZ NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at       TIMESTAMPTZ,
    UNIQUE (client_id, user_id, workspace_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspace_members(workspace_id, user_id) ON DELETE CASCADE
);
CREATE INDEX oauth_grants_user_idx ON oauth_grants (user_id, created_at DESC);

-- Refresh tokens already rotated away. Presenting one again means it leaked,
-- so the grant is revoked. Rows older than the refresh lifetime are pruned.
CREATE TABLE oauth_used_refresh (
    token_hash TEXT PRIMARY KEY,
    grant_id   UUID NOT NULL REFERENCES oauth_grants(id) ON DELETE CASCADE,
    used_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX oauth_used_refresh_grant_idx ON oauth_used_refresh (grant_id, used_at);
