-- v0.81.0 — sqlite down migration.
alter table check_jobs drop column revoked_lease_token;
alter table check_jobs drop column lease_boot_id;
drop table if exists agent_boots;
