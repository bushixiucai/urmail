-- M5 (2.12.0)：回收站列、统一的软删除语义与 sync floor（设计 §4.5、§9.3、§14.3）。
--
-- trashed_by：'' 未删除；member/source/device/plugin/bulk/system 为新语义；
--   'legacy'         = 升级前 30 天内删除的存量墓碑（进入回收站可见，purge_after = deleted_at + 30d）
--   'legacy_expired' = 升级前更早的存量墓碑（回收站不可见，由 TrashBackfill 在一周内分批清理，§9.3.1）
-- 迁移不回填存量墓碑的 purge_after：避免一次性大事务，也避免迁移不可逆地删数据。
ALTER TABLE public.mailbox_events
    ADD COLUMN trashed_by text NOT NULL DEFAULT ''
        CONSTRAINT mailbox_events_trashed_by_check
        CHECK (trashed_by IN ('', 'member', 'source', 'device', 'plugin', 'bulk', 'system', 'legacy', 'legacy_expired')),
    ADD COLUMN trash_prev_status text NOT NULL DEFAULT '',
    ADD COLUMN purge_after timestamptz;
ALTER TABLE public.mailbox_contacts
    ADD COLUMN trashed_by text NOT NULL DEFAULT ''
        CONSTRAINT mailbox_contacts_trashed_by_check
        CHECK (trashed_by IN ('', 'member', 'source', 'device', 'plugin', 'bulk', 'system', 'legacy', 'legacy_expired')),
    ADD COLUMN purge_after timestamptz;

CREATE INDEX mailbox_events_purge ON public.mailbox_events (purge_after)
    WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL;
CREATE INDEX mailbox_contacts_purge ON public.mailbox_contacts (purge_after)
    WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL;

-- BEFORE 触发器：无论哪条代码路径做的软删除，回收站语义一致。
--   deleted_at 由 NULL → 非 NULL：purge_after = deleted_at + 30 天；trashed_by 取事务级 GUC
--   urmail.trash_actor（member|source|device|plugin|bulk|system，缺省或非法值回落为 member）；
--   事件另记录删除前的 status（软删除会把 status 置为 cancelled，恢复需还原）。
--   deleted_at 回到 NULL：清空 trashed_by / purge_after（恢复）。
--   其余更新（含存量墓碑打标只改这两列）不受影响。
CREATE FUNCTION workspace.trash_stamp() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, workspace
AS $$
DECLARE
    actor text := coalesce(nullif(current_setting('urmail.trash_actor', true), ''), 'member');
BEGIN
    IF actor NOT IN ('member', 'source', 'device', 'plugin', 'bulk', 'system') THEN
        actor := 'member';
    END IF;
    IF NEW.deleted_at IS NOT NULL AND (TG_OP = 'INSERT' OR OLD.deleted_at IS NULL) THEN
        NEW.purge_after := NEW.deleted_at + interval '30 days';
        NEW.trashed_by := actor;
        IF TG_TABLE_NAME = 'mailbox_events' THEN
            IF TG_OP = 'INSERT' THEN
                NEW.trash_prev_status := NEW.status;
            ELSIF NEW.trash_prev_status IS NOT DISTINCT FROM OLD.trash_prev_status THEN
                NEW.trash_prev_status := OLD.status;
            END IF;
        END IF;
    ELSIF NEW.deleted_at IS NULL AND TG_OP = 'UPDATE' AND OLD.deleted_at IS NOT NULL THEN
        NEW.purge_after := NULL;
        NEW.trashed_by := '';
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER mailbox_events_trash_ins BEFORE INSERT ON public.mailbox_events
    FOR EACH ROW WHEN (NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION workspace.trash_stamp();
CREATE TRIGGER mailbox_events_trash_upd BEFORE UPDATE ON public.mailbox_events
    FOR EACH ROW WHEN (OLD.deleted_at IS DISTINCT FROM NEW.deleted_at) EXECUTE FUNCTION workspace.trash_stamp();
CREATE TRIGGER mailbox_contacts_trash_ins BEFORE INSERT ON public.mailbox_contacts
    FOR EACH ROW WHEN (NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION workspace.trash_stamp();
CREATE TRIGGER mailbox_contacts_trash_upd BEFORE UPDATE ON public.mailbox_contacts
    FOR EACH ROW WHEN (OLD.deleted_at IS DISTINCT FROM NEW.deleted_at) EXECUTE FUNCTION workspace.trash_stamp();

-- 每邮箱设备游标的最小有效值：清理后提升，使过旧游标失效（§14.3）。
CREATE TABLE public.mailbox_sync_floors (
    tenant_id       bigint NOT NULL,
    mailbox_id      bigint NOT NULL,
    resource_type   text NOT NULL CHECK (resource_type IN ('addressbook', 'contact', 'calendar', 'event')),
    floor_change_id bigint NOT NULL DEFAULT 0,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, mailbox_id, resource_type),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE public.mailbox_sync_floors OWNER TO urmail_platform;
ALTER TABLE public.mailbox_sync_floors ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON public.mailbox_sync_floors
    USING (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
    ) WITH CHECK (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
    );
REVOKE ALL ON public.mailbox_sync_floors FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON public.mailbox_sync_floors TO urmail_app;
