-- v0.81.0 — postgres migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)

-- ==========================================================================
-- SECTION: agent-boots
-- ==========================================================================
create table if not exists agent_boots (
  agent_uid     uuid        not null references agents(uid) on delete cascade,
  boot_id       text        not null,
  first_seen_at timestamptz not null default clock_timestamp(),
  last_seen_at  timestamptz not null default clock_timestamp(),
  conn_id       text,
  primary key (agent_uid, boot_id)
);
comment on table agent_boots is 'Processes (boots) seen under an agent''s identity: tells a restart from a second live process that shares the keys. Pruned 7 days after last_seen_at.';
comment on column agent_boots.agent_uid is 'Agent (agents.uid) the process connected as.';
comment on column agent_boots.boot_id is 'Random ID the agent process sends on enroll and reconnect.';
comment on column agent_boots.first_seen_at is 'First connection of the process, on the database clock.';
comment on column agent_boots.last_seen_at is 'Last time the process was heard from, on the database clock.';
comment on column agent_boots.conn_id is 'Open connection of the process. NULL when it has none. Survives a server crash, so it is not proof of life.';

alter table check_jobs add column if not exists lease_boot_id text;
alter table check_jobs add column if not exists revoked_lease_token text;
comment on column check_jobs.lease_boot_id is 'Agent process (agent_boots.boot_id) that claimed the lease. NULL if unleased, or leased by an in-process worker or an agent without a boot ID.';
comment on column check_jobs.revoked_lease_token is 'Token of the last lease freed because another process of the same agent connected. NULL if that never happened.';
