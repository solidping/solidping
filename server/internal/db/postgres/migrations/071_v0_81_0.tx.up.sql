-- v0.81.0 — postgres migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)
--   SECTION: scim          scim_connections, scim_users, teams.scim_* (spec 2026-12-30-03)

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

-- ==========================================================================
-- SECTION: scim
-- ==========================================================================
create table if not exists scim_connections (
  organization_uid uuid        primary key references organizations(uid) on delete cascade,
  token_hash       text        not null,
  created_by_uid   uuid        references users(uid) on delete set null,
  created_at       timestamptz not null default now(),
  updated_at       timestamptz not null default now(),
  last_used_at     timestamptz
);
comment on table scim_connections is 'SCIM connection of an organization: its identity provider creates and removes the members with this token.';
comment on column scim_connections.organization_uid is 'Organization the token gives access to. One connection per organization.';
comment on column scim_connections.token_hash is 'SHA-256 of the bearer token, in hexadecimal. The token itself is shown once and never stored.';
comment on column scim_connections.created_by_uid is 'User who created the current token. NULL when the account was deleted.';
comment on column scim_connections.last_used_at is 'Last request of the identity provider, to the minute. NULL when it never called.';

create table if not exists scim_users (
  uid              uuid        primary key default gen_random_uuid(),
  organization_uid uuid        not null references organizations(uid) on delete cascade,
  user_uid         uuid        not null references users(uid) on delete cascade,
  user_name        text        not null,
  external_id      text,
  active           boolean     not null default true,
  attributes       jsonb       not null default '{}',
  created_at       timestamptz not null default now(),
  updated_at       timestamptz not null default now(),
  deleted_at       timestamptz
);
comment on table scim_users is 'Person as the identity provider of an organization describes them. Outlives the membership: a person deactivated or deleted there cannot join the organization again.';
comment on column scim_users.user_uid is 'Account the person was linked to.';
comment on column scim_users.user_name is 'SCIM userName, unique in the organization whatever the case.';
comment on column scim_users.external_id is 'Identifier of the person at the identity provider. NULL when it sent none.';
comment on column scim_users.active is 'Whether the identity provider gives the person access to the organization.';
comment on column scim_users.attributes is 'Names and email the identity provider sent, returned to it as is. Never copied to the account.';
create unique index if not exists uq_scim_users_org_user on scim_users (organization_uid, user_uid);
create unique index if not exists uq_scim_users_org_user_name
  on scim_users (organization_uid, lower(user_name)) where deleted_at is null;
create index if not exists scim_users_external_id_idx
  on scim_users (organization_uid, external_id) where deleted_at is null;

alter table teams add column if not exists scim_managed boolean not null default false;
alter table teams add column if not exists scim_external_id text;
alter table teams add column if not exists scim_role text;
comment on column teams.scim_managed is 'Whether the identity provider manages the name and the members of the team over SCIM.';
comment on column teams.scim_external_id is 'Identifier of the group at the identity provider. NULL when it sent none, or for a team managed here.';
comment on column teams.scim_role is 'Organization role the members of a SCIM team get: viewer, user or admin. NULL when the team gives none.';
