-- v0.81.0 — sqlite migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)
--   SECTION: scim          scim_connections, scim_users, teams.scim_* (spec 2026-12-30-03)

-- ==========================================================================
-- SECTION: agent-boots
-- ==========================================================================
-- agent_boots: processes (boots) seen under an agent's identity: tells a restart
-- from a second live process that shares the keys. Pruned 7 days after last_seen_at.
create table if not exists agent_boots (
  agent_uid     text not null references agents(uid) on delete cascade, -- Agent the process connected as
  boot_id       text not null, -- Random ID the agent process sends on enroll and reconnect
  first_seen_at text not null default (datetime('now')), -- First connection of the process
  last_seen_at  text not null default (datetime('now')), -- Last time the process was heard from
  conn_id       text, -- Open connection of the process. NULL when it has none. Not proof of life (it survives a server crash)
  primary key (agent_uid, boot_id)
);

-- lease_boot_id: agent process that claimed the lease. NULL if unleased, or
-- leased by an in-process worker or an agent without a boot ID.
alter table check_jobs add column lease_boot_id text;
-- revoked_lease_token: token of the last lease freed because another process of
-- the same agent connected. NULL if that never happened.
alter table check_jobs add column revoked_lease_token text;

-- ==========================================================================
-- SECTION: scim
-- ==========================================================================
-- scim_connections: SCIM connection of an organization: its identity provider
-- creates and removes the members with this token.
create table if not exists scim_connections (
  organization_uid text primary key references organizations(uid) on delete cascade, -- Organization the token gives access to
  token_hash       text not null, -- SHA-256 of the bearer token, in hexadecimal. The token itself is never stored
  created_by_uid   text references users(uid) on delete set null, -- User who created the current token. NULL when the account was deleted
  created_at       text not null default (datetime('now')),
  updated_at       text not null default (datetime('now')),
  last_used_at     text -- Last request of the identity provider, to the minute. NULL when it never called
);

-- scim_users: person as the identity provider of an organization describes them.
-- Outlives the membership: a person deactivated or deleted there cannot join the
-- organization again.
create table if not exists scim_users (
  uid              text primary key,
  organization_uid text not null references organizations(uid) on delete cascade,
  user_uid         text not null references users(uid) on delete cascade, -- Account the person was linked to
  user_name        text not null, -- SCIM userName, unique in the organization whatever the case
  external_id      text, -- Identifier of the person at the identity provider. NULL when it sent none
  active           integer not null default 1, -- Whether the identity provider gives the person access
  attributes       text not null default '{}', -- Names and email the identity provider sent, as JSON. Never copied to the account
  created_at       text not null default (datetime('now')),
  updated_at       text not null default (datetime('now')),
  deleted_at       text
);
create unique index if not exists uq_scim_users_org_user on scim_users (organization_uid, user_uid);
create unique index if not exists uq_scim_users_org_user_name
  on scim_users (organization_uid, lower(user_name)) where deleted_at is null;
create index if not exists scim_users_external_id_idx
  on scim_users (organization_uid, external_id) where deleted_at is null;

-- scim_managed: whether the identity provider manages the name and the members
-- of the team over SCIM.
alter table teams add column scim_managed integer not null default 0;
-- scim_external_id: identifier of the group at the identity provider. NULL when
-- it sent none, or for a team managed here.
alter table teams add column scim_external_id text;
-- scim_role: organization role the members of a SCIM team get: viewer, user or
-- admin. NULL when the team gives none.
alter table teams add column scim_role text;
