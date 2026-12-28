-- v0.79.0 — postgres down migration.
--
-- Lossy by design: open-ended windows (NULL end_at) cannot keep their NULL
-- under the restored NOT NULL constraint, so each one gets end_at = start_at
-- + 1 second (the shortest representable window) before the constraint
-- returns.
update maintenance_windows set end_at = start_at + interval '1 second' where end_at is null;
alter table maintenance_windows alter column end_at set not null;
comment on column maintenance_windows.end_at is 'When the maintenance window ends. Must be after start_at.';
