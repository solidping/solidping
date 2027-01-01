-- Reverse of 072_v0_82_0.tx.up.sql.
alter table incident_publications drop column if exists audience_everyone;
alter table status_page_subscriber drop column if exists component_uids;
drop table if exists sso_refusals;
drop table if exists sso_identities;
drop table if exists sso_connections;
drop table if exists org_domains;
