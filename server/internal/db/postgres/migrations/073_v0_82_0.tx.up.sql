-- v0.82.0 — postgres migration. 072 carries the same version in its name and shipped in v0.81.0.
--
--   SECTION: heartbeat-schedule   settings and live state of a heartbeat on checks (spec 2027-01-01-07)
--   SECTION: component-subscriptions   status_page_subscriber.component_uids, incident_publications.audience_everyone
--            (spec 2027-01-01-07)
--   SECTION: on-call-hours        the hours of an on-call schedule, and the one that takes over (spec 2027-01-01-08)
--   SECTION: alert-sources   incidents.integration_uid, incidents.alert_key (spec 2027-01-02-02)

-- ==========================================================================
-- SECTION: heartbeat-schedule
-- ==========================================================================
alter table checks add column if not exists cron_expression  text;
alter table checks add column if not exists cron_timezone    text;
alter table checks add column if not exists grace_seconds    integer check (grace_seconds >= 0);
alter table checks add column if not exists max_run_seconds  integer check (max_run_seconds > 0);
alter table checks add column if not exists expected_at      timestamptz;
alter table checks add column if not exists last_beat_at     timestamptz;
alter table checks add column if not exists last_beat_status smallint;
alter table checks add constraint checks_cron_timezone_check
  check ((cron_expression is null) = (cron_timezone is null));

comment on column checks.cron_expression is 'When the job of a heartbeat runs, as a 5-field cron expression. NULL: the check follows period.';
comment on column checks.cron_timezone is 'IANA timezone of cron_expression. Set if and only if cron_expression is.';
comment on column checks.grace_seconds is 'Accepted delay of a heartbeat signal. NULL: none, and the signal is evaluated once per period.';
comment on column checks.max_run_seconds is 'How long a started run of a heartbeat may last. NULL: 2 periods, or with a cron the next occurrence plus the grace.';
comment on column checks.expected_at is 'Live state: the occurrence of cron_expression that is awaited. NULL without a cron, or until the next evaluation computes it.';
comment on column checks.last_beat_at is 'Live state: time of the last inbound signal. When it was running, the start of the run.';
comment on column checks.last_beat_status is 'Live state: status of the last inbound signal (results.status), before inversion. A running signal becomes timeout (5) once the run has lasted too long.';

-- ==========================================================================
-- SECTION: component-subscriptions
-- ==========================================================================
alter table status_page_subscriber add column if not exists component_uids jsonb
  check (component_uids is null or (scope = 'page' and jsonb_typeof(component_uids) = 'array'));
comment on column status_page_subscriber.component_uids is 'Components (status_page_resources) the subscriber follows, as a JSON array of UIDs. NULL: the whole page, components added later included. Empty, or only UIDs that left the page: no component. A deleted component leaves its UID in the list, which is ignored.';
alter table incident_publications add column if not exists audience_everyone boolean not null default false;
comment on column incident_publications.audience_everyone is 'Set when a component the publication affected was deleted: its impact rows are gone with it, so the next messages go to every subscriber of the page instead of the followers of the components left.';

-- ==========================================================================
-- SECTION: on-call-hours
-- ==========================================================================
alter table on_call_schedules add column if not exists active_hours jsonb
  check (active_hours is null or jsonb_typeof(active_hours) = 'array');
alter table on_call_schedules add column if not exists off_hours_schedule_uid uuid
  references on_call_schedules(uid) on delete set null;
alter table on_call_schedules add constraint on_call_schedules_off_hours_check
  check (off_hours_schedule_uid is null
     or (active_hours is not null and off_hours_schedule_uid <> uid));

comment on column on_call_schedules.active_hours is 'Hours the schedule covers, as a list of {days, from, to} on the clock of its timezone. Days: 0 (Mon) to 6 (Sun). NULL: always.';
comment on column on_call_schedules.off_hours_schedule_uid is 'The schedule that answers outside active_hours. NULL: nobody, and the page waits for the next opening.';

-- ==========================================================================
-- SECTION: alert-sources
-- ==========================================================================
alter table incidents add column if not exists integration_uid uuid
  references integrations(uid) on delete set null;
alter table incidents add column if not exists alert_key text;
create unique index if not exists uq_active_alert_incident
  on incidents (integration_uid, alert_key)
  where state = 1 and integration_uid is not null and deleted_at is null;

comment on column incidents.integration_uid is 'Alert source (integration of type alerts) that opened the incident. NULL: opened by a check or by a person.';
comment on column incidents.alert_key is 'Identifier the tool gives to the alert, which links its end to its start. Over 200 bytes it is stored as sha256:<hex>. NULL without integration_uid.';
