-- M5 (2.12.0)：通讯录专用列 / 约束 / 索引（设计 §4.8，rev.2 随 2.12.0 交付）。
-- 捕获 / 放行触发器对 mailbox_contacts 的挂载已在 0261 / 0262 完成；这里只放通讯录特有的列与索引，
-- 使 URMAIL_SYNC_CONTACTS_WRITABLE=off 时数据库行为与日历期一致。通讯录写回不产生对外通知，不使用确认令牌。
ALTER TABLE workspace.dav_sources
    ADD COLUMN vcard_version text NOT NULL DEFAULT ''
        CONSTRAINT dav_sources_vcard_version_check CHECK (vcard_version IN ('', '3.0', '4.0'));
ALTER TABLE workspace.dav_source_items
    ADD COLUMN remote_vcard_version text NOT NULL DEFAULT ''
        CONSTRAINT dav_source_items_remote_vcard_version_check CHECK (remote_vcard_version IN ('', '2.1', '3.0', '4.0'));

-- 两类条目共用：同一链路内 remote_uid 唯一（联系人无 UID 列，UID 只存在映射里；日历同样受益，防止重复镜像）。
-- 联系人分组 / 组条目永不导入为联系人：映射里以 item_state='readonly_item' + lock_reason='GROUP' 记账。
CREATE UNIQUE INDEX dav_source_items_remote_uid
    ON workspace.dav_source_items (source_id, remote_uid)
    WHERE remote_uid <> '' AND item_state <> 'deleted';
