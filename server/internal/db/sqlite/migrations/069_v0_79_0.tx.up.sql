-- v0.79.0 — SQLite migration.
--
-- Not in 068, which cannot run in a transaction on PostgreSQL.
--
--   SECTION: agent-start   workers.started_at / start_reason

-- ==========================================================================
-- SECTION: agent-start
-- ==========================================================================
alter table workers add column started_at   text; -- When the agent started: the time its last description arrived minus its uptime. NULL = not reported
alter table workers add column start_reason text; -- power-on, restart, update, crash, watchdog, brownout or unknown. NULL = not reported
