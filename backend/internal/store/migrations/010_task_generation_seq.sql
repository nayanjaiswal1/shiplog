-- One sequence for every task's generation, so a runner's long poll (which
-- waits for any of its tasks to have generation > since, the largest it has
-- seen) also wakes when a task with an older, smaller generation changes.
CREATE SEQUENCE task_generation_seq;
SELECT setval('task_generation_seq', GREATEST((SELECT max(generation) FROM tasks), 1));
ALTER TABLE tasks ALTER COLUMN generation SET DEFAULT nextval('task_generation_seq');
