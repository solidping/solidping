-- v0.79.0 — Postgres rollback (parity only; downs are never run in production).

-- SECTION: quiet-incidents
alter table incidents drop column quiet;
alter table checks    drop column quiet_incidents;

-- SECTION: slow-baseline
alter table checks drop column slow_baseline_at;
alter table checks drop column slow_baseline;
alter table checks drop column slow_auto;

-- SECTION: agent-start
alter table workers drop column start_reason;
alter table workers drop column started_at;
