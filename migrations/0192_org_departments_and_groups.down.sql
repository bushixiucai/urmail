-- Revert W3 Organization Departments, Groups & Directory Visibility
DROP TABLE IF EXISTS identity.directory_settings;
DROP TABLE IF EXISTS identity.group_members;
DROP INDEX IF EXISTS identity.idx_identity_groups_alias_email;
DROP TABLE IF EXISTS identity.groups;
DROP TABLE IF EXISTS identity.department_members;
DROP TABLE IF EXISTS identity.departments;
