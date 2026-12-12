-- M5 (2.12.0)：放行触发器 v2（设计 §4.3）。同名替换 workspace.require_dav_source_writer()，
-- 四张表上的 dav_sources_readonly 触发器保持不变。down 必须逐字节还原 0216 的函数定义。
--
-- 规则（每个涉及的集合各判一次：旧行所在集合 / 新行所在集合）：
--   * 集合所属链路 = writer（urmail.dav_source_id）                         → 放行（引擎应用远端变更）
--   * 回收站清理的硬删除（urmail.trash_purge='on' 且行已过期）              → 放行（不被捕获、不产生上游操作）
--   * 存量墓碑打标（urmail.trash_maintenance='on'，只改 trashed_by/purge_after）→ 放行
--   * 集合行 / 其他链路作为 writer / 链路已吊销 / direction='pull' / suspended   → 拒绝（dav_sources_readonly）
--   * 其余（可写链路上的成员写入）：
--       initial_sync 期间对已有条目的 UPDATE / DELETE → 拒绝；
--       映射 item_state='readonly_item' 的条目 UPDATE / DELETE → 拒绝（DETAIL=READONLY_ITEM）；
--       出站积压 ≥ 策略上限 → 拒绝（SYNC_BACKLOG_FULL，ERRCODE 54000）。
--   仅 reminder_scanned_at 变化的提醒扫描更新（不 bump version、不入队）在可写链路上直接放行。
--   调度类写入另由 0268 的 sync_sched_guard 判定。
CREATE OR REPLACE FUNCTION workspace.require_dav_source_writer() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$
DECLARE
    writer bigint := nullif(current_setting('urmail.dav_source_id', true), '')::bigint;
    source_kind text := CASE WHEN TG_TABLE_NAME IN ('mailbox_calendars','mailbox_events') THEN 'calendar' ELSE 'contacts' END;
    is_collection boolean := TG_TABLE_NAME IN ('mailbox_addressbooks', 'mailbox_calendars');
    old_collection bigint;
    new_collection bigint;
    row_id bigint;
    coll bigint;
    link record;
    links integer;
    trash_ok boolean := false;
    marker_only boolean := false;
    backlog integer;
    cap integer;
BEGIN
    IF is_collection THEN
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.id; END IF;
    ELSIF TG_TABLE_NAME = 'mailbox_contacts' THEN
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.addressbook_id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.addressbook_id; END IF;
    ELSE
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.calendar_id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.calendar_id; END IF;
    END IF;
    IF TG_OP <> 'INSERT' THEN row_id := OLD.id; END IF;

    IF NOT is_collection THEN
        IF TG_OP = 'DELETE' THEN
            -- 回收站清理：只放行已过期的墓碑（硬删除）。
            IF current_setting('urmail.trash_purge', true) = 'on' THEN
                IF OLD.deleted_at IS NOT NULL AND OLD.purge_after < now() THEN trash_ok := true; END IF;
            END IF;
        ELSIF TG_OP = 'UPDATE' THEN
            -- 存量墓碑打标：NEW 与 OLD 除 trashed_by / purge_after 外逐列相同。
            IF current_setting('urmail.trash_maintenance', true) = 'on' THEN
                IF OLD.deleted_at IS NOT NULL
                   AND (to_jsonb(NEW) - 'trashed_by' - 'purge_after') = (to_jsonb(OLD) - 'trashed_by' - 'purge_after') THEN
                    trash_ok := true;
                END IF;
            END IF;
            -- 提醒扫描标记（不 bump version、不入队）。
            IF TG_TABLE_NAME = 'mailbox_events' THEN
                IF (to_jsonb(NEW) - 'reminder_scanned_at') = (to_jsonb(OLD) - 'reminder_scanned_at') THEN
                    marker_only := true;
                END IF;
            END IF;
        END IF;
    END IF;

    FOR i IN 1..2 LOOP
        coll := CASE i WHEN 1 THEN old_collection ELSE new_collection END;
        CONTINUE WHEN coll IS NULL;
        CONTINUE WHEN i = 2 AND new_collection IS NOT DISTINCT FROM old_collection;
        SELECT count(*) INTO links FROM workspace.dav_sources WHERE kind = source_kind AND collection_id = coll;
        CONTINUE WHEN links = 0;
        IF links > 1 THEN
            -- 多辐射预留（0267）：GA 的唯一索引保证不会出现；出现即为缺陷，宁可拒绝也不猜测。
            RAISE EXCEPTION 'multiple DAV sources share one collection' USING ERRCODE = '0A000';
        END IF;
        SELECT s.id, s.tenant_id, s.direction, s.sync_state, s.revoked_at INTO link
          FROM workspace.dav_sources s WHERE s.kind = source_kind AND s.collection_id = coll;

        CONTINUE WHEN writer = link.id;
        CONTINUE WHEN trash_ok;

        IF is_collection OR writer IS NOT NULL OR link.revoked_at IS NOT NULL
           OR link.direction = 'pull' OR link.sync_state = 'suspended' THEN
            RAISE EXCEPTION 'external DAV collections are read-only'
                USING ERRCODE = '42501', CONSTRAINT = 'dav_sources_readonly';
        END IF;

        CONTINUE WHEN marker_only;

        IF link.sync_state = 'initial_sync' AND TG_OP <> 'INSERT' THEN
            RAISE EXCEPTION 'external DAV collection is establishing its baseline'
                USING ERRCODE = '42501', CONSTRAINT = 'dav_sources_readonly', DETAIL = 'INITIAL_SYNC';
        END IF;

        IF row_id IS NOT NULL THEN
            IF EXISTS (SELECT 1 FROM workspace.dav_source_items i2
                        WHERE i2.source_id = link.id AND i2.resource_id = row_id AND i2.item_state = 'readonly_item') THEN
                RAISE EXCEPTION 'external DAV item is read-only'
                    USING ERRCODE = '42501', CONSTRAINT = 'dav_sources_readonly', DETAIL = 'READONLY_ITEM';
            END IF;
        END IF;

        cap := workspace.sync_max_pending(link.tenant_id);
        SELECT count(*) INTO backlog FROM (SELECT 1 FROM workspace.sync_outbox o WHERE o.source_id = link.id LIMIT cap) q;
        IF backlog >= cap THEN
            RAISE EXCEPTION 'SYNC_BACKLOG_FULL' USING ERRCODE = '54000', CONSTRAINT = 'sync_backlog_full';
        END IF;
    END LOOP;

    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END
$$;
