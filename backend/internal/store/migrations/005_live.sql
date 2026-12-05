-- Live updates (#27): GitHub App webhook deliveries, a job queue run by
-- workers in the server process, and per-repo live sync state.

-- Every accepted delivery, deduplicated by X-GitHub-Delivery. JSON, not
-- JSONB: payloads may carry \u0000, which JSONB rejects. Pruned after 30 days.
CREATE TABLE github_deliveries (
    id              TEXT PRIMARY KEY,
    event           TEXT NOT NULL,
    action          TEXT NOT NULL DEFAULT '',
    installation_id BIGINT,
    repo            TEXT NOT NULL DEFAULT '', -- lower(owner/name); '' when the event names none
    payload         JSON NOT NULL,
    received_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX github_deliveries_received_idx ON github_deliveries (received_at);

-- Package jobs. A finished job is deleted; one out of attempts turns 'dead'
-- and is kept 30 days for inspection.
CREATE TABLE jobs (
    id           BIGSERIAL PRIMARY KEY,
    kind         TEXT NOT NULL,
    key          TEXT NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}',
    status       TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'dead')),
    attempts     INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    run_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    locked_until TIMESTAMPTZ,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Jobs of one kind and key coalesce while waiting...
CREATE UNIQUE INDEX jobs_queued_key_idx ON jobs (kind, key) WHERE status = 'queued';
CREATE INDEX jobs_due_idx ON jobs (run_at, id) WHERE status = 'queued';
-- ...and never run at the same time.
CREATE INDEX jobs_running_idx ON jobs (kind, key, locked_until) WHERE status = 'running';
CREATE INDEX jobs_dead_idx ON jobs (updated_at) WHERE status = 'dead';

-- Syncs queued by the reconcile loop have no user.
ALTER TABLE sync_runs ALTER COLUMN started_by DROP NOT NULL;

-- Webhook-driven sync of one repo: last event received, last targeted sync
-- and its error ('' when it succeeded).
ALTER TABLE repos ADD COLUMN event_at TIMESTAMPTZ;
ALTER TABLE repos ADD COLUMN live_synced_at TIMESTAMPTZ;
ALTER TABLE repos ADD COLUMN live_error TEXT NOT NULL DEFAULT '';
CREATE INDEX repos_full_name_idx ON repos (lower(full_name));
