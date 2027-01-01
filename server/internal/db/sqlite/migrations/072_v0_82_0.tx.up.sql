-- v0.82.0 — sqlite migration.
--
--   SECTION: sso   org_domains, sso_connections, sso_identities, sso_refusals (spec 2026-12-31-01)
--   SECTION: component-subscriptions   status_page_subscriber.component_uids (spec 2027-01-01-07)

-- ==========================================================================
-- SECTION: sso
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

-- sso_connections: OpenID Connect identity providers, one per organization and one for the whole server.
create table if not exists sso_connections (
  uid                 text primary key,
  organization_uid    text references organizations(uid) on delete cascade, -- Organization the provider belongs to: it only signs in the accounts of its verified domains. NULL for the provider of the server, which signs in any account
  name                text not null, -- Name shown on the sign-in page
  settings            text, -- Live settings, as JSON: preset, issuer, clientId, scopes, emailClaim, nameClaim, secretExpiresOn; for the server also avatarClaim, groupsClaim, superAdminGroups, orgAdminGroups. NULL until a first draft was tested and activated: nobody can sign in
  client_secret       text, -- Live client secret, sealed with the data key of the organization, or of the system for the server. NULL when settings is
  draft_settings      text, -- Settings being prepared, in the shape of settings. They replace the live ones once tested. NULL when there is no change in progress
  draft_client_secret text, -- Client secret being prepared, sealed the same way. NULL when the draft keeps the live one
  draft_tested_at     text, -- Last test sign-in that succeeded with the draft as it is. NULL when it was not tested, or changed since
  secret_reminded_at  text, -- Last email saying that the live secret expires. NULL when none was sent for this secret
  join_role           text not null default 'user' check (join_role in ('viewer', 'user')), -- Role of the people who join the organization by signing in. Not used for the server
  join_mode           text not null default 'auto' check (join_mode in ('auto', 'approval')), -- First sign-in of a person of a verified domain: auto (they join) or approval (they ask an admin). Not used for the server
  provider_two_factor boolean not null default false, -- The provider asks for a second factor: signing in with it meets the two-factor requirement of the organization. Declared by an owner. Not used for the server
  created_at          text not null default (datetime('now')),
  updated_at          text not null default (datetime('now'))
);
create unique index if not exists uq_sso_connections_org on sso_connections (organization_uid);
create unique index if not exists uq_sso_connections_server on sso_connections ((organization_uid is null)) where organization_uid is null;

-- sso_identities: links an account to a person of an OpenID Connect provider.
-- The other providers use user_providers.
create table if not exists sso_identities (
  uid             text primary key,
  connection_uid  text not null references sso_connections(uid) on delete cascade, -- Connection the person signs in with. The links are deleted when its issuer or client ID changes
  user_uid        text not null references users(uid) on delete cascade, -- Account the person opens
  subject         text not null, -- OIDC sub claim, unique at one issuer only
  email           text not null, -- Address the provider gave at the last sign-in
  confirmed_at    text, -- When the holder of the account confirmed the link, needed outside the verified domains of the organization. NULL for a link the domain vouches for
  last_sign_in_at text not null default (datetime('now')), -- Last sign-in with the connection
  created_at      text not null default (datetime('now')),
  updated_at      text not null default (datetime('now'))
);
create unique index if not exists uq_sso_identities_subject on sso_identities (connection_uid, subject);
create unique index if not exists uq_sso_identities_user on sso_identities (connection_uid, user_uid);
create index if not exists sso_identities_user_idx on sso_identities (user_uid);

-- sso_refusals: last refused sign-ins of a connection, for whoever manages it. Capped at 20 per connection.
create table if not exists sso_refusals (
  uid            text primary key,
  connection_uid text not null references sso_connections(uid) on delete cascade,
  reference      text not null, -- Short code shown to the person who was refused, to give to their administrator
  reason         text not null, -- Machine code of the refusal, e.g. EMAIL_MISSING, EMAIL_OUTSIDE_DOMAINS, SECRET_REFUSED
  email          text, -- Address the provider gave. NULL when it gave none
  detail         text, -- What the administrator needs to fix it, such as the error of the provider. Never a token nor a secret
  created_at     text not null default (datetime('now'))
);
create index if not exists sso_refusals_connection_idx on sso_refusals (connection_uid, created_at desc);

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
