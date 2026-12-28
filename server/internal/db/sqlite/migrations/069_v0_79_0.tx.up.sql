-- v0.79.0 — SQLite migration.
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
alter table workers add column started_at   text; -- When the agent started: the time its last description arrived minus its uptime. NULL = not reported
alter table workers add column start_reason text; -- power-on, restart, update, crash, watchdog, brownout or unknown. NULL = not reported

--bun:split

-- ==========================================================================
-- SECTION: slow-baseline
--
-- Spec 2026-12-26-04. slow_auto is false on every existing row: upgrading must never start
-- notifying on its own. models.NewCheck sets it to true.
-- ==========================================================================
alter table checks add column slow_auto        boolean not null default false; -- The slow rule compares with the usual response time of the region
alter table checks add column slow_baseline    text; -- Evaluator state, JSON {region: {usualMs, samples}}. NULL = never computed
alter table checks add column slow_baseline_at text; -- Evaluator state: when slow_baseline was last computed. NULL = never computed

--bun:split

-- ==========================================================================
-- SECTION: agent-lan-access
--
-- Spec 2026-12-27-04. NULL = not reported (an older agent).
-- ==========================================================================
alter table workers add column agent_lan_access text; -- JSON {mode, networks}: the local networks the agent says its checks may reach. NULL = not reported

--bun:split

-- ==========================================================================
-- SECTION: check-agent
--
-- Spec 2026-12-28-01. The one agent of a private location that runs the check.
-- NULL = any agent of the location, so no existing check changes. Not a
-- foreign key: the check keeps naming an agent that was revoked or deleted.
-- ==========================================================================
alter table checks     add column agent_uid text; -- Agent (agents.uid) that alone runs the check. NULL = any agent of its private location
alter table check_jobs add column agent_uid text; -- Copy of checks.agent_uid: only this agent may claim the job. NULL = any agent of the region

--bun:split

create index checks_agent_uid_idx on checks (agent_uid) where agent_uid is not null;

--bun:split

-- ==========================================================================
-- SECTION: quiet-incidents
--
-- Spec 2026-12-27-01. Both are false on every existing row: nothing changes on upgrade.
-- ==========================================================================
alter table checks    add column quiet_incidents boolean not null default false; -- The check opens quiet incidents: it alerts its own channels, and nothing is listed, escalated or published
alter table incidents add column quiet           boolean not null default false; -- Copied from checks.quiet_incidents when the incident opens. Hidden from the default lists, still counted as downtime

--bun:split

-- ==========================================================================
-- SECTION: agent-relay
-- ==========================================================================
alter table agents add column server_url text; -- Address of the server that last held the connection of the agent. NULL = never connected since this column exists
