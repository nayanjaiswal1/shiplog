-- AI testing: Claude writes test cases for a project's site and runs them in a real browser.

-- The user's own Anthropic API key (AES-256-GCM, pkg/secrets); never logged or returned.
ALTER TABLE users ADD COLUMN anthropic_key_enc BYTEA;

CREATE TABLE qa_settings (
    project_id         UUID PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    target_url         TEXT NOT NULL,
    -- What the product does, who uses it, what matters: read by the agent with the repos' READMEs.
    notes              TEXT NOT NULL DEFAULT '' CHECK (length(notes) <= 20000),
    login_username     TEXT NOT NULL DEFAULT '',
    -- Sealed test-account password. The agent never sees it: it types the placeholder {{password}}.
    login_password_enc BYTEA,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE qa_cases (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    code        TEXT NOT NULL,
    feature     TEXT NOT NULL,
    title       TEXT NOT NULL,
    priority    TEXT NOT NULL CHECK (priority IN ('high', 'medium', 'low')),
    steps       JSONB NOT NULL DEFAULT '[]',
    expected    TEXT NOT NULL DEFAULT '',
    needs_login BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, code)
);
CREATE INDEX qa_cases_project_idx ON qa_cases (project_id, feature, code);

-- A job: "generate" writes cases, "run" executes them.
CREATE TABLE qa_runs (
    id          BIGSERIAL PRIMARY KEY,
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    started_by  UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('generate', 'run')),
    status      TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'canceled')),
    error       TEXT NOT NULL DEFAULT '',
    total       INT NOT NULL DEFAULT 0,
    done        INT NOT NULL DEFAULT 0,
    passed      INT NOT NULL DEFAULT 0,
    failed      INT NOT NULL DEFAULT 0,
    blocked     INT NOT NULL DEFAULT 0,
    input_tokens  BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    started_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);
-- One job per project at a time.
CREATE UNIQUE INDEX qa_runs_one_running_idx ON qa_runs (project_id) WHERE status = 'running';
CREATE INDEX qa_runs_project_idx ON qa_runs (project_id, id DESC);

CREATE TABLE qa_results (
    id          BIGSERIAL PRIMARY KEY,
    run_id      BIGINT NOT NULL REFERENCES qa_runs(id) ON DELETE CASCADE,
    case_id     UUID NOT NULL REFERENCES qa_cases(id) ON DELETE CASCADE,
    status      TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'blocked', 'error')),
    summary     TEXT NOT NULL DEFAULT '',
    -- [{action, detail}] in order, as the agent took them.
    steps       JSONB NOT NULL DEFAULT '[]',
    -- JPEG of the page when the test ended; kept for each case's newest results only.
    screenshot  BYTEA,
    duration_ms INT NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX qa_results_run_idx ON qa_results (run_id, id);
CREATE INDEX qa_results_case_idx ON qa_results (case_id, id DESC);
