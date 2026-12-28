-- v0.79.0 — SQLite migration.
--
-- Not in 068, which cannot run in a transaction on PostgreSQL.
--
--   SECTION: agent-start   workers.started_at / start_reason
--   SECTION: slow-baseline   checks.slow_auto / slow_baseline / slow_baseline_at
--   SECTION: agent-lan-access   workers.agent_lan_access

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
