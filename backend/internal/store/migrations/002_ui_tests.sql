-- UI tests recorded by the live browser agent and replayed without AI.
CREATE TABLE ui_tests (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    -- agent.Spec: task, start URL and steps (UI actions, UI checks, API checks).
    spec       JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ui_tests_owner ON ui_tests (owner_id, created_at DESC, id DESC);

-- Replays are a queue: workers claim rows with FOR UPDATE SKIP LOCKED, so any
-- number of shiplog processes can run them.
CREATE TABLE ui_test_runs (
    id            BIGSERIAL PRIMARY KEY,
    test_id       UUID NOT NULL REFERENCES ui_tests(id) ON DELETE CASCADE,
    owner_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status        TEXT NOT NULL CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error')),
    -- agent.RunResult
    result        JSONB NOT NULL DEFAULT '{}',
    error         TEXT NOT NULL DEFAULT '',
    claimed_until TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at    TIMESTAMPTZ,
    finished_at   TIMESTAMPTZ
);
CREATE INDEX ui_test_runs_queue ON ui_test_runs (created_at) WHERE status IN ('queued', 'running');
CREATE INDEX ui_test_runs_test ON ui_test_runs (test_id, id DESC);
CREATE INDEX ui_test_runs_owner_open ON ui_test_runs (owner_id) WHERE status IN ('queued', 'running');
