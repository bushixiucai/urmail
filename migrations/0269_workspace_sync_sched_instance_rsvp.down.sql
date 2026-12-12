-- M5 T2b 0269 down：把 workspace.sync_sched_guard() 还原为 0268 的函数体，并删除本迁移新增的辅助函数。

ALTER TABLE workspace.sync_confirmations DROP COLUMN IF EXISTS notify_plan;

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

DROP FUNCTION IF EXISTS workspace.sync_overrides_rsvp_diff(jsonb, jsonb, text, text, text, text, boolean, timestamptz, timestamptz);

-- 通知类型：先删除引用它们的通知 / 偏好 / 投递行（外键），再删类型。
DELETE FROM workspace.notification_deliveries WHERE notification_id IN (SELECT id FROM workspace.notifications WHERE source_app = 'core:calendar' AND type_id LIKE 'sync.%');
DELETE FROM workspace.notifications WHERE source_app = 'core:calendar' AND type_id LIKE 'sync.%';
DELETE FROM workspace.notification_preferences WHERE source_app = 'core:calendar' AND type_id LIKE 'sync.%';
DELETE FROM workspace.notification_types WHERE source_app = 'core:calendar' AND type_id LIKE 'sync.%';
