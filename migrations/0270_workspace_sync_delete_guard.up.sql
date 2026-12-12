-- M5 T2/T2b 收尾（0270，主代理批准的新号段）：调度守卫补上「物理 DELETE」。
-- 0268/0269 的 sync_sched_guard 只拦 INSERT / UPDATE：成员（无引擎写者身份）对可写链路覆盖的日历里的活事件做物理
-- DELETE 时，既不需要确认令牌，也绕开 foreign 只读与调度锁。本迁移新增 BEFORE DELETE 守卫，规则与软删除（UPDATE deleted_at）一致：
--   * 日历集合不受任何可写链路覆盖 → 放行；
--   * 引擎写者通道（urmail.dav_source_id = 覆盖该集合的链路）→ 放行（引擎应用远端删除、成员永久删除墓碑都走这里）；
--   * 墓碑（deleted_at IS NOT NULL）的物理删除 → 放行：软删除时已经过确认 / 通知，T4 回收站清理器（urmail.trash_purge）只删已过期墓碑；
--   * 活事件：
--       - foreign（本人既非组织者也非参会人）→ 拒绝 sync_item_locked / FOREIGN；
--       - 不含他人参与（个人事件）→ 放行（与软删除一致：不触发通知）；
--       - 链路调度锁定 / 租户关闭调度开关 → 拒绝 sync_scheduling_locked；
--       - 其余（organizer / attendee 且有他人）→ 必须有「本事务内已消费、与该事件该版本匹配」的确认令牌，否则 sync_confirm_required。
-- 错误形态与 0268 一致（ERRCODE 42501 + CONSTRAINT），应用层沿用 MapDBError。
CREATE FUNCTION workspace.sync_sched_guard_delete() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$
DECLARE
    writer bigint := nullif(current_setting('urmail.dav_source_id', true), '')::bigint;
    cid bigint := nullif(current_setting('urmail.sync_confirm_id', true), '')::bigint;
    links integer;
    link_id bigint;
    link_lock text;
    link_caps jsonb;
    mailbox_address text;
    self text[];
    token_ok boolean;
BEGIN
    SELECT count(*), max(s.id) INTO links, link_id FROM workspace.dav_sources s
     WHERE s.kind = 'calendar' AND s.collection_id = OLD.calendar_id AND s.direction <> 'pull' AND s.revoked_at IS NULL;
    IF links = 0 THEN RETURN OLD; END IF;
    IF links > 1 THEN
        RAISE EXCEPTION 'multiple DAV sources share one collection' USING ERRCODE = '0A000';
    END IF;
    IF writer = link_id THEN RETURN OLD; END IF;
    -- 墓碑的物理删除不再产生新的调度语义（含 T4 清理器的 urmail.trash_purge 路径）。
    IF OLD.deleted_at IS NOT NULL THEN RETURN OLD; END IF;

    SELECT s.sched_lock, s.capabilities INTO link_lock, link_caps FROM workspace.dav_sources s WHERE s.id = link_id;
    SELECT m.address INTO mailbox_address FROM public.mailboxes m WHERE m.tenant_id = OLD.tenant_id AND m.id = OLD.mailbox_id;
    self := ARRAY(
        SELECT DISTINCT a FROM (
            SELECT workspace.sync_norm_addr(mailbox_address) AS a
            UNION ALL
            SELECT workspace.sync_norm_addr(x) FROM jsonb_array_elements_text(
                CASE WHEN jsonb_typeof(link_caps #> '{scheduling,self_addresses}') = 'array'
                     THEN link_caps #> '{scheduling,self_addresses}' ELSE '[]'::jsonb END) x
        ) q WHERE a <> '');

    IF workspace.sync_event_class(OLD.organizer, OLD.attendees, self) = 'foreign' THEN
        RAISE EXCEPTION 'calendar item is read-only' USING ERRCODE = '42501', CONSTRAINT = 'sync_item_locked', DETAIL = 'FOREIGN';
    END IF;
    IF NOT workspace.sync_event_has_participants(OLD.organizer, OLD.attendees, self) THEN
        RETURN OLD;
    END IF;
    IF link_lock <> '' OR NOT workspace.sync_scheduling_enabled(OLD.tenant_id) THEN
        RAISE EXCEPTION 'scheduling edits are locked' USING ERRCODE = '42501', CONSTRAINT = 'sync_scheduling_locked';
    END IF;
    SELECT EXISTS (
        SELECT 1 FROM workspace.sync_confirmations c
         WHERE c.id = cid AND c.tenant_id = OLD.tenant_id AND c.mailbox_id = OLD.mailbox_id AND c.source_id = link_id
           AND c.event_uid = OLD.uid AND (c.event_id IS NULL OR c.event_id = OLD.id)
           AND c.base_version = OLD.version
           AND c.consumed_at IS NOT NULL AND c.consumed_txid = txid_current()
           AND c.expires_at > now()) INTO token_ok;
    IF NOT token_ok THEN
        RAISE EXCEPTION 'scheduling change requires a confirmation token' USING ERRCODE = '42501', CONSTRAINT = 'sync_confirm_required';
    END IF;
    RETURN OLD;
END
$$;

REVOKE EXECUTE ON FUNCTION workspace.sync_sched_guard_delete() FROM PUBLIC;

-- 触发器名排序晚于 dav_sources_readonly（BEFORE 触发器按名称字母序触发），与 sync_sched_guard 同一梯队。
CREATE TRIGGER sync_sched_guard_delete BEFORE DELETE ON public.mailbox_events
    FOR EACH ROW EXECUTE FUNCTION workspace.sync_sched_guard_delete();
