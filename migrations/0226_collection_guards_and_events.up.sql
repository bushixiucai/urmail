-- M1-A：集合记录的数据库侧守卫、配额强制、变更事件 outbox 与邮箱删除的生命周期规则。
--
-- 为什么放在触发器里而不是服务层：
--   * 配额（记录数 / 字节）在同一事务里原子地占用，触顶即拒绝；受限角色直接写 SQL 也绕不过去。
--   * 不可变列（所有者 / 应用 / 集合 / id）与「只有所有者能改可见性」由数据库保证。
--   * 变更事件与写入同事务进入 integration.outbox_events（事务性 outbox），不会出现「写成功但事件丢失」。
--   * 邮箱删除时 owner 记录软删除，不依赖调用方记得调用。
-- 自定义 SQLSTATE（服务层据此映射错误码）：
--   UR001 记录数配额触顶   UR002 字节配额触顶   UR003 集合未声明
--   UR004 集合只读（降级）  UR005 集合已退役      UR006 可见性模式未被集合允许
--   UR007 不可变列被修改   UR008 无权变更可见性

CREATE OR REPLACE FUNCTION public.urmail_collection_record_guard() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    d record;
    u record;
    delta_records bigint;
    delta_bytes bigint;
    logical_write boolean;
    lifecycle boolean := pg_trigger_depth() > 1; -- 由其它触发器（邮箱删除）引发：不受只读 / 退役限制
BEGIN
    -- 身份列不可变：先于其它检查，使篡改所有者 / 集合的企图得到明确的 UR007。
    IF TG_OP = 'UPDATE' THEN
        IF NEW.tenant_id <> OLD.tenant_id OR NEW.app_id <> OLD.app_id OR NEW.collection <> OLD.collection
           OR NEW.id <> OLD.id OR NEW.owner_mailbox_id <> OLD.owner_mailbox_id OR NEW.created_at <> OLD.created_at THEN
            RAISE EXCEPTION 'collection record identity is immutable' USING ERRCODE = 'UR007';
        END IF;
    END IF;

    SELECT read_only, retired, visibility_modes INTO d
      FROM integration.collection_defs
     WHERE tenant_id = NEW.tenant_id AND app_id = NEW.app_id AND name = NEW.collection;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'collection is not declared' USING ERRCODE = 'UR003';
    END IF;

    IF TG_OP = 'UPDATE' THEN
        IF NEW.visibility <> OLD.visibility OR NEW.scope_kind IS DISTINCT FROM OLD.scope_kind
           OR NEW.scope_ref IS DISTINCT FROM OLD.scope_ref THEN
            IF NOT lifecycle AND OLD.owner_mailbox_id IS DISTINCT FROM nullif(current_setting('urmail.mailbox_id', true), '')::bigint THEN
                RAISE EXCEPTION 'only the record owner may change visibility' USING ERRCODE = 'UR008';
            END IF;
        END IF;
        -- 只改槽位列的回填（reconcile）不是逻辑写入：不检查只读、不发事件。
        logical_write := NEW.version <> OLD.version OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at
                         OR NEW.data IS DISTINCT FROM OLD.data;
    ELSE
        logical_write := true;
    END IF;

    IF logical_write AND NOT lifecycle THEN
        IF d.retired THEN
            RAISE EXCEPTION 'collection is retired' USING ERRCODE = 'UR005';
        END IF;
        IF d.read_only THEN
            RAISE EXCEPTION 'collection is read-only' USING ERRCODE = 'UR004';
        END IF;
    END IF;
    IF logical_write AND NOT (NEW.visibility = ANY (d.visibility_modes))
       AND (TG_OP = 'INSERT' OR NEW.visibility <> OLD.visibility) THEN
        RAISE EXCEPTION 'visibility mode is not allowed by the collection' USING ERRCODE = 'UR006';
    END IF;

    -- 配额：先算增量，再用一条带上限条件的 UPDATE 原子占用（行锁串行化同一集合的并发写）。
    IF TG_OP = 'INSERT' THEN
        delta_records := CASE WHEN NEW.deleted_at IS NULL THEN 1 ELSE 0 END;
        delta_bytes := NEW.size_bytes;
    ELSE
        delta_records := (CASE WHEN NEW.deleted_at IS NULL THEN 1 ELSE 0 END) - (CASE WHEN OLD.deleted_at IS NULL THEN 1 ELSE 0 END);
        delta_bytes := NEW.size_bytes - OLD.size_bytes;
    END IF;
    IF delta_records <> 0 OR delta_bytes <> 0 THEN
        UPDATE integration.collection_usage
           SET record_count = record_count + delta_records,
               byte_count = byte_count + delta_bytes,
               updated_at = now()
         WHERE tenant_id = NEW.tenant_id AND app_id = NEW.app_id AND collection = NEW.collection
           AND (delta_records <= 0 OR record_count + delta_records <= max_records)
           AND (delta_bytes <= 0 OR byte_count + delta_bytes <= max_bytes);
        IF NOT FOUND THEN
            SELECT record_count, byte_count, max_records, max_bytes INTO u
              FROM integration.collection_usage
             WHERE tenant_id = NEW.tenant_id AND app_id = NEW.app_id AND collection = NEW.collection;
            IF NOT FOUND THEN
                RAISE EXCEPTION 'collection is not declared' USING ERRCODE = 'UR003';
            ELSIF delta_records > 0 AND u.record_count + delta_records > u.max_records THEN
                RAISE EXCEPTION 'collection record quota exceeded' USING ERRCODE = 'UR001';
            ELSE
                RAISE EXCEPTION 'collection byte quota exceeded' USING ERRCODE = 'UR002';
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END $$;

-- 物理删除（保留期清理 / 显式清除）归还用量。
CREATE OR REPLACE FUNCTION public.urmail_collection_record_released() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
BEGIN
    UPDATE integration.collection_usage
       SET record_count = greatest(0, record_count - CASE WHEN OLD.deleted_at IS NULL THEN 1 ELSE 0 END),
           byte_count = greatest(0, byte_count - OLD.size_bytes),
           updated_at = now()
     WHERE tenant_id = OLD.tenant_id AND app_id = OLD.app_id AND collection = OLD.collection;
    RETURN OLD;
END $$;

-- 变更事件 collection.<app_id>.<name>.created|updated|deleted。载荷只含标识符与可见性元数据，
-- 绝不含集合内容；实际投递由事件中继（outbox relay）与订阅批准机制负责。
CREATE OR REPLACE FUNCTION public.urmail_collection_record_event() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    kind text;
    event_id bigint;
BEGIN
    IF TG_OP = 'INSERT' THEN
        kind := 'created';
    ELSIF NEW.version = OLD.version AND NEW.deleted_at IS NOT DISTINCT FROM OLD.deleted_at AND NEW.data IS NOT DISTINCT FROM OLD.data THEN
        RETURN NULL; -- 槽位回填等非逻辑变更
    ELSIF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
        kind := 'deleted';
    ELSE
        kind := 'updated';
    END IF;
    INSERT INTO integration.outbox_events (tenant_id, event_type, payload)
    VALUES (NEW.tenant_id, 'collection.' || NEW.app_id || '.' || NEW.collection || '.' || kind,
            jsonb_build_object('app_id', NEW.app_id, 'collection', NEW.collection, 'record_id', NEW.id,
                               'version', NEW.version, 'owner_mailbox_id', NEW.owner_mailbox_id,
                               'visibility', NEW.visibility, 'scope_kind', NEW.scope_kind, 'scope_ref', NEW.scope_ref,
                               'occurred_at', now()))
    RETURNING id INTO event_id;
    PERFORM pg_notify('urmail_outbox', event_id::text);
    RETURN NULL;
END $$;

-- 邮箱被删除：其 owner 可见性的记录进入软删除，随后按集合的保留期清除（EX-13 生命周期规则）。
-- app / scoped 记录属于应用或范围，不随创建者邮箱消失。
CREATE OR REPLACE FUNCTION public.urmail_collection_mailbox_deleted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    target_tenant bigint;
    target_mailbox bigint;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target_tenant := OLD.tenant_id;
        target_mailbox := OLD.id;
    ELSE
        target_tenant := NEW.tenant_id;
        target_mailbox := NEW.id;
    END IF;
    UPDATE integration.collection_records
       SET deleted_at = now(), updated_at = now(), version = version + 1
     WHERE tenant_id = target_tenant AND owner_mailbox_id = target_mailbox
       AND visibility = 'owner' AND deleted_at IS NULL;
    RETURN NULL;
END $$;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        ALTER FUNCTION public.urmail_collection_record_guard() OWNER TO urmail_platform;
        ALTER FUNCTION public.urmail_collection_record_released() OWNER TO urmail_platform;
        ALTER FUNCTION public.urmail_collection_record_event() OWNER TO urmail_platform;
        ALTER FUNCTION public.urmail_collection_mailbox_deleted() OWNER TO urmail_platform;
    END IF;
END $$;
REVOKE ALL ON FUNCTION public.urmail_collection_record_guard() FROM PUBLIC;
REVOKE ALL ON FUNCTION public.urmail_collection_record_released() FROM PUBLIC;
REVOKE ALL ON FUNCTION public.urmail_collection_record_event() FROM PUBLIC;
REVOKE ALL ON FUNCTION public.urmail_collection_mailbox_deleted() FROM PUBLIC;

DROP TRIGGER IF EXISTS collection_records_guard ON integration.collection_records;
CREATE TRIGGER collection_records_guard BEFORE INSERT OR UPDATE ON integration.collection_records
    FOR EACH ROW EXECUTE FUNCTION public.urmail_collection_record_guard();
DROP TRIGGER IF EXISTS collection_records_released ON integration.collection_records;
CREATE TRIGGER collection_records_released AFTER DELETE ON integration.collection_records
    FOR EACH ROW EXECUTE FUNCTION public.urmail_collection_record_released();
DROP TRIGGER IF EXISTS collection_records_event ON integration.collection_records;
CREATE TRIGGER collection_records_event AFTER INSERT OR UPDATE ON integration.collection_records
    FOR EACH ROW EXECUTE FUNCTION public.urmail_collection_record_event();

DROP TRIGGER IF EXISTS collection_mailbox_status_deleted ON public.mailboxes;
CREATE TRIGGER collection_mailbox_status_deleted AFTER UPDATE OF status ON public.mailboxes
    FOR EACH ROW WHEN (NEW.status = 'deleted' AND OLD.status IS DISTINCT FROM 'deleted')
    EXECUTE FUNCTION public.urmail_collection_mailbox_deleted();
DROP TRIGGER IF EXISTS collection_mailbox_row_deleted ON public.mailboxes;
CREATE TRIGGER collection_mailbox_row_deleted AFTER DELETE ON public.mailboxes
    FOR EACH ROW EXECUTE FUNCTION public.urmail_collection_mailbox_deleted();
