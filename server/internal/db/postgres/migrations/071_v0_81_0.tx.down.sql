-- v0.81.0 — postgres down migration.
alter table check_jobs drop column if exists revoked_lease_token;
alter table check_jobs drop column if exists lease_boot_id;
drop table if exists agent_boots;
