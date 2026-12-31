-- v0.82.0 — sqlite migration.
--
--   SECTION: org-sso   org_domains, org_sso_connections, org_sso_identities, org_sso_refusals (spec 2026-12-31-01)

-- ==========================================================================
-- SECTION: org-sso
-- ==========================================================================
-- org_domains: mail domains an organization proves it owns with a DNS TXT record.
create table if not exists org_domains (
  uid               text primary key,
  organization_uid  text not null references organizations(uid) on delete cascade,
  domain            text not null check (domain = lower(domain)), -- Lower case, in punycode. Exact: a subdomain is another row
  token             text not null, -- Value expected in the TXT record of _solidping-challenge.<domain>. Public, never changes
  verified_at       text, -- When the record was found. NULL while it was not, or once the domain is lost
  managed_at        text, -- When the organization started to manage the accounts of the domain, which then only sign in with its connection. NULL when it does not
  last_checked_at   text, -- Last DNS lookup. NULL before the first one
  last_check_result text check (last_check_result in ('found', 'missing', 'mismatch', 'error')), -- Outcome of the last lookup: found, missing (no record), mismatch (another value) or error (DNS failure)
  failing_since     text, -- First failed daily check in a row of a verified domain. NULL while the record is found
  warned_at         text, -- When the owners were told that the record is gone. NULL while it is found
  created_at        text not null default (datetime('now')),
  updated_at        text not null default (datetime('now')),
  constraint org_domains_managed_check check (managed_at is null or verified_at is not null)
);
create unique index if not exists uq_org_domains_org_domain on org_domains (organization_uid, domain);
create unique index if not exists uq_org_domains_verified on org_domains (domain) where verified_at is not null;

-- org_sso_connections: OpenID Connect identity provider of an organization. One per organization.
create table if not exists org_sso_connections (
  uid                 text primary key,
  organization_uid    text not null references organizations(uid) on delete cascade,
  name                text not null, -- Name shown on the sign-in page
  settings            text, -- Live settings, as JSON: preset, issuer, clientId, scopes, emailClaim, nameClaim, secretExpiresOn. NULL until a first draft was tested and activated: nobody can sign in
  client_secret       text, -- Live client secret, sealed with the data key of the organization. NULL when settings is
  draft_settings      text, -- Settings being prepared, in the shape of settings. They replace the live ones once tested. NULL when there is no change in progress
  draft_client_secret text, -- Client secret being prepared, sealed the same way. NULL when the draft keeps the live one
  draft_tested_at     text, -- Last test sign-in that succeeded with the draft as it is. NULL when it was not tested, or changed since
  secret_reminded_at  text, -- Last email telling the owners that the live secret expires. NULL when none was sent for this secret
  join_role           text not null default 'user' check (join_role in ('viewer', 'user')), -- Role of the people who join by signing in
  join_mode           text not null default 'auto' check (join_mode in ('auto', 'approval')), -- First sign-in of a person of the domain: auto (they join) or approval (they ask an admin)
  created_at          text not null default (datetime('now')),
  updated_at          text not null default (datetime('now'))
);
create unique index if not exists uq_org_sso_connections_org on org_sso_connections (organization_uid);

-- org_sso_identities: links an account to a person of the identity provider of an
-- organization. Separate from user_providers, which is for the providers of the server.
create table if not exists org_sso_identities (
  uid             text primary key,
  connection_uid  text not null references org_sso_connections(uid) on delete cascade, -- Connection the person signs in with. The links are deleted when its issuer or client ID changes
  user_uid        text not null references users(uid) on delete cascade, -- Account the person opens
  subject         text not null, -- OIDC sub claim, unique at one issuer only
  email           text not null, -- Address the provider gave at the last sign-in
  last_sign_in_at text not null default (datetime('now')), -- Last sign-in with the connection
  created_at      text not null default (datetime('now')),
  updated_at      text not null default (datetime('now'))
);
create unique index if not exists uq_org_sso_identities_subject on org_sso_identities (connection_uid, subject);
create unique index if not exists uq_org_sso_identities_user on org_sso_identities (connection_uid, user_uid);
create index if not exists org_sso_identities_user_idx on org_sso_identities (user_uid);

-- org_sso_refusals: last refused sign-ins of a connection, for the owners. Capped at 20 per connection.
create table if not exists org_sso_refusals (
  uid            text primary key,
  connection_uid text not null references org_sso_connections(uid) on delete cascade,
  reference      text not null, -- Short code shown to the person who was refused, to give to their administrator
  reason         text not null, -- Machine code of the refusal, e.g. EMAIL_MISSING, EMAIL_OUTSIDE_DOMAINS, SECRET_REFUSED
  email          text, -- Address the provider gave. NULL when it gave none
  detail         text, -- What the administrator needs to fix it, such as the error of the provider. Never a token nor a secret
  created_at     text not null default (datetime('now'))
);
create index if not exists org_sso_refusals_connection_idx on org_sso_refusals (connection_uid, created_at desc);
