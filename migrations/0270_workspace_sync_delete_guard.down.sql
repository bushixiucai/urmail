-- M5 0270 down：移除物理 DELETE 的调度守卫（0268/0269 的 INSERT / UPDATE 守卫与 0262 的放行触发器保持原样）。
DROP TRIGGER IF EXISTS sync_sched_guard_delete ON public.mailbox_events;
DROP FUNCTION IF EXISTS workspace.sync_sched_guard_delete();
