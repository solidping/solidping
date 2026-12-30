-- v0.81.0 — postgres down migration.
alter table teams drop column if exists scim_role;
alter table teams drop column if exists scim_external_id;
alter table teams drop column if exists scim_managed;
drop table if exists scim_users;
drop table if exists scim_connections;
alter table check_jobs drop column if exists revoked_lease_token;
alter table check_jobs drop column if exists lease_boot_id;
drop table if exists agent_boots;
