-- v0.81.0 — postgres migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)
--   SECTION: scim          users.service_account_*, user_tokens type scim, scim_users, teams.scim_* (spec 2026-12-30-03)
--   SECTION: scim-addresses   scim_user_addresses (spec 2026-12-31-04)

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
-- A service account is a user nobody signs in as. The identity provider of an
-- organization has one: its tokens are user_tokens of type scim, and its name is
-- the author of its changes in the audit log.
alter table users add column if not exists service_account_type text;
alter table users add column if not exists service_account_organization_uid uuid references organizations(uid) on delete cascade;
create unique index if not exists users_service_account_idx
  on users (service_account_organization_uid, service_account_type)
  where service_account_type is not null and deleted_at is null;
comment on column users.service_account_type is 'What this service account is for: scim (the identity provider of an organization). NULL for a person, and for the user of an AI agent (agent_integration_uid).';
comment on column users.service_account_organization_uid is 'Organization a service account works for. It has no membership there. NULL for a person.';

alter table user_tokens drop constraint if exists user_tokens_type_check;
alter table user_tokens add constraint user_tokens_type_check
  check (type in ('pat', 'refresh', 'oauth_refresh', 'scim'));
comment on column user_tokens.type is 'Token type: pat (Personal Access Token), refresh (JWT session refresh token), oauth_refresh (rotating OAuth 2.1 refresh grant for the MCP resource; client_id/scope/resource in properties), or scim (token of the identity provider of an organization, valid for its SCIM endpoints only).';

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

-- ==========================================================================
-- SECTION: scim-addresses
-- ==========================================================================
-- The rows of the existing scim_users are added by the server right after the
-- migrations (BackfillSCIMAddresses).
create table if not exists scim_user_addresses (
  scim_user_uid    uuid not null references scim_users(uid) on delete cascade,
  organization_uid uuid not null references organizations(uid) on delete cascade,
  address          text not null,
  primary key (scim_user_uid, address)
);
comment on table scim_user_addresses is 'Addresses that name a person of scim_users. They outlive the account, so a removed person is recognized under a new one.';
comment on column scim_user_addresses.scim_user_uid is 'Person the address names.';
comment on column scim_user_addresses.organization_uid is 'Organization of the person.';
comment on column scim_user_addresses.address is 'Lower case address without the +tag: SCIM userName, SCIM email or email of the linked account.';
create index if not exists idx_scim_user_addresses_org_address
  on scim_user_addresses (organization_uid, address);
