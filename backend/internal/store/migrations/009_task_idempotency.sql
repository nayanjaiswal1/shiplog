-- Idempotency-Key of POST /api/tasks: the same key from the same user in the
-- same workspace within 24 hours returns the first task (a double click or a
-- retried request starts one preview, not two). '' when the header was absent.
ALTER TABLE tasks ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT '' CHECK (length(idempotency_key) <= 100);
CREATE INDEX tasks_idempotency_idx ON tasks (workspace_id, created_by, idempotency_key) WHERE idempotency_key <> '';
