-- v0.79.0 — Postgres rollback (parity only; downs are never run in production).

-- SECTION: agent-relay
alter table agents drop column server_url;

-- SECTION: slow-baseline
alter table checks drop column slow_baseline_at;
alter table checks drop column slow_baseline;
alter table checks drop column slow_auto;

-- SECTION: agent-start
alter table workers drop column start_reason;
alter table workers drop column started_at;
