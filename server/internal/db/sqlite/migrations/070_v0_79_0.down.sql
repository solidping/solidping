-- v0.79.0 — SQLite down migration.
--
-- Lossy by design: open-ended windows (NULL end_at) cannot keep their NULL
-- under the restored NOT NULL constraint, so each one gets end_at = start_at
-- + 1 second (the shortest representable window) before the table is rebuilt.
-- The rebuilt value keeps the stored RFC 3339 UTC shape (fractional seconds
-- via %f) and is strictly after start_at, satisfying the table's check.

PRAGMA foreign_keys=OFF;

--bun:split

create table maintenance_windows_new (
  uid               text primary key,
  organization_uid  text not null references organizations(uid) on delete cascade, -- Owning organization
  title             text not null, -- Maintenance window title shown in notifications and status pages
  description       text, -- Detailed description of the planned maintenance
  start_at          text not null, -- When the maintenance window begins
  end_at            text not null, -- When the maintenance window ends. Must be after start_at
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
  uid, organization_uid, title, description, start_at,
  coalesce(end_at, strftime('%Y-%m-%dT%H:%M:%fZ', substr(start_at, 1, 19), '+1 second')), recurrence,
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
