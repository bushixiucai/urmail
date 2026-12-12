DROP INDEX IF EXISTS compliance.compliance_plugin_audit_logs_acting_app_idx;
ALTER TABLE compliance.plugin_audit_logs
    DROP COLUMN IF EXISTS actor_kind,
    DROP COLUMN IF EXISTS on_behalf_of,
    DROP COLUMN IF EXISTS acting_app;
