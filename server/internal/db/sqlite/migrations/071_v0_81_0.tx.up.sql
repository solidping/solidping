-- v0.81.0 — sqlite migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)
--   SECTION: scim          users.service_account_*, user_tokens type scim, scim_users, teams.scim_* (spec 2026-12-30-03)
--   SECTION: scim-addresses   scim_user_addresses (spec 2026-12-31-04)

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
-- A service account is a user nobody signs in as. The identity provider of an
-- organization has one: its tokens are user_tokens of type scim, and its name is
-- the author of its changes in the audit log.
-- service_account_type: what this service account is for: scim (the identity
-- provider of an organization). NULL for a person, and for the user of an AI
-- agent (agent_integration_uid).
alter table users add column service_account_type text;
-- service_account_organization_uid: organization a service account works for. It
-- has no membership there. NULL for a person.
alter table users add column service_account_organization_uid text references organizations(uid) on delete cascade;
create unique index if not exists users_service_account_idx
  on users (service_account_organization_uid, service_account_type)
  where service_account_type is not null and deleted_at is null;

-- Widen the type check of user_tokens to admit the tokens of the identity
-- provider. SQLite cannot alter a check constraint, so the table is rebuilt.
-- Nothing references it.
-- token: the plaintext value a database older than v0.33 still holds when it
-- reaches this line. The server hashes it and drops the column right after the
-- migrations (HashPlaintextUserTokens). A newer database lost the column long
-- ago: the subquery below then finds no such column in user_tokens and reads the
-- NULL of `missing` instead.
create table user_tokens_new (
  uid               text primary key,
  user_uid          text not null references users(uid) on delete cascade, -- Token owner
  organization_uid  text references organizations(uid) on delete cascade, -- Organization scope. NULL for global refresh tokens
  type              text not null check (type in ('pat', 'refresh', 'oauth_refresh', 'scim')), -- Token type: pat, session refresh, rotating OAuth refresh grant (client_id/scope/resource in properties), or scim (token of the identity provider of an organization, valid for its SCIM endpoints only)
  properties        text, -- Token metadata (e.g., name, scopes, IP restrictions)
  expires_at        text, -- Expiration timestamp. NULL means never expires
  last_active_at    text, -- Last time this token was used for authentication
  created_at        text not null default (datetime('now')),
  updated_at        text not null default (datetime('now')),
  deleted_at        text,
  token_hash        text, -- Lowercase hex SHA-256 of the token value; the value itself is never stored
  token             text -- Dropped by the server right after the migrations, see above
);

insert into user_tokens_new (
  uid, user_uid, organization_uid, type, properties,
  expires_at, last_active_at, created_at, updated_at, deleted_at, token_hash, token
)
select
  t.uid, t.user_uid, t.organization_uid, t.type, t.properties,
  t.expires_at, t.last_active_at, t.created_at, t.updated_at, t.deleted_at, t.token_hash,
  (select token from user_tokens as plain where plain.uid = t.uid)
from (select null as token) as missing
cross join (
  select uid, user_uid, organization_uid, type, properties,
    expires_at, last_active_at, created_at, updated_at, deleted_at, token_hash
  from user_tokens
) as t;

drop table user_tokens;
alter table user_tokens_new rename to user_tokens;

create index user_tokens_user_uid_idx on user_tokens (user_uid) where deleted_at is null;
create index user_tokens_expires_at_idx on user_tokens (expires_at) where deleted_at is null and expires_at is not null;
create unique index user_tokens_token_hash_idx on user_tokens (token_hash) where deleted_at is null;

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

-- ==========================================================================
-- SECTION: scim-addresses
-- ==========================================================================
-- scim_user_addresses: addresses that name a person of scim_users. They outlive the
-- account, so a removed person is recognized under a new one.
-- The rows of the existing scim_users are added by the server right after the
-- migrations (BackfillSCIMAddresses).
create table if not exists scim_user_addresses (
  scim_user_uid    text not null references scim_users(uid) on delete cascade, -- Person the address names
  organization_uid text not null references organizations(uid) on delete cascade, -- Organization of the person
  address          text not null, -- Lower case address without the +tag: SCIM userName, SCIM email or email of the linked account
  primary key (scim_user_uid, address)
);
create index if not exists idx_scim_user_addresses_org_address
  on scim_user_addresses (organization_uid, address);
