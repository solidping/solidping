-- Reverse of 073_v0_82_0.tx.up.sql.
alter table checks drop column last_beat_status;
alter table checks drop column last_beat_at;
alter table checks drop column expected_at;
alter table checks drop column max_run_seconds;
alter table checks drop column grace_seconds;
alter table checks drop column cron_timezone;
alter table checks drop column cron_expression;
