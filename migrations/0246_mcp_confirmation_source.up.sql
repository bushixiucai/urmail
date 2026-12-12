-- MCP 待确认调用记录请求来源的凭据类型（pat / oauth），供成员在确认页判断「是哪个 MCP 客户端在请求」。
-- 只保存凭据类型，不保存令牌或客户端标识；既有行为空串（页面显示为「未知来源」）。
ALTER TABLE integration.mcp_tool_confirmations
    ADD COLUMN auth_type text NOT NULL DEFAULT '' CHECK (length(auth_type) <= 32);
