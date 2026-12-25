-- Milestone 6: fast start, sleep and Codex. The only schema change of the
-- milestone (openspec/changes/m6/contracts.md §2).

-- Codex is the second coding agent (design §10).
ALTER TABLE agent_keys
    DROP CONSTRAINT agent_keys_provider_check,
    ADD CONSTRAINT agent_keys_provider_check CHECK (provider IN ('claude', 'codex'));

ALTER TABLE tasks
    DROP CONSTRAINT tasks_agent_check,
    ADD CONSTRAINT tasks_agent_check CHECK (agent IN ('', 'claude', 'codex')),
    -- 'asleep': the runner scaled the preview's services to zero after
    -- its idle time; volume and data stay, a visit wakes it (design §7.6).
    DROP CONSTRAINT tasks_state_check,
    ADD CONSTRAINT tasks_state_check CHECK (state IN
        ('queued', 'preparing', 'needs_approval', 'starting', 'ready', 'asleep', 'failed', 'deleting', 'closed')),
    -- When the task last became asleep; NULL while it is not. After 14
    -- days the dashboard asks the owner whether to delete it; "Keep" sets
    -- it to now() again. Nothing is deleted automatically.
    ADD COLUMN asleep_since TIMESTAMPTZ,
    -- The namespace that holds the task when it is not the derived
    -- sl-<instance>-<task hex>: a waiting workspace the runner adopted.
    -- Reported once by the runner and sent back on every poll, so a
    -- restarted runner finds it. '' = the derived name.
    ADD COLUMN namespace TEXT NOT NULL DEFAULT ''
        CHECK (namespace ~ '^(sl-[a-z0-9]([a-z0-9-]{0,58}[a-z0-9])?)?$'),
    ADD CONSTRAINT tasks_asleep_since_check CHECK ((state = 'asleep') = (asleep_since IS NOT NULL));

-- Which agent ran each message, so the chat shows where the task switched
-- agent (design §10.3), and the handover the first message after a switch
-- carries: the earlier prompt, later messages, the last reply and the
-- changed files, written by the API, appended to the turn's system note.
ALTER TABLE task_messages
    ADD COLUMN agent TEXT NOT NULL DEFAULT '' CHECK (agent IN ('', 'claude', 'codex')),
    ADD COLUMN handover TEXT NOT NULL DEFAULT '' CHECK (octet_length(handover) <= 8192);
UPDATE task_messages m SET agent = t.agent FROM tasks t WHERE t.id = m.task_id AND t.agent <> '';

-- What the runner keeps to start tasks fast (runnerapi.CacheReport):
-- project images (kept results of prepare) and waiting workspaces, replaced
-- on every poll. Shown on the project's Preview page.
ALTER TABLE runners
    ADD COLUMN cache JSONB NOT NULL DEFAULT '{"images": [], "pool": []}'
        CHECK (jsonb_typeof(cache) = 'object' AND octet_length(cache::text) <= 65536);
