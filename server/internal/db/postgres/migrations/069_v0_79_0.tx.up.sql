-- v0.79.0 — Postgres migration.
--
-- Not in 068, which cannot run in a transaction on PostgreSQL.
--
--   SECTION: agent-start   workers.started_at / start_reason

-- ==========================================================================
-- SECTION: agent-start
-- ==========================================================================
alter table workers add column if not exists started_at   timestamptz;
alter table workers add column if not exists start_reason text;

--bun:split

comment on column workers.started_at is 'When the agent behind this row started: the time its last description arrived minus the uptime it reported. NULL: not reported.';

--bun:split

comment on column workers.start_reason is 'Why the agent started, as it reported it: power-on, restart, update, crash, watchdog, brownout or unknown. NULL: not reported.';
