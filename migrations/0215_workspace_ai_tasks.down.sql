-- Only settled usage can be represented by the v4 counters.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspace.ai_operations WHERE status IN ('uncertain','reserved')) THEN
        RAISE EXCEPTION 'Resolve pending AI usage before downgrading';
    END IF;
END $$;

INSERT INTO integration.plugin_kv (plugin_id,key,value,updated_at)
SELECT 'urmail-ai','consent:' || mailbox_id::text,
       convert_to(jsonb_build_object('allow_cloud',granted,'updated_at',extract(epoch FROM now())::bigint)::text,'UTF8'),now()
FROM workspace.ai_cloud_consents WHERE app_id='urmail-ai'
ON CONFLICT (plugin_id,key) DO UPDATE SET value=EXCLUDED.value,updated_at=EXCLUDED.updated_at,expires_at=NULL;

INSERT INTO integration.plugin_kv (plugin_id,key,value,expires_at,updated_at)
SELECT 'urmail-ai','quota:' || mailbox_id::text || ':' || to_char(usage_day,'YYYY-MM-DD'),
       convert_to(jsonb_build_object('calls',calls,'tokens',tokens)::text,'UTF8'),now()+interval '48 hours',now()
FROM workspace.ai_daily_usage WHERE payer='company' AND usage_day=(now() AT TIME ZONE 'UTC')::date
ON CONFLICT (plugin_id,key) DO UPDATE SET value=EXCLUDED.value,updated_at=EXCLUDED.updated_at,expires_at=EXCLUDED.expires_at;

-- Return only live imported findings. A source purged during v5 has no row
-- here and its former plugin value was removed during the upgrade.
INSERT INTO integration.plugin_kv(plugin_id,key,value,updated_at,expires_at)
SELECT 'urmail-ai',concat_ws(':','phishing',mailbox_id,folder_hash,source_validity,source_uid),
       convert_to(result::text,'UTF8'),updated_at,expires_at FROM workspace.ai_imported_risk
WHERE expires_at IS NULL OR expires_at>now()
ON CONFLICT (plugin_id,key) DO UPDATE SET value=EXCLUDED.value,updated_at=EXCLUDED.updated_at,expires_at=EXCLUDED.expires_at;
DROP TABLE workspace.ai_imported_risk;

-- v4 allows a personal cloud key to bypass consent, including keys added
-- after rollback. Keep the old package disabled until that execution path
-- can enforce current grants. Preserve its configuration for a guarded reopen.
UPDATE integration.plugins SET enabled=false WHERE id='urmail-ai';

-- Results, deletion markers, personal usage and limits have no representation
-- in v4. Isolate them until 0215 is reapplied. Existing mailbox FKs still
-- cascade on account deletion while v4 is serving traffic.
CREATE SCHEMA urmail_ai_0215_rollback;
REVOKE ALL ON SCHEMA urmail_ai_0215_rollback FROM PUBLIC;
DO $$
DECLARE tbl text;
BEGIN
  FOREACH tbl IN ARRAY ARRAY['ai_task_results','ai_operations','ai_summary_messages',
      'ai_daily_usage','ai_cloud_consents','ai_budget_policies','ai_task_defaults'] LOOP
    EXECUTE format('ALTER TABLE workspace.%I SET SCHEMA urmail_ai_0215_rollback',tbl);
  END LOOP;
END $$;
