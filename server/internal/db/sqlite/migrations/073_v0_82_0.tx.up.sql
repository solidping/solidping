-- v0.82.0 — sqlite migration. 072 carries the same version in its name and shipped in v0.81.0.
--
--   SECTION: heartbeat-schedule   settings and live state of a heartbeat on checks (spec 2027-01-01-07)
--   SECTION: component-subscriptions   status_page_subscriber.component_uids, incident_publications.audience_everyone
--            (spec 2027-01-01-07)
--   SECTION: on-call-hours        the hours of an on-call schedule, and the one that takes over (spec 2027-01-01-08)
--   SECTION: alert-sources   incidents.integration_uid, incidents.alert_key (spec 2027-01-02-02)

-- ==========================================================================
-- SECTION: heartbeat-schedule
-- ==========================================================================
-- SQLite cannot add a table constraint: the service keeps cron_expression and
-- cron_timezone set together.
alter table checks add column cron_expression  text; -- When the job of a heartbeat runs, as a 5-field cron expression. NULL: the check follows period
alter table checks add column cron_timezone    text; -- IANA timezone of cron_expression. Set if and only if cron_expression is
alter table checks add column grace_seconds    integer check (grace_seconds >= 0); -- Accepted delay of a heartbeat signal. NULL: none, and the signal is evaluated once per period
alter table checks add column max_run_seconds  integer check (max_run_seconds > 0); -- How long a started run may last. NULL: 2 periods, or with a cron the next occurrence plus the grace
alter table checks add column expected_at      text; -- Live state: the occurrence of cron_expression that is awaited. NULL without a cron, or until the next evaluation computes it
alter table checks add column last_beat_at     text; -- Live state: time of the last inbound signal. When it was running, the start of the run
alter table checks add column last_beat_status integer; -- Live state: status of the last inbound signal (results.status), before inversion. A running signal becomes timeout (5) once the run has lasted too long

-- ==========================================================================
-- SECTION: component-subscriptions
-- ==========================================================================
-- component_uids: components (status_page_resources) the subscriber follows, as a JSON array of UIDs. NULL: the whole
-- page, components added later included. Empty, or only UIDs that left the page: no component. A deleted component
-- leaves its UID in the list, which is ignored.
alter table status_page_subscriber add column component_uids text
  check (component_uids is null or (scope = 'page' and json_type(component_uids) = 'array'));
-- audience_everyone: set when a component the publication affected was deleted: its impact rows are gone with it, so
-- the next messages go to every subscriber of the page instead of the followers of the components left.
alter table incident_publications add column audience_everyone integer not null default 0;

-- ==========================================================================
-- SECTION: on-call-hours
-- ==========================================================================
alter table on_call_schedules add column active_hours text -- Hours the schedule covers, as a list of {days, from, to} on the clock of its timezone. Days: 0 (Mon) to 6 (Sun). NULL: always
  check (active_hours is null or json_type(active_hours) = 'array');
alter table on_call_schedules add column off_hours_schedule_uid text -- The schedule that answers outside active_hours. NULL: nobody, and the page waits for the next opening
  references on_call_schedules(uid) on delete set null
  check (off_hours_schedule_uid is null
     or (active_hours is not null and off_hours_schedule_uid <> uid));

-- ==========================================================================
-- SECTION: alert-sources
-- ==========================================================================
alter table incidents add column integration_uid text
  references integrations(uid) on delete set null; -- Alert source (integration of type alerts) that opened the incident. NULL: opened by a check or by a person
alter table incidents add column alert_key text; -- Identifier the tool gives to the alert, which links its end to its start. Over 200 bytes it is stored as sha256:<hex>. NULL without integration_uid
create unique index if not exists uq_active_alert_incident
  on incidents (integration_uid, alert_key)
  where state = 1 and integration_uid is not null and deleted_at is null;
