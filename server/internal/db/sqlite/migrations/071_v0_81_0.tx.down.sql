-- v0.81.0 — sqlite down migration.
alter table teams drop column scim_role;
alter table teams drop column scim_external_id;
alter table teams drop column scim_managed;
drop table if exists scim_users;
drop table if exists scim_connections;
alter table check_jobs drop column revoked_lease_token;
alter table check_jobs drop column lease_boot_id;
drop table if exists agent_boots;
