-- Reverse of 073_v0_82_0.tx.up.sql.
drop index if exists uq_active_alert_incident;
alter table incidents drop column if exists alert_key;
alter table incidents drop column if exists integration_uid;
alter table on_call_schedules drop constraint if exists on_call_schedules_off_hours_check;
alter table on_call_schedules drop column if exists off_hours_schedule_uid;
alter table on_call_schedules drop column if exists active_hours;
alter table incident_publications drop column if exists audience_everyone;
alter table status_page_subscriber drop column if exists component_uids;
alter table checks drop constraint if exists checks_cron_timezone_check;
alter table checks drop column if exists last_beat_status;
alter table checks drop column if exists last_beat_at;
alter table checks drop column if exists expected_at;
alter table checks drop column if exists max_run_seconds;
alter table checks drop column if exists grace_seconds;
alter table checks drop column if exists cron_timezone;
alter table checks drop column if exists cron_expression;
