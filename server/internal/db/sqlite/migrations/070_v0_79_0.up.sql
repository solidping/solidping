-- v0.79.0 — SQLite migration.
--
--   SECTION: open-ended-maintenance-windows   maintenance_windows.end_at nullable

-- ==========================================================================
-- SECTION: open-ended-maintenance-windows
-- ==========================================================================
-- One-time (recurrence = 'none') maintenance windows may now be open-ended
-- (issue #1877): NULL end_at means "runs until ended manually", e.g. via the
-- "End now" action. The existing check (end_at > start_at) already admits NULL
-- (SQL three-valued logic: a comparison with NULL is not false), so only the
-- NOT NULL constraint is dropped. Recurring windows keep requiring an end.
--
-- SQLite cannot alter a column's nullability in place, so the table is rebuilt
-- with the established *_new pattern. The rebuild needs autocommit for the
-- PRAGMA statements (same technique and same FK rationale as
-- 005_v0_4_0.up.sql / 010_v0_10_0.up.sql), hence the plain (non-.tx) file.

PRAGMA foreign_keys=OFF;

--bun:split

create table maintenance_windows_new (
  uid               text primary key,
  organization_uid  text not null references organizations(uid) on delete cascade, -- Owning organization
  title             text not null, -- Maintenance window title shown in notifications and status pages
  description       text, -- Detailed description of the planned maintenance
  start_at          text not null, -- When the maintenance window begins
  end_at            text, -- When the maintenance window ends. NULL means open-ended (runs until ended manually, one-time windows only)
  recurrence        text not null default 'none' check (recurrence in ('none', 'daily', 'weekly', 'monthly')), -- Recurrence pattern
  recurrence_end    text, -- When the recurring schedule stops. NULL means indefinite
  slug              varchar(100), -- Optional, per-org-unique manifest key `sp apply` matches on; NULL for dashboard-created windows
  managed_by        varchar(255), -- Manifest name owning the row; NULL for dashboard-created windows
  created_by        text, -- Identifier of the user or system that created this window
  created_at        text not null default (datetime('now')),
  updated_at        text not null default (datetime('now')),
  deleted_at        text,
  notify_subscribers boolean not null default 0, -- Notify the subscribers of the selected pages once, at publication
  subscribers_notified_at text, -- When subscribers were notified; NULL = not yet
  check (end_at > start_at)
);

insert into maintenance_windows_new (
  uid, organization_uid, title, description, start_at, end_at, recurrence,
  recurrence_end, slug, managed_by, created_by, created_at, updated_at,
  deleted_at, notify_subscribers, subscribers_notified_at
)
select
  uid, organization_uid, title, description, start_at, end_at, recurrence,
  recurrence_end, slug, managed_by, created_by, created_at, updated_at,
  deleted_at, notify_subscribers, subscribers_notified_at
from maintenance_windows;

drop table maintenance_windows;
alter table maintenance_windows_new rename to maintenance_windows;

create index idx_mw_org on maintenance_windows (organization_uid) where deleted_at is null;
create index idx_mw_active on maintenance_windows (organization_uid, start_at, end_at) where deleted_at is null;
create unique index idx_maintenance_windows_org_slug
    on maintenance_windows (organization_uid, slug)
    where slug is not null and deleted_at is null;

--bun:split

PRAGMA foreign_keys=ON;
