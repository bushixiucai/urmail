-- 插件审计增加「应用代谁」标注（EX-11）。
--
-- acting_app   : 执行动作的应用 ID（与 plugin_id 同值，便于按「应用身份」检索，且对
--                未来 plugin_id 语义变化保持稳定）。
-- on_behalf_of : 成员委托 / 应用发起时为成员邮箱地址；应用服务主体时为空。
-- actor_kind   : member（成员委托或应用发起，有 on_behalf_of）、system（应用服务主体，
--                on_behalf_of 为空）、空串（既有生命周期审计，不涉及数据访问）。
-- 审计只记录动作与资源标识，不含任务 / 笔记 / 日程 / 联系人正文。
ALTER TABLE compliance.plugin_audit_logs
    ADD COLUMN acting_app text NOT NULL DEFAULT '',
    ADD COLUMN on_behalf_of text NOT NULL DEFAULT '',
    ADD COLUMN actor_kind text NOT NULL DEFAULT '' CHECK (actor_kind IN ('', 'member', 'system'));
CREATE INDEX compliance_plugin_audit_logs_acting_app_idx
    ON compliance.plugin_audit_logs (acting_app, created_at DESC) WHERE acting_app <> '';
