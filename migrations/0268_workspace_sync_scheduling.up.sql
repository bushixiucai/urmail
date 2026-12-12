-- M5 (2.12.0)：调度（Q1=C）——确认令牌、外发账本、本地备注、映射分类列与「调度确认守卫」触发器（设计 §4.10、§15.2.4）。

-- 映射增加事件分类（引擎每次拉取 / describe 后维护；守卫触发器不依赖这些列，仅用于 UI 与查询）。
ALTER TABLE workspace.dav_source_items
    ADD COLUMN sched_class text NOT NULL DEFAULT 'personal'
        CONSTRAINT dav_source_items_sched_class_check CHECK (sched_class IN ('personal', 'organizer', 'attendee', 'foreign')),
    -- 稳定码：'' | GROUP | UNPATCHABLE | TOO_MANY_ATTENDEES | TOO_MANY_OVERRIDES | FOREIGN | SCHED_DISABLED | SCHED_LOCKED
    --        | DELEGATED | RESOURCE_ATTENDEE | ITEM_ACL
    ADD COLUMN lock_reason text NOT NULL DEFAULT ''
        CONSTRAINT dav_source_items_lock_reason_check CHECK (length(lock_reason) <= 32),
    ADD COLUMN attendee_count smallint NOT NULL DEFAULT 0;

-- 链路级调度状态（§15.2.3）：upstream_scheduling 与 self_addresses 存于 capabilities.scheduling。
ALTER TABLE workspace.dav_sources
    ADD COLUMN sched_lock text NOT NULL DEFAULT ''
        CONSTRAINT dav_sources_sched_lock_check CHECK (sched_lock IN ('', 'NOTIFY_BREAKER', 'DOUBLE_SEND_SUSPECTED', 'ADMIN')),
    ADD COLUMN sched_unverified boolean NOT NULL DEFAULT false,
    ADD COLUMN sched_evidence_misses smallint NOT NULL DEFAULT 0
        CONSTRAINT dav_sources_sched_evidence_misses_check CHECK (sched_evidence_misses BETWEEN 0 AND 100);

-- 确认令牌。令牌明文只在预览响应里出现一次，库里只存 sha256。
CREATE TABLE workspace.sync_confirmations (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id           bigint NOT NULL,
    mailbox_id          bigint NOT NULL,
    source_id           bigint NOT NULL,
    batch_id            uuid   NOT NULL,
    token_hash          bytea  NOT NULL UNIQUE,
    session_hash        bytea  NOT NULL,
    op                  text   NOT NULL CHECK (op IN ('create', 'update', 'delete', 'rsvp', 'resend')),
    scope               text   NOT NULL DEFAULT 'all' CHECK (scope IN ('this', 'all', 'thisandfuture')),
    recurrence_id       text   NOT NULL DEFAULT '',
    event_id            bigint,
    event_uid           text   NOT NULL,
    base_version        bigint NOT NULL,
    payload_digest      bytea  NOT NULL,
    recipients_digest   bytea  NOT NULL,
    recipient_count     integer NOT NULL CHECK (recipient_count BETWEEN 0 AND 20),
    sender_mode         text   NOT NULL CHECK (sender_mode IN ('server', 'client', 'none')),
    significant         boolean NOT NULL,
    ack_flags           text[] NOT NULL DEFAULT '{}',
    issued_at           timestamptz NOT NULL DEFAULT now(),
    earliest_consume_at timestamptz NOT NULL DEFAULT now() + interval '1 second',
    expires_at          timestamptz NOT NULL DEFAULT now() + interval '10 minutes',
    consumed_at         timestamptz,
    consumed_txid       bigint,
    UNIQUE (batch_id, event_uid, recurrence_id, op),
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE
);
CREATE INDEX sync_confirmations_open ON workspace.sync_confirmations (mailbox_id, expires_at)
    WHERE consumed_at IS NULL;

-- 外发账本：每位收件人一行；既是限流依据也是「冷收件人」判定依据。只存收件人哈希，不存明文地址。
CREATE TABLE workspace.sync_notify_ledger (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL,
    mailbox_id      bigint NOT NULL,
    source_id       bigint NOT NULL,
    local_id        bigint,
    event_uid_hash  bytea NOT NULL,
    confirm_id      bigint,
    recipient_hash  bytea NOT NULL,
    is_external     boolean NOT NULL,
    is_cold         boolean NOT NULL,
    method          text NOT NULL CHECK (method IN ('REQUEST', 'CANCEL', 'REPLY', 'UPDATE')),
    sender_mode     text NOT NULL CHECK (sender_mode IN ('server', 'client', 'none')),
    status          text NOT NULL DEFAULT 'planned'
        CHECK (status IN ('planned', 'cancelled', 'sent_server', 'sent_client', 'failed', 'uncertain', 'unknown')),
    schedule_status text NOT NULL DEFAULT '' CHECK (length(schedule_status) <= 16),
    planned_at      timestamptz NOT NULL DEFAULT now(),
    resolved_at     timestamptz,
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE
);
CREATE INDEX sync_notify_ledger_window ON workspace.sync_notify_ledger (mailbox_id, planned_at DESC)
    WHERE status <> 'cancelled';
CREATE INDEX sync_notify_ledger_cold ON workspace.sync_notify_ledger (mailbox_id, recipient_hash, planned_at DESC);

-- 参会人类事件的「本地备注」：只存 urMail，永不回写、永不进审计 / 日志 / 导出；随事件清理而级联删除。
CREATE TABLE workspace.event_local_notes (
    tenant_id  bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    event_id   bigint NOT NULL,
    note       text NOT NULL CHECK (length(note) <= 2000),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, mailbox_id, event_id),
    FOREIGN KEY (tenant_id, mailbox_id, event_id)
        REFERENCES public.mailbox_events(tenant_id, mailbox_id, id) ON DELETE CASCADE
);

DO $$
DECLARE tbl text; role_name text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['sync_confirmations', 'sync_notify_ledger', 'event_local_notes'] LOOP
        EXECUTE format('ALTER TABLE workspace.%I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('CREATE POLICY mailbox_owner ON workspace.%I USING (
            tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint
            AND mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint
        ) WITH CHECK (
            tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint
            AND mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint
        )', tbl);
    END LOOP;
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.sync_confirmations, workspace.sync_notify_ledger, workspace.event_local_notes TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE workspace.sync_confirmations_id_seq, workspace.sync_notify_ledger_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END $$;

-- ---- 分类辅助函数（纯函数）：DB 内的守卫与 Go 的 ClassifyRow / syncpatch.Classify 必须同一规则（共享向量）----

-- 地址规范化：去空白、去 mailto: 前缀、转小写。
CREATE FUNCTION workspace.sync_norm_addr(p_addr text) RETURNS text
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog
AS $$ SELECT lower(btrim(regexp_replace(btrim(coalesce(p_addr, '')), '^mailto:', '', 'i'))) $$;

-- attendees 列有两种存储形态：["a@x"]（未答复）与 [{"email":"a@x","partstat":"accepted"}]（已答复）。
CREATE FUNCTION workspace.sync_attendee_emails(p_attendees jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, workspace
AS $$
    SELECT coalesce(array_agg(DISTINCT a ORDER BY a), '{}'::text[])
      FROM (SELECT workspace.sync_norm_addr(CASE jsonb_typeof(e) WHEN 'string' THEN e #>> '{}'
                                                                 WHEN 'object' THEN e ->> 'email' END) AS a
              FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p_attendees) = 'array' THEN p_attendees ELSE '[]'::jsonb END) e) q
     WHERE a <> ''
$$;

-- participants(row) := (attendees 邮箱 ∪ {organizer}) − self 是否非空。
CREATE FUNCTION workspace.sync_event_has_participants(p_organizer text, p_attendees jsonb, p_self text[]) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, workspace
AS $$
    SELECT EXISTS (
        SELECT 1 FROM unnest(workspace.sync_attendee_emails(p_attendees) || ARRAY[workspace.sync_norm_addr(p_organizer)]) x
         WHERE x <> '' AND NOT (x = ANY (coalesce(p_self, '{}'::text[]))))
$$;

-- 事件分类（§4.10 ①）：foreign / attendee / organizer / personal。self 须已规范化（小写、无 mailto:）。
-- 注意：本地行的「有他人参会人却无 ORGANIZER」属于本人尚未发出邀请的事件（0111：只存储参会人不发邀请），
-- 归为 organizer；原始 ICS 中同样的形态才是 foreign（由 Go 侧 syncpatch.Classify 判定）。
CREATE FUNCTION workspace.sync_event_class(p_organizer text, p_attendees jsonb, p_self text[]) RETURNS text
LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, workspace
AS $$
DECLARE
    org text := workspace.sync_norm_addr(p_organizer);
    me text[] := coalesce(p_self, '{}'::text[]);
    has_participants boolean := workspace.sync_event_has_participants(p_organizer, p_attendees, p_self);
    self_attends boolean := workspace.sync_attendee_emails(p_attendees) && coalesce(p_self, '{}'::text[]);
    org_is_other boolean := org <> '' AND NOT (org = ANY (me));
BEGIN
    IF has_participants AND org_is_other AND NOT self_attends THEN RETURN 'foreign'; END IF;
    IF org_is_other AND self_attends THEN RETURN 'attendee'; END IF;
    IF NOT org_is_other AND has_participants THEN RETURN 'organizer'; END IF;
    RETURN 'personal';
END
$$;

-- ---- 守卫触发器 ----
-- 「会触发通知」的写入必须存在一枚与此事件此版本匹配、且在本事务内被消费的确认令牌；
-- 令牌的摘要复核在 Go 服务的令牌消费事务内完成，数据库层保证「没有令牌就写不进去」。
CREATE FUNCTION workspace.sync_sched_guard() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$
DECLARE
    writer bigint := nullif(current_setting('urmail.dav_source_id', true), '')::bigint;
    cid bigint := nullif(current_setting('urmail.sync_confirm_id', true), '')::bigint;
    coll bigint;
    links integer;
    link_id bigint;
    link_lock text;
    link_caps jsonb;
    mailbox_address text;
    self text[];
    cls text;
    base_ver bigint := 0;
    del_changed boolean := false;
    affecting boolean;
    changed_content boolean;
    token_ok boolean;
BEGIN
    coll := NEW.calendar_id;
    SELECT count(*), max(s.id) INTO links, link_id FROM workspace.dav_sources s
     WHERE s.kind = 'calendar' AND s.collection_id = coll AND s.direction <> 'pull' AND s.revoked_at IS NULL;
    IF links = 0 AND TG_OP = 'UPDATE' AND OLD.calendar_id <> coll THEN
        coll := OLD.calendar_id;
        SELECT count(*), max(s.id) INTO links, link_id FROM workspace.dav_sources s
         WHERE s.kind = 'calendar' AND s.collection_id = coll AND s.direction <> 'pull' AND s.revoked_at IS NULL;
    END IF;
    -- 普通集合（含只读镜像、默认日历）不受影响；个人集合的写入成本与只读触发器同量级。
    IF links = 0 THEN RETURN NEW; END IF;
    IF links > 1 THEN
        RAISE EXCEPTION 'multiple DAV sources share one collection' USING ERRCODE = '0A000';
    END IF;
    -- 引擎应用远端变更：放行。
    IF writer = link_id THEN RETURN NEW; END IF;

    SELECT s.sched_lock, s.capabilities INTO link_lock, link_caps FROM workspace.dav_sources s WHERE s.id = link_id;
    SELECT m.address INTO mailbox_address FROM public.mailboxes m WHERE m.tenant_id = NEW.tenant_id AND m.id = NEW.mailbox_id;
    self := ARRAY(
        SELECT DISTINCT a FROM (
            SELECT workspace.sync_norm_addr(mailbox_address) AS a
            UNION ALL
            SELECT workspace.sync_norm_addr(x) FROM jsonb_array_elements_text(
                CASE WHEN jsonb_typeof(link_caps #> '{scheduling,self_addresses}') = 'array'
                     THEN link_caps #> '{scheduling,self_addresses}' ELSE '[]'::jsonb END) x
        ) q WHERE a <> '');

    IF TG_OP = 'INSERT' THEN
        cls := workspace.sync_event_class(NEW.organizer, NEW.attendees, self);
    ELSE
        cls := workspace.sync_event_class(OLD.organizer, OLD.attendees, self);
        base_ver := OLD.version;
        del_changed := OLD.deleted_at IS DISTINCT FROM NEW.deleted_at;
    END IF;

    -- ② foreign：本人既非组织者也非参会人，恒只读（除提醒 / 扫描标记 / 回收站元数据 / 版本类列外的任何变化都拒绝）。
    IF cls = 'foreign' THEN
        IF TG_OP = 'INSERT' THEN
            RAISE EXCEPTION 'calendar item is read-only' USING ERRCODE = '42501', CONSTRAINT = 'sync_item_locked', DETAIL = 'FOREIGN';
        END IF;
        changed_content := (to_jsonb(NEW) - 'reminders' - 'reminder_scanned_at' - 'updated_at' - 'version'
                                         - 'trashed_by' - 'purge_after' - 'trash_prev_status')
                        <> (to_jsonb(OLD) - 'reminders' - 'reminder_scanned_at' - 'updated_at' - 'version'
                                         - 'trashed_by' - 'purge_after' - 'trash_prev_status');
        IF changed_content THEN
            RAISE EXCEPTION 'calendar item is read-only' USING ERRCODE = '42501', CONSTRAINT = 'sync_item_locked', DETAIL = 'FOREIGN';
        END IF;
    END IF;

    -- ③ attendee：只允许本人 PARTSTAT、提醒与删除（拒绝并移除）。软删除 / 恢复会同步改写 status，不视为内容变更。
    IF cls = 'attendee' AND TG_OP = 'UPDATE' THEN
        IF (NEW.summary, NEW.description, NEW.location, NEW.starts_at, NEW.ends_at, NEW.all_day, NEW.timezone,
            NEW.rrule, NEW.recurrence_overrides, NEW.organizer, NEW.uid)
           IS DISTINCT FROM
           (OLD.summary, OLD.description, OLD.location, OLD.starts_at, OLD.ends_at, OLD.all_day, OLD.timezone,
            OLD.rrule, OLD.recurrence_overrides, OLD.organizer, OLD.uid)
           OR (NOT del_changed AND NEW.status IS DISTINCT FROM OLD.status)
           OR workspace.sync_attendee_emails(NEW.attendees) IS DISTINCT FROM workspace.sync_attendee_emails(OLD.attendees) THEN
            RAISE EXCEPTION 'calendar item is read-only for attendees' USING ERRCODE = '42501',
                  CONSTRAINT = 'sync_item_locked', DETAIL = 'ATTENDEE';
        END IF;
    END IF;

    -- ④ 会触发通知的变更。
    IF TG_OP = 'INSERT' THEN
        affecting := workspace.sync_event_has_participants(NEW.organizer, NEW.attendees, self);
    ELSE
        affecting := (workspace.sync_event_has_participants(OLD.organizer, OLD.attendees, self)
                      OR workspace.sync_event_has_participants(NEW.organizer, NEW.attendees, self))
                 AND (NEW.summary, NEW.description, NEW.location, NEW.starts_at, NEW.ends_at, NEW.all_day, NEW.timezone,
                      NEW.rrule, NEW.status, NEW.attendees, NEW.organizer, NEW.recurrence_overrides, NEW.deleted_at)
                     IS DISTINCT FROM
                     (OLD.summary, OLD.description, OLD.location, OLD.starts_at, OLD.ends_at, OLD.all_day, OLD.timezone,
                      OLD.rrule, OLD.status, OLD.attendees, OLD.organizer, OLD.recurrence_overrides, OLD.deleted_at);
    END IF;
    -- 不 affecting（个人事件、仅提醒 / 提醒扫描标记 / 排序类列变化）：放行，无需确认。
    IF NOT affecting THEN RETURN NEW; END IF;

    -- 链路调度锁定 / 租户关闭调度开关：即使有令牌也不放行。
    IF link_lock <> '' OR NOT workspace.sync_scheduling_enabled(NEW.tenant_id) THEN
        RAISE EXCEPTION 'scheduling edits are locked' USING ERRCODE = '42501', CONSTRAINT = 'sync_scheduling_locked';
    END IF;

    -- ⑤ 必须存在在本事务内被消费、且与此事件此版本匹配的令牌。
    SELECT EXISTS (
        SELECT 1 FROM workspace.sync_confirmations c
         WHERE c.id = cid AND c.tenant_id = NEW.tenant_id AND c.mailbox_id = NEW.mailbox_id AND c.source_id = link_id
           AND c.event_uid = NEW.uid AND (c.event_id IS NULL OR c.event_id = NEW.id)
           AND c.base_version = base_ver
           AND c.consumed_at IS NOT NULL AND c.consumed_txid = txid_current()
           AND c.expires_at > now()) INTO token_ok;
    IF NOT token_ok THEN
        RAISE EXCEPTION 'scheduling change requires a confirmation token' USING ERRCODE = '42501', CONSTRAINT = 'sync_confirm_required';
    END IF;
    RETURN NEW;
END
$$;

REVOKE EXECUTE ON FUNCTION workspace.sync_sched_guard() FROM PUBLIC;

-- 触发器名排序晚于 0216 的 dav_sources_readonly（BEFORE 触发器按名称字母序触发）。
CREATE TRIGGER sync_sched_guard BEFORE INSERT OR UPDATE ON public.mailbox_events
    FOR EACH ROW EXECUTE FUNCTION workspace.sync_sched_guard();
