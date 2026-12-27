-- v0.79.0 — Postgres rollback (parity only; downs are never run in production).

-- SECTION: agent-start
alter table workers drop column start_reason;
alter table workers drop column started_at;
