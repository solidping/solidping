-- v0.81.0 — postgres down migration.
alter table teams drop column if exists scim_role;
alter table teams drop column if exists scim_external_id;
alter table teams drop column if exists scim_managed;
drop table if exists scim_user_addresses;
drop table if exists scim_users;
delete from user_tokens where type = 'scim';
alter table user_tokens drop constraint if exists user_tokens_type_check;
alter table user_tokens add constraint user_tokens_type_check
  check (type in ('pat', 'refresh', 'oauth_refresh'));
update users set deleted_at = now() where service_account_type is not null and deleted_at is null;
drop index if exists users_service_account_idx;
alter table users drop column if exists service_account_organization_uid;
alter table users drop column if exists service_account_type;
alter table check_jobs drop column if exists revoked_lease_token;
alter table check_jobs drop column if exists lease_boot_id;
drop table if exists agent_boots;
