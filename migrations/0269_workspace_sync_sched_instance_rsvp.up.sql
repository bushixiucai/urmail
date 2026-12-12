-- M5 T2b（0269，主代理批准的号段内最后一个保留号）：attendee 类事件「单个实例 RSVP」的引擎写者通道（设计 §15.2.7、C.5）。
-- 不改 0268 已落地迁移：以 CREATE OR REPLACE 替换守卫函数 workspace.sync_sched_guard()，并新增一个只读辅助函数。
-- 语义：attendee 行的 recurrence_overrides 仍然拒绝任何变化，唯独覆盖元素里的 partstat 键可在
-- 「本事务内已消费、op='rsvp'、scope='this'、绑定该实例」的确认令牌下变更；其余键与其他覆盖元素保持不变。

CREATE FUNCTION workspace.sync_overrides_rsvp_diff(
    p_old jsonb, p_new jsonb,
    o_summary text, o_description text, o_location text, o_status text, o_all_day boolean,
    o_starts timestamptz, o_ends timestamptz) RETURNS timestamptz[]
LANGUAGE plpgsql STABLE SET search_path = pg_catalog
AS $$
DECLARE
    old_arr jsonb := CASE WHEN jsonb_typeof(p_old) = 'array' THEN p_old ELSE '[]'::jsonb END;
    new_arr jsonb := CASE WHEN jsonb_typeof(p_new) = 'array' THEN p_new ELSE '[]'::jsonb END;
    changed timestamptz[] := '{}';
    e jsonb;
    o jsonb;
    rid timestamptz;
BEGIN
    -- 不允许删除既有覆盖元素。
    FOR e IN SELECT x FROM jsonb_array_elements(old_arr) x LOOP
        rid := (e ->> 'recurrence_id')::timestamptz;
        IF NOT EXISTS (SELECT 1 FROM jsonb_array_elements(new_arr) n WHERE (n ->> 'recurrence_id')::timestamptz = rid) THEN
            RETURN NULL;
        END IF;
    END LOOP;
    FOR e IN SELECT x FROM jsonb_array_elements(new_arr) x LOOP
        IF jsonb_typeof(e) <> 'object' THEN RETURN NULL; END IF;
        rid := (e ->> 'recurrence_id')::timestamptz;
        o := NULL;
        SELECT x INTO o FROM jsonb_array_elements(old_arr) x WHERE (x ->> 'recurrence_id')::timestamptz = rid LIMIT 1;
        IF o IS NULL THEN
            -- 新建覆盖元素：只能是主事件在该实例上的逐字段副本（再加上本人 PARTSTAT）。
            IF e ->> 'summary' IS DISTINCT FROM o_summary
               OR e ->> 'description' IS DISTINCT FROM o_description
               OR e ->> 'location' IS DISTINCT FROM o_location
               OR e ->> 'status' IS DISTINCT FROM o_status
               OR (e ->> 'all_day')::boolean IS DISTINCT FROM o_all_day
               OR (e ->> 'starts_at')::timestamptz IS DISTINCT FROM rid
               OR (NOT o_all_day AND ((e ->> 'ends_at')::timestamptz - rid) IS DISTINCT FROM (o_ends - o_starts)) THEN
                RETURN NULL;
            END IF;
            IF coalesce(e ->> 'partstat', '') = '' THEN RETURN NULL; END IF;
            changed := changed || rid;
        ELSE
            IF (e - 'partstat') IS DISTINCT FROM (o - 'partstat') THEN RETURN NULL; END IF;
            IF coalesce(e ->> 'partstat', '') IS DISTINCT FROM coalesce(o ->> 'partstat', '') THEN
                -- 只能向「已作答」方向改：不允许清空或写成 needs-action。
                IF coalesce(e ->> 'partstat', '') NOT IN ('accepted', 'declined', 'tentative') THEN RETURN NULL; END IF;
                changed := changed || rid;
            END IF;
        END IF;
        IF coalesce(e ->> 'partstat', '') NOT IN ('', 'accepted', 'declined', 'tentative') THEN RETURN NULL; END IF;
    END LOOP;
    RETURN changed;
END
$$;

CREATE OR REPLACE FUNCTION workspace.sync_sched_guard() RETURNS trigger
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
    changed_instances timestamptz[];
    instance_channel boolean;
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
    --    0269：单个实例的 RSVP（scope=this）把本人 PARTSTAT 记在 recurrence_overrides 元素的 partstat 键里。
    --    该键的变更只对「引擎写者通道」开放：本事务内已消费、op='rsvp'、scope='this'、绑定该实例的确认令牌；
    --    覆盖元素的其余键一律保持不变（新建的覆盖元素只能是主事件模板的逐字段副本）。
    IF cls = 'attendee' AND TG_OP = 'UPDATE' THEN
        IF (NEW.summary, NEW.description, NEW.location, NEW.starts_at, NEW.ends_at, NEW.all_day, NEW.timezone,
            NEW.rrule, NEW.organizer, NEW.uid)
           IS DISTINCT FROM
           (OLD.summary, OLD.description, OLD.location, OLD.starts_at, OLD.ends_at, OLD.all_day, OLD.timezone,
            OLD.rrule, OLD.organizer, OLD.uid)
           OR (NOT del_changed AND NEW.status IS DISTINCT FROM OLD.status)
           OR workspace.sync_attendee_emails(NEW.attendees) IS DISTINCT FROM workspace.sync_attendee_emails(OLD.attendees) THEN
            RAISE EXCEPTION 'calendar item is read-only for attendees' USING ERRCODE = '42501',
                  CONSTRAINT = 'sync_item_locked', DETAIL = 'ATTENDEE';
        END IF;
        IF NEW.recurrence_overrides IS DISTINCT FROM OLD.recurrence_overrides THEN
            changed_instances := workspace.sync_overrides_rsvp_diff(OLD.recurrence_overrides, NEW.recurrence_overrides,
                OLD.summary, OLD.description, OLD.location, OLD.status, OLD.all_day, OLD.starts_at, OLD.ends_at);
            IF changed_instances IS NULL OR cardinality(changed_instances) = 0 THEN
                RAISE EXCEPTION 'calendar item is read-only for attendees' USING ERRCODE = '42501',
                      CONSTRAINT = 'sync_item_locked', DETAIL = 'ATTENDEE';
            END IF;
            SELECT EXISTS (
                SELECT 1 FROM workspace.sync_confirmations c
                 WHERE c.id = cid AND c.tenant_id = NEW.tenant_id AND c.mailbox_id = NEW.mailbox_id AND c.source_id = link_id
                   AND c.op = 'rsvp' AND c.scope = 'this' AND c.recurrence_id <> ''
                   AND c.event_uid = NEW.uid AND (c.event_id IS NULL OR c.event_id = NEW.id)
                   AND c.base_version = base_ver
                   AND c.consumed_at IS NOT NULL AND c.consumed_txid = txid_current()
                   AND c.expires_at > now()
                   AND changed_instances <@ ARRAY[c.recurrence_id::timestamptz]) INTO instance_channel;
            IF NOT instance_channel THEN
                RAISE EXCEPTION 'instance RSVP requires a consumed confirmation token' USING ERRCODE = '42501',
                      CONSTRAINT = 'sync_item_locked', DETAIL = 'ATTENDEE';
            END IF;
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

-- 通知计划随确认令牌行保存（而非出站项）：引擎在上游写入成功后先删除出站项、再调用 AfterUpstream，
-- 出站项那时已不存在，client 模式的发送（暂存的明文收件人与已加密凭据）必须有别处可取。
-- 内容只含发送所需的最小信息；发送完成 / 撤销后由 T2b 擦除 recipients 与 cred 两个键。
ALTER TABLE workspace.sync_confirmations ADD COLUMN notify_plan jsonb;

-- 调度闸的成员通知类型（来源 core:calendar）。ON CONFLICT 保证与其他任务同名登记时幂等。
INSERT INTO workspace.notification_types (source_app, type_id) VALUES
    ('core:calendar', 'sync.notify_failed'), ('core:calendar', 'sync.notify_uncertain'),
    ('core:calendar', 'sync.scheduling_locked'), ('core:calendar', 'sync.scheduling_unverified')
ON CONFLICT DO NOTHING;
