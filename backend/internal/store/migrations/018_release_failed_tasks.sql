-- A task that fails before its preview was ever ready gives its runner slot
-- back: the runner removes what it made and the task leaves the runner.
-- ready_at is the first time it was ready; NULL = never, so nothing in it can
-- hold work. Tasks already past the approval count as ready: they keep theirs.
ALTER TABLE tasks ADD COLUMN ready_at TIMESTAMPTZ;
UPDATE tasks SET ready_at = updated_at WHERE state NOT IN ('queued', 'preparing', 'needs_approval');
