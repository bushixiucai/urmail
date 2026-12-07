DO $$
BEGIN
    IF to_regclass('public.audit_logs') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_audit_logs_mutation ON public.audit_logs;
    END IF;

    IF to_regclass('compliance.plugin_audit_logs') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_plugin_audit_logs_mutation ON compliance.plugin_audit_logs;
    END IF;

    IF to_regclass('compliance.read_audit_log') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS prevent_read_audit_log_mutation ON compliance.read_audit_log;
    END IF;
END;
$$;

DROP FUNCTION IF EXISTS public.urmail_prevent_audit_mutation();
