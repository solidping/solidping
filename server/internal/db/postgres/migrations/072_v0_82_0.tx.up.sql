-- v0.82.0 — postgres migration.
--
--   SECTION: sso   org_domains, sso_connections, sso_identities, sso_refusals (spec 2026-12-31-01)
--   SECTION: component-subscriptions   status_page_subscriber.component_uids (spec 2027-01-01-07)

-- ==========================================================================
-- SECTION: sso
-- ==========================================================================
create table if not exists org_domains (
  uid               uuid        primary key default gen_random_uuid(),
  organization_uid  uuid        not null references organizations(uid) on delete cascade,
  domain            text        not null check (domain = lower(domain)),
  token             text        not null,
  verified_at       timestamptz,
  managed_at        timestamptz,
  last_checked_at   timestamptz,
  last_check_result text        check (last_check_result in ('found', 'missing', 'mismatch', 'error')),
  failing_since     timestamptz,
  warned_at         timestamptz,
  created_at        timestamptz not null default now(),
  updated_at        timestamptz not null default now(),
  constraint org_domains_managed_check check (managed_at is null or verified_at is not null)
);
comment on table org_domains is 'Mail domains an organization proves it owns with a DNS TXT record.';
comment on column org_domains.domain is 'Domain name in lower case and in punycode. Exact: a subdomain is another row.';
comment on column org_domains.token is 'Value expected in the TXT record of _solidping-challenge.<domain>. Public, never changes.';
comment on column org_domains.verified_at is 'When the record was found. NULL while it was not, or once the domain is lost.';
comment on column org_domains.managed_at is 'When the organization started to manage the accounts of the domain, which then only sign in with its connection. NULL when it does not.';
comment on column org_domains.last_checked_at is 'Last DNS lookup. NULL before the first one.';
comment on column org_domains.last_check_result is 'Outcome of the last lookup: found, missing (no record), mismatch (another value) or error (DNS failure). NULL before the first one.';
comment on column org_domains.failing_since is 'First failed daily check in a row of a verified domain. NULL while the record is found.';
comment on column org_domains.warned_at is 'When the owners were told that the record is gone. NULL while it is found.';
create unique index if not exists uq_org_domains_org_domain on org_domains (organization_uid, domain);
create unique index if not exists uq_org_domains_verified on org_domains (domain) where verified_at is not null;

create table if not exists sso_connections (
  uid                 uuid        primary key default gen_random_uuid(),
  organization_uid    uuid        references organizations(uid) on delete cascade,
  name                text        not null,
  settings            jsonb,
  client_secret       text,
  draft_settings      jsonb,
  draft_client_secret text,
  draft_tested_at     timestamptz,
  secret_reminded_at  timestamptz,
  join_role           text        not null default 'user' check (join_role in ('viewer', 'user')),
  join_mode           text        not null default 'auto' check (join_mode in ('auto', 'approval')),
  provider_two_factor boolean     not null default false,
  created_at          timestamptz not null default now(),
  updated_at          timestamptz not null default now()
);
comment on table sso_connections is 'OpenID Connect identity providers: one per organization, and one for the whole server.';
comment on column sso_connections.organization_uid is 'Organization the provider belongs to: it only signs in the accounts of its verified domains. NULL for the provider of the server, which signs in any account.';
comment on column sso_connections.name is 'Name shown on the sign-in page.';
comment on column sso_connections.settings is 'Live settings: preset, issuer, clientId, scopes, emailClaim, nameClaim, secretExpiresOn; for the server also avatarClaim, groupsClaim, superAdminGroups, orgAdminGroups. NULL until a first draft was tested and activated: nobody can sign in.';
comment on column sso_connections.client_secret is 'Live client secret, sealed with the data key of the organization, or of the system for the server. NULL when settings is.';
comment on column sso_connections.draft_settings is 'Settings being prepared, in the shape of settings. They replace the live ones once tested. NULL when there is no change in progress.';
comment on column sso_connections.draft_client_secret is 'Client secret being prepared, sealed the same way. NULL when the draft keeps the live one.';
comment on column sso_connections.draft_tested_at is 'Last test sign-in that succeeded with the draft as it is. NULL when it was not tested, or changed since.';
comment on column sso_connections.secret_reminded_at is 'Last email saying that the live secret expires. NULL when none was sent for this secret.';
comment on column sso_connections.join_role is 'Role of the people who join the organization by signing in: viewer or user. Not used for the server.';
comment on column sso_connections.join_mode is 'What the first sign-in of a person of a verified domain does: auto (they join) or approval (they ask an admin). Not used for the server.';
comment on column sso_connections.provider_two_factor is 'The provider asks for a second factor: signing in with it meets the two-factor requirement of the organization. Declared by an owner, SolidPing cannot check it. Not used for the server.';
create unique index if not exists uq_sso_connections_org on sso_connections (organization_uid);
create unique index if not exists uq_sso_connections_server on sso_connections ((organization_uid is null)) where organization_uid is null;

create table if not exists sso_identities (
  uid             uuid        primary key default gen_random_uuid(),
  connection_uid  uuid        not null references sso_connections(uid) on delete cascade,
  user_uid        uuid        not null references users(uid) on delete cascade,
  subject         text        not null,
  email           text        not null,
  confirmed_at    timestamptz,
  last_sign_in_at timestamptz not null default now(),
  created_at      timestamptz not null default now(),
  updated_at      timestamptz not null default now()
);
comment on table sso_identities is 'Links an account to a person of an OpenID Connect provider. The other providers use user_providers.';
comment on column sso_identities.connection_uid is 'Connection the person signs in with. The links are deleted when its issuer or client ID changes.';
comment on column sso_identities.user_uid is 'Account the person opens.';
comment on column sso_identities.subject is 'OIDC sub claim, unique at one issuer only.';
comment on column sso_identities.email is 'Address the provider gave at the last sign-in.';
comment on column sso_identities.confirmed_at is 'When the holder of the account confirmed the link, needed outside the verified domains of the organization. NULL for a link the domain vouches for.';
comment on column sso_identities.last_sign_in_at is 'Last sign-in with the connection.';
create unique index if not exists uq_sso_identities_subject on sso_identities (connection_uid, subject);
create unique index if not exists uq_sso_identities_user on sso_identities (connection_uid, user_uid);
create index if not exists sso_identities_user_idx on sso_identities (user_uid);

create table if not exists sso_refusals (
  uid            uuid        primary key default gen_random_uuid(),
  connection_uid uuid        not null references sso_connections(uid) on delete cascade,
  reference      text        not null,
  reason         text        not null,
  email          text,
  detail         text,
  created_at     timestamptz not null default now()
);
comment on table sso_refusals is 'Last refused sign-ins of a connection, for whoever manages it. Capped at 20 per connection.';
comment on column sso_refusals.reference is 'Short code shown to the person who was refused, to give to their administrator.';
comment on column sso_refusals.reason is 'Machine code of the refusal, e.g. EMAIL_MISSING, EMAIL_OUTSIDE_DOMAINS, SECRET_REFUSED.';
comment on column sso_refusals.email is 'Address the provider gave. NULL when it gave none.';
comment on column sso_refusals.detail is 'What the administrator needs to fix it, such as the error of the provider. Never a token nor a secret. NULL when the reason says it all.';
create index if not exists sso_refusals_connection_idx on sso_refusals (connection_uid, created_at desc);

-- ==========================================================================
-- SECTION: component-subscriptions
-- ==========================================================================
alter table status_page_subscriber add column if not exists component_uids jsonb
  check (component_uids is null or (scope = 'page' and jsonb_typeof(component_uids) = 'array'));
comment on column status_page_subscriber.component_uids is 'Components (status_page_resources) the subscriber follows, as a JSON array of UIDs. NULL: the whole page, components added later included. Empty, or only UIDs that left the page: no component. A deleted component leaves its UID in the list, which is ignored.';
alter table incident_publications add column if not exists audience_everyone boolean not null default false;
comment on column incident_publications.audience_everyone is 'Set when a component the publication affected was deleted: its impact rows are gone with it, so the next messages go to every subscriber of the page instead of the followers of the components left.';
