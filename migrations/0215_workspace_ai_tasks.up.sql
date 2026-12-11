-- The core owns task execution metadata and mailbox results. Model settings and
-- credentials stay in the provider package.
CREATE TABLE workspace.ai_task_defaults (
    task_type text PRIMARY KEY CHECK (task_type IN ('summary@1','translate@1','improve@1','draft@1','classify@1','risk@1')),
    app_id text NOT NULL CHECK (length(app_id) BETWEEN 2 AND 64)
);

-- Mailbox 0 holds the default budget used when no mailbox override exists.
-- A zero limit is unlimited. Never substitute the compiled defaults for an
-- existing encrypted v4 operator configuration until its limits are imported.
CREATE TABLE workspace.ai_budget_policies (
    tenant_id bigint NOT NULL DEFAULT 1,
    mailbox_id bigint NOT NULL CHECK (mailbox_id >= 0),
    calls bigint CHECK (calls >= 0),
    tokens bigint CHECK (tokens >= 0),
    cost_micros bigint CHECK (cost_micros >= 0),
    initialized boolean NOT NULL DEFAULT true,
    import_app_id text,
    PRIMARY KEY (tenant_id, mailbox_id)
);
INSERT INTO workspace.ai_budget_policies (tenant_id, mailbox_id, calls, tokens, cost_micros, initialized, import_app_id)
SELECT 1, 0, 200, 500000, 0, prior.id IS NULL, prior.id
FROM (VALUES(1)) AS seed(n) LEFT JOIN integration.plugins prior ON prior.id='urmail-ai';

CREATE TABLE workspace.ai_cloud_consents (
    tenant_id bigint NOT NULL DEFAULT 1,
    mailbox_id bigint NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    app_id text NOT NULL,
    granted boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, mailbox_id, app_id)
);

-- Counters are scoped to the UTC day of the original reservation, including
-- settlements after midnight. Personal use never spends the company balance.
CREATE TABLE workspace.ai_daily_usage (
    tenant_id bigint NOT NULL DEFAULT 1,
    mailbox_id bigint NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    usage_day date NOT NULL,
    payer text NOT NULL CHECK (payer IN ('company','personal')),
    calls bigint NOT NULL DEFAULT 0 CHECK (calls >= 0),
    tokens bigint NOT NULL DEFAULT 0 CHECK (tokens >= 0),
    cost_micros bigint NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    held_calls bigint NOT NULL DEFAULT 0 CHECK (held_calls >= 0),
    held_tokens bigint NOT NULL DEFAULT 0 CHECK (held_tokens >= 0),
    held_cost_micros bigint NOT NULL DEFAULT 0 CHECK (held_cost_micros >= 0),
    PRIMARY KEY (tenant_id, mailbox_id, usage_day, payer)
);

-- Message keys are opaque digests of mailbox-scoped source identities. An
-- empty head with suppression prevents notification redelivery from regenerating
-- a summary after its owner deletes it.
CREATE TABLE workspace.ai_summary_messages (
    tenant_id bigint NOT NULL DEFAULT 1,
    mailbox_id bigint NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    message_key text NOT NULL,
    source_folder text NOT NULL DEFAULT '',
    source_uid text NOT NULL DEFAULT '',
    source_validity text NOT NULL DEFAULT '',
    verify_after bigint NOT NULL DEFAULT 0,
    default_operation text NOT NULL DEFAULT '',
    suppressed boolean NOT NULL DEFAULT false,
    purged boolean NOT NULL DEFAULT false,
    generation bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, mailbox_id, message_key)
);

CREATE INDEX ai_summary_verify ON workspace.ai_summary_messages(tenant_id,mailbox_id,verify_after)
    WHERE source_uid<>'' AND NOT purged;

CREATE TABLE workspace.ai_operations (
    tenant_id bigint NOT NULL DEFAULT 1,
    mailbox_id bigint NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    operation_id text NOT NULL,
    request_hash text NOT NULL,
    task_type text NOT NULL,
    app_id text NOT NULL,
    config_revision text NOT NULL,
    locality text NOT NULL CHECK (locality IN ('local','cloud')),
    payer text NOT NULL CHECK (payer IN ('company','personal')),
    usage_day date NOT NULL,
    held_tokens bigint NOT NULL CHECK (held_tokens >= 0),
    held_cost_micros bigint NOT NULL CHECK (held_cost_micros >= 0),
    actual_tokens bigint NOT NULL DEFAULT 0 CHECK (actual_tokens >= 0),
    actual_cost_micros bigint NOT NULL DEFAULT 0 CHECK (actual_cost_micros >= 0),
    status text NOT NULL CHECK (status IN ('reserved','completed','uncertain','released')),
    dispatched boolean NOT NULL DEFAULT false,
    message_key text NOT NULL DEFAULT '',
    generation bigint NOT NULL DEFAULT 0,
    result_kind text NOT NULL CHECK (result_kind IN ('task','default','custom')),
    created_at bigint NOT NULL DEFAULT floor(extract(epoch FROM now()))::bigint,
    updated_at bigint NOT NULL DEFAULT floor(extract(epoch FROM now()))::bigint,
    PRIMARY KEY (tenant_id,mailbox_id,operation_id)
);
CREATE INDEX ai_operations_inflight ON workspace.ai_operations(updated_at) WHERE status IN ('uncertain','reserved');
CREATE INDEX ai_operations_mailbox ON workspace.ai_operations(tenant_id,mailbox_id,created_at DESC);

-- Content lives outside the metadata-only operation journal.
CREATE TABLE workspace.ai_task_results (
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    operation_id text NOT NULL,
    result jsonb NOT NULL CHECK (jsonb_typeof(result) = 'object'),
    PRIMARY KEY (tenant_id,mailbox_id,operation_id),
    FOREIGN KEY (tenant_id,mailbox_id,operation_id)
      REFERENCES workspace.ai_operations(tenant_id,mailbox_id,operation_id) ON DELETE CASCADE
);

-- v4 recorded only a boolean and timestamp, with no version identifying the
-- broadened application-level disclosure. Preserve the row, require fresh consent.
INSERT INTO workspace.ai_cloud_consents (tenant_id, mailbox_id, app_id, granted)
SELECT m.tenant_id,m.id,'urmail-ai',false
FROM integration.plugin_kv k JOIN public.mailboxes m ON k.key='consent:' || m.id::text
WHERE k.plugin_id='urmail-ai';

-- Parse only live UTC counters. A malformed current counter aborts the upgrade
-- instead of silently resetting spent quota.
INSERT INTO workspace.ai_daily_usage (tenant_id,mailbox_id,usage_day,payer,calls,tokens)
SELECT m.tenant_id,m.id,(now() AT TIME ZONE 'UTC')::date,'company',
       (convert_from(k.value,'UTF8')::jsonb->>'calls')::bigint,
       (convert_from(k.value,'UTF8')::jsonb->>'tokens')::bigint
FROM public.mailboxes m JOIN integration.plugin_kv k
  ON k.key='quota:' || m.id::text || ':' || to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD')
WHERE k.plugin_id='urmail-ai' AND (k.expires_at IS NULL OR k.expires_at>now());

-- The old mailbox verdict used a one-way folder fingerprint. Retain its exact
-- identity and expiry without inventing historical payer or cost information.
CREATE TABLE workspace.ai_imported_risk (
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    folder_hash text NOT NULL,
    source_validity text NOT NULL,
    source_uid text NOT NULL,
    result jsonb NOT NULL,
    updated_at timestamptz NOT NULL,
    expires_at timestamptz,
    PRIMARY KEY (tenant_id,mailbox_id,folder_hash,source_validity,source_uid)
);
WITH moved AS (
    DELETE FROM integration.plugin_kv k USING public.mailboxes m
    WHERE k.plugin_id='urmail-ai' AND split_part(k.key,':',2)=m.id::text
      AND k.key ~ '^phishing:[0-9]+:[0-9a-f]{24}:[0-9]+:[0-9]+$'
      AND (k.expires_at IS NULL OR k.expires_at>now())
    RETURNING m.tenant_id,m.id,k.key,k.value,k.updated_at,k.expires_at
)
INSERT INTO workspace.ai_imported_risk
SELECT tenant_id,id,split_part(key,':',3),split_part(key,':',4),split_part(key,':',5),
       convert_from(value,'UTF8')::jsonb,updated_at,expires_at FROM moved;

DO $$
DECLARE tbl text; role_name text;
BEGIN
  FOREACH tbl IN ARRAY ARRAY['ai_cloud_consents','ai_daily_usage','ai_summary_messages','ai_operations','ai_task_results','ai_imported_risk'] LOOP
    EXECUTE format('ALTER TABLE workspace.%I ENABLE ROW LEVEL SECURITY',tbl);
    EXECUTE format('CREATE POLICY mailbox_owner ON workspace.%I USING (
      tenant_id=nullif(current_setting(''urmail.tenant_id'',true),'''')::bigint
      AND mailbox_id=nullif(current_setting(''urmail.mailbox_id'',true),'''')::bigint)',tbl);
  END LOOP;
  ALTER TABLE workspace.ai_budget_policies ENABLE ROW LEVEL SECURITY;
  CREATE POLICY mailbox_or_default ON workspace.ai_budget_policies USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id IN (0, nullif(current_setting('urmail.mailbox_id', true), '')::bigint)
  );
  FOREACH role_name IN ARRAY ARRAY['urmail_app','urmail_platform','urmail_svc_workspace'] LOOP
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
      EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I',role_name);
      EXECUTE format('GRANT SELECT ON workspace.ai_task_defaults,workspace.ai_budget_policies TO %I',role_name);
      EXECUTE format('GRANT SELECT,INSERT,UPDATE,DELETE ON workspace.ai_cloud_consents,workspace.ai_daily_usage,workspace.ai_summary_messages,workspace.ai_operations,workspace.ai_task_results,workspace.ai_imported_risk TO %I',role_name);
      IF role_name='urmail_platform' THEN
        EXECUTE format('GRANT INSERT,UPDATE,DELETE ON workspace.ai_task_defaults,workspace.ai_budget_policies TO %I',role_name);
      END IF;
    END IF;
  END LOOP;
END $$;

-- Restore v5-only state from a prior downgrade. The v4 window may have
-- consumed additional company quota or revoked consent. The freshly imported
-- v4 counter wins when larger; grants for the old app require fresh disclosure.
DO $$
DECLARE tbl text;
BEGIN
  IF to_regnamespace('urmail_ai_0215_rollback') IS NULL THEN RETURN; END IF;
  FOREACH tbl IN ARRAY ARRAY['ai_task_defaults','ai_summary_messages','ai_operations','ai_task_results'] LOOP
    EXECUTE format('INSERT INTO workspace.%I SELECT * FROM urmail_ai_0215_rollback.%I',tbl,tbl);
  END LOOP;
  INSERT INTO workspace.ai_cloud_consents SELECT * FROM urmail_ai_0215_rollback.ai_cloud_consents
    WHERE app_id <> 'urmail-ai' ON CONFLICT DO NOTHING;
  INSERT INTO workspace.ai_budget_policies SELECT * FROM urmail_ai_0215_rollback.ai_budget_policies
    ON CONFLICT (tenant_id,mailbox_id) DO UPDATE SET calls=EXCLUDED.calls,tokens=EXCLUDED.tokens,
    cost_micros=EXCLUDED.cost_micros,initialized=EXCLUDED.initialized,import_app_id=EXCLUDED.import_app_id;
  INSERT INTO workspace.ai_daily_usage AS u SELECT * FROM urmail_ai_0215_rollback.ai_daily_usage
    ON CONFLICT (tenant_id,mailbox_id,usage_day,payer) DO UPDATE SET calls=greatest(u.calls,EXCLUDED.calls),
    tokens=greatest(u.tokens,EXCLUDED.tokens),cost_micros=greatest(u.cost_micros,EXCLUDED.cost_micros);
  FOREACH tbl IN ARRAY ARRAY['ai_task_results','ai_operations','ai_summary_messages',
      'ai_daily_usage','ai_cloud_consents','ai_budget_policies','ai_task_defaults'] LOOP
    EXECUTE format('DROP TABLE urmail_ai_0215_rollback.%I',tbl);
  END LOOP;
  DROP SCHEMA urmail_ai_0215_rollback;
END $$;

DO $$
DECLARE tbl text;
BEGIN
  FOREACH tbl IN ARRAY ARRAY['ai_cloud_consents','ai_daily_usage','ai_summary_messages','ai_operations','ai_task_results','ai_imported_risk'] LOOP
    EXECUTE format('ALTER TABLE workspace.%I FORCE ROW LEVEL SECURITY',tbl);
  END LOOP;
END $$;
