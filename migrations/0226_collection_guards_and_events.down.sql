-- 回滚：移除触发器与函数。记录与定义表由 0224 / 0223 的回滚迁移保留数据。
-- 已写入 integration.outbox_events 的 collection.* 事件原样保留（2.7.x 的中继对未知类型无订阅者，不会投递）。
DROP TRIGGER IF EXISTS collection_mailbox_row_deleted ON public.mailboxes;
DROP TRIGGER IF EXISTS collection_mailbox_status_deleted ON public.mailboxes;
DROP TRIGGER IF EXISTS collection_records_event ON integration.collection_records;
DROP TRIGGER IF EXISTS collection_records_released ON integration.collection_records;
DROP TRIGGER IF EXISTS collection_records_guard ON integration.collection_records;
DROP FUNCTION IF EXISTS public.urmail_collection_mailbox_deleted();
DROP FUNCTION IF EXISTS public.urmail_collection_record_event();
DROP FUNCTION IF EXISTS public.urmail_collection_record_released();
DROP FUNCTION IF EXISTS public.urmail_collection_record_guard();
