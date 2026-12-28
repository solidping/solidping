-- v0.79.0 — Postgres rollback (parity only; downs are never run in production).

-- SECTION: agent-relay
alter table agents drop column server_url;

-- SECTION: quiet-incidents
alter table incidents drop column quiet;
alter table checks    drop column quiet_incidents;

-- SECTION: check-agent
drop index if exists checks_agent_uid_idx;
alter table check_jobs drop column if exists agent_uid;
alter table checks drop column if exists agent_uid;

-- SECTION: agent-lan-access
alter table workers drop column agent_lan_access;

-- SECTION: slow-baseline
alter table checks drop column slow_baseline_at;
alter table checks drop column slow_baseline;
alter table checks drop column slow_auto;

-- SECTION: agent-start
alter table workers drop column start_reason;
alter table workers drop column started_at;
