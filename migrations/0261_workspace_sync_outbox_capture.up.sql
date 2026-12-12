-- M5 (2.12.0)：出站队列与捕获触发器（设计 §4.2、§8）。
-- 捕获只在「可写链路」上入队；产生该变更的链路（urmail.dav_source_id = 链路 id）被跳过，避免回环。

CREATE TABLE workspace.sync_outbox (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id         bigint NOT NULL,
    mailbox_id        bigint NOT NULL,
    source_id         bigint NOT NULL,
    kind              text   NOT NULL CHECK (kind IN ('calendar', 'contacts')),
    local_id          bigint NOT NULL,
    op_hint           text   NOT NULL CHECK (op_hint IN ('upsert', 'delete')),
    local_version     bigint NOT NULL,
    dirty_gen         bigint NOT NULL DEFAULT 1,
    status            text   NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'inflight', 'retry', 'held', 'dead')),
    attempts          integer NOT NULL DEFAULT 0,
    next_attempt_at   timestamptz NOT NULL DEFAULT now(),
    not_before        timestamptz NOT NULL DEFAULT now(),
    inflight_intent   jsonb,
    idempotency_key   uuid NOT NULL DEFAULT gen_random_uuid(),
    hold_reason       text NOT NULL DEFAULT '',
    confirm_ids       bigint[] NOT NULL DEFAULT '{}' CHECK (cardinality(confirm_ids) <= 20),
    notify_plan       jsonb,
    last_error_code   text NOT NULL DEFAULT '',
    first_enqueued_at timestamptz NOT NULL DEFAULT now(),
    last_enqueued_at  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE,
    UNIQUE (source_id, kind, local_id)
);

CREATE INDEX sync_outbox_due ON workspace.sync_outbox (source_id, next_attempt_at)
    WHERE status IN ('pending', 'retry');
CREATE INDEX sync_outbox_dead ON workspace.sync_outbox (tenant_id, mailbox_id)
    WHERE status IN ('dead', 'held');

ALTER TABLE workspace.sync_outbox ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON workspace.sync_outbox
    USING (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
    ) WITH CHECK (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
    );

DO $$
DECLARE role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.sync_outbox TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE workspace.sync_outbox_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END $$;

-- 占位策略函数：0265 以 CREATE OR REPLACE 换成读取 workspace.sync_policy 的版本（缺行回落同样的默认值）。
-- 在中间迁移版本上写测试时以占位版本为准。
-- 这些函数仅供触发器（属主 urmail_migrate 的 SECURITY DEFINER 函数）调用，不对其他角色开放执行权限。
CREATE FUNCTION workspace.sync_delete_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 600 $$;

CREATE FUNCTION workspace.sync_notify_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 120 $$;

-- 出站积压上限（§4.3，默认 5000）；非冻结名的内部辅助函数，供 0262 的放行触发器读取。
CREATE FUNCTION workspace.sync_max_pending(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 5000 $$;

REVOKE EXECUTE ON FUNCTION workspace.sync_delete_grace(bigint) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION workspace.sync_notify_grace(bigint) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION workspace.sync_max_pending(bigint) FROM PUBLIC;

-- 捕获触发器：只捕获 INSERT / UPDATE（软删除即 UPDATE deleted_at）。按「多链路循环」写成：
-- GA 因唯一索引只会命中 0 或 1 行；放开多辐射（2.12.x）时本函数无需改动。
-- 条目被移到另一集合时，旧集合所在链路也会收到一条 delete 提示（引擎以当前行为准）。
CREATE FUNCTION workspace.sync_capture() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$
DECLARE
    k       text;
    coll    bigint;
    prev    bigint;
    writer  bigint := nullif(current_setting('urmail.dav_source_id', true), '')::bigint;
    confirm bigint := nullif(current_setting('urmail.sync_confirm_id', true), '')::bigint;
    src     record;
    hint    text;
    grace   integer;
BEGIN
    IF TG_TABLE_NAME = 'mailbox_events' THEN
        k := 'calendar';
        coll := NEW.calendar_id;
        IF TG_OP = 'UPDATE' THEN prev := OLD.calendar_id; END IF;
    ELSE
        k := 'contacts';
        coll := NEW.addressbook_id;
        IF TG_OP = 'UPDATE' THEN prev := OLD.addressbook_id; END IF;
    END IF;
    IF prev IS NOT DISTINCT FROM coll THEN prev := NULL; END IF;

    FOR src IN
        SELECT s.id, s.direction, (s.collection_id = coll) AS is_current
          FROM workspace.dav_sources s
         WHERE s.kind = k AND s.revoked_at IS NULL
           AND (s.collection_id = coll OR (prev IS NOT NULL AND s.collection_id = prev))
    LOOP
        -- 回环抑制（SY-08）：跳过「产生该变更的链路」；只读镜像不入队。
        CONTINUE WHEN src.direction = 'pull' OR writer = src.id;
        IF NOT src.is_current OR NEW.deleted_at IS NOT NULL THEN
            hint := 'delete';
        ELSE
            hint := 'upsert';
        END IF;
        IF hint = 'delete' THEN
            grace := workspace.sync_delete_grace(NEW.tenant_id);
        ELSIF confirm IS NOT NULL THEN
            grace := workspace.sync_notify_grace(NEW.tenant_id);
        ELSE
            grace := 8;
        END IF;
        INSERT INTO workspace.sync_outbox(tenant_id, mailbox_id, source_id, kind, local_id, op_hint,
                                          local_version, not_before, status, confirm_ids)
        VALUES (NEW.tenant_id, NEW.mailbox_id, src.id, k, NEW.id, hint, NEW.version,
                now() + make_interval(secs => grace), 'pending',
                CASE WHEN confirm IS NULL THEN '{}'::bigint[] ELSE ARRAY[confirm] END)
        ON CONFLICT (source_id, kind, local_id) DO UPDATE
           SET op_hint = EXCLUDED.op_hint,
               local_version = EXCLUDED.local_version,
               dirty_gen = workspace.sync_outbox.dirty_gen + 1,
               last_enqueued_at = now(),
               -- 窗口只会被后续编辑顺延，不会缩短
               not_before = GREATEST(EXCLUDED.not_before, workspace.sync_outbox.not_before),
               -- 至多保留 20 枚，仅用于审计；不据此放行
               confirm_ids = (SELECT COALESCE(array_agg(u.x), '{}'::bigint[])
                                FROM (SELECT DISTINCT d.x
                                        FROM unnest((workspace.sync_outbox.confirm_ids || EXCLUDED.confirm_ids)[1:20]) AS d(x)) u),
               status = CASE WHEN workspace.sync_outbox.status IN ('inflight', 'held', 'dead')
                             THEN workspace.sync_outbox.status ELSE 'pending' END;
    END LOOP;
    RETURN NULL;
END
$$;

REVOKE EXECUTE ON FUNCTION workspace.sync_capture() FROM PUBLIC;

-- UPDATE 触发器的 WHEN 条件是必须的：提醒 worker 周期更新 reminder_scanned_at（不 bump version），
-- 以及存量墓碑打标只改 trashed_by / purge_after，都不能触发推送。
CREATE TRIGGER sync_capture_events_ins AFTER INSERT ON public.mailbox_events
    FOR EACH ROW EXECUTE FUNCTION workspace.sync_capture();
CREATE TRIGGER sync_capture_events_upd AFTER UPDATE ON public.mailbox_events
    FOR EACH ROW WHEN (OLD.version IS DISTINCT FROM NEW.version OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
    EXECUTE FUNCTION workspace.sync_capture();
CREATE TRIGGER sync_capture_contacts_ins AFTER INSERT ON public.mailbox_contacts
    FOR EACH ROW EXECUTE FUNCTION workspace.sync_capture();
CREATE TRIGGER sync_capture_contacts_upd AFTER UPDATE ON public.mailbox_contacts
    FOR EACH ROW WHEN (OLD.version IS DISTINCT FROM NEW.version OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
    EXECUTE FUNCTION workspace.sync_capture();
