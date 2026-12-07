-- Prevent UPDATE or DELETE on immutable audit log tables.
CREATE OR REPLACE FUNCTION public.urmail_prevent_audit_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'audit log rows are immutable';
END;
$$;

DO $$
BEGIN
    IF to_regclass('public.audit_logs') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_audit_logs_mutation ON public.audit_logs;
        CREATE TRIGGER prevent_audit_logs_mutation
            BEFORE UPDATE OR DELETE ON public.audit_logs
            FOR EACH ROW
            EXECUTE FUNCTION public.urmail_prevent_audit_mutation();
    END IF;

    IF to_regclass('compliance.plugin_audit_logs') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_plugin_audit_logs_mutation ON compliance.plugin_audit_logs;
        CREATE TRIGGER prevent_plugin_audit_logs_mutation
            BEFORE UPDATE OR DELETE ON compliance.plugin_audit_logs
            FOR EACH ROW
            EXECUTE FUNCTION public.urmail_prevent_audit_mutation();
    END IF;

    IF to_regclass('compliance.read_audit_log') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_read_audit_log_mutation ON compliance.read_audit_log;
        CREATE TRIGGER prevent_read_audit_log_mutation
            BEFORE UPDATE OR DELETE ON compliance.read_audit_log
            FOR EACH ROW
            EXECUTE FUNCTION public.urmail_prevent_audit_mutation();
    END IF;
END;
$$;
