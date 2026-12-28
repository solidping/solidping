-- v0.79.0 — Postgres migration.
--
-- Not in 068, which cannot run in a transaction on PostgreSQL.
--
--   SECTION: agent-start   workers.started_at / start_reason
--   SECTION: slow-baseline   checks.slow_auto / slow_baseline / slow_baseline_at
--   SECTION: agent-lan-access   workers.agent_lan_access
--   SECTION: check-agent   checks.agent_uid / check_jobs.agent_uid
--   SECTION: quiet-incidents   checks.quiet_incidents / incidents.quiet
--   SECTION: agent-relay   agents.server_url

-- ==========================================================================
-- SECTION: agent-start
-- ==========================================================================
alter table workers add column if not exists started_at   timestamptz;
alter table workers add column if not exists start_reason text;

--bun:split

comment on column workers.started_at is 'When the agent behind this row started: the time its last description arrived minus the uptime it reported. NULL: not reported.';

--bun:split

comment on column workers.start_reason is 'Why the agent started, as it reported it: power-on, restart, update, crash, watchdog, brownout or unknown. NULL: not reported.';

--bun:split

-- ==========================================================================
-- SECTION: slow-baseline
--
-- Spec 2026-12-26-04. slow_auto is false on every existing row: upgrading must never start
-- notifying on its own. models.NewCheck sets it to true.
-- ==========================================================================
alter table checks add column if not exists slow_auto        boolean not null default false;
alter table checks add column if not exists slow_baseline    jsonb;
alter table checks add column if not exists slow_baseline_at timestamptz;

--bun:split

comment on column checks.slow_auto is 'The slow rule compares each probe with the usual response time of its region instead of slow_threshold_ms.';

--bun:split

comment on column checks.slow_baseline is 'Evaluator state: usual response time per region, {region: {usualMs, samples}}. NULL: never computed.';

--bun:split

comment on column checks.slow_baseline_at is 'Evaluator state: when slow_baseline was last computed. NULL: never computed.';

--bun:split

-- ==========================================================================
-- SECTION: agent-lan-access
--
-- Spec 2026-12-27-04. NULL = not reported (an older agent).
-- ==========================================================================
alter table workers add column if not exists agent_lan_access jsonb;

--bun:split

comment on column workers.agent_lan_access is 'Which local networks the checks of this agent may reach, as it reported it: {mode, networks}. Informational. NULL: not reported.';

--bun:split

-- ==========================================================================
-- SECTION: check-agent
--
-- Spec 2026-12-28-01. The one agent of a private location that runs the check.
-- NULL = any agent of the location, so no existing check changes. Not a
-- foreign key: the check keeps naming an agent that was revoked or deleted.
-- ==========================================================================
alter table checks     add column if not exists agent_uid uuid;
alter table check_jobs add column if not exists agent_uid uuid;

--bun:split

create index if not exists checks_agent_uid_idx on checks (agent_uid) where agent_uid is not null;

--bun:split

comment on column checks.agent_uid is 'Agent (agents.uid) that alone runs the check. NULL: any agent of its private location.';

--bun:split

comment on column check_jobs.agent_uid is 'Copy of checks.agent_uid: only this agent may claim the job. NULL: any agent of the region.';

--bun:split

-- ==========================================================================
-- SECTION: quiet-incidents
--
-- Spec 2026-12-27-01. Both are false on every existing row: nothing changes on upgrade.
-- ==========================================================================
alter table checks    add column if not exists quiet_incidents boolean not null default false;
alter table incidents add column if not exists quiet           boolean not null default false;

--bun:split

comment on column checks.quiet_incidents is 'The check opens quiet incidents: it alerts its own channels, and nothing is listed, escalated or published.';

--bun:split

comment on column incidents.quiet is 'Copied from checks.quiet_incidents when the incident opens. Hidden from the default lists, still counted as downtime.';

--bun:split

-- ==========================================================================
-- SECTION: agent-relay
-- ==========================================================================
alter table agents add column if not exists server_url text;

--bun:split

comment on column agents.server_url is 'Address of the server that last held the connection of the agent, for the workers that run checks through it. NULL: never connected since this column exists.';
