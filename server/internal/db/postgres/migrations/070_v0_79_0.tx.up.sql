-- v0.79.0 — postgres migration.
--
--   SECTION: open-ended-maintenance-windows   maintenance_windows.end_at nullable

-- ==========================================================================
-- SECTION: open-ended-maintenance-windows
-- ==========================================================================
-- One-time (recurrence = 'none') maintenance windows may now be open-ended
-- (issue #1877): NULL end_at means "runs until ended manually", e.g. via the
-- "End now" action. The existing check (end_at > start_at) already admits NULL
-- (SQL three-valued logic: a comparison with NULL is not false), so only the
-- NOT NULL constraint is dropped. Recurring windows keep requiring an end.
alter table maintenance_windows alter column end_at drop not null;

comment on column maintenance_windows.end_at is 'When the maintenance window ends. NULL means open-ended (runs until ended manually, one-time windows only).';
