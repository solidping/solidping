-- v0.81.0 — sqlite migration.
--
--   SECTION: agent-boots   agent_boots, check_jobs.lease_boot_id / revoked_lease_token (spec 2026-12-30-01)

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
