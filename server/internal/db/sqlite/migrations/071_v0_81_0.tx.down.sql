-- v0.81.0 — sqlite down migration.
alter table teams drop column scim_role;
alter table teams drop column scim_external_id;
alter table teams drop column scim_managed;
drop table if exists scim_user_addresses;
drop table if exists scim_users;
-- The wider type check of user_tokens stays, and so does
-- service_account_organization_uid: SQLite cannot drop a column that carries a
-- foreign key.
delete from user_tokens where type = 'scim';
update users set deleted_at = datetime('now') where service_account_type is not null and deleted_at is null;
drop index if exists users_service_account_idx;
alter table users drop column service_account_type;
alter table check_jobs drop column revoked_lease_token;
alter table check_jobs drop column lease_boot_id;
drop table if exists agent_boots;
