-- Milestone 1b: project secrets. An owner or admin writes them; nobody reads
-- them back through the dashboard. A runner gets only the ones its task's
-- approved .shiplog/preview.yml names (prepare.secrets, ${secrets.NAME}).
CREATE TABLE project_secrets (
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name       TEXT NOT NULL CHECK (name ~ '^[A-Z][A-Z0-9_]{0,99}$'),
    -- base64 of the kit secrets.Vault ciphertext of the value (1..16384 bytes).
    value_enc  TEXT NOT NULL CHECK (length(value_enc) BETWEEN 1 AND 32768),
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, name)
);
