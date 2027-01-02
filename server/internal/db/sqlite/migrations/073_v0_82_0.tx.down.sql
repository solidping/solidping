-- Reverse of 073_v0_82_0.tx.up.sql.
drop index if exists uq_active_alert_incident;
alter table incidents drop column alert_key;
alter table incidents drop column integration_uid;
alter table on_call_schedules drop column off_hours_schedule_uid;
alter table on_call_schedules drop column active_hours;
alter table incident_publications drop column audience_everyone;
alter table status_page_subscriber drop column component_uids;
alter table checks drop column last_beat_status;
alter table checks drop column last_beat_at;
alter table checks drop column expected_at;
alter table checks drop column max_run_seconds;
alter table checks drop column grace_seconds;
alter table checks drop column cron_timezone;
alter table checks drop column cron_expression;
