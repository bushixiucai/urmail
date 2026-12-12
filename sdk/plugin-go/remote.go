package plugingo

import "encoding/json"

// M3：远程 Provider 与 MCP 插件工具。两个契约都登记在 providers.ext 下。
const (
	// ProviderRemoteService 声明一个由远程 HTTPS 服务实现的服务端点（声明式，不导出 WASM 函数）。
	// 它通过 contracts 数组把一组 callable 契约的调用改道到远程服务。
	ProviderRemoteService = "remote.service@1"
	// ProviderMCPTool 声明一个暴露给 MCP 客户端的工具（实现为 WASM 导出 on_mcp_tool 或远程服务）。
	ProviderMCPTool = "mcp.tool@1"
)

// 远程协议版本。核心只会向声明了它所支持的协议版本的远程服务发起调用。
const RemoteProtocolV1 = "urmail-remote-v1"

// MCP 工具风险等级。
const (
	MCPRiskRead        = "read"
	MCPRiskWrite       = "write"
	MCPRiskDestructive = "destructive"
)

// RemoteLocalityLocal / RemoteLocalityCloud declare whether a remote service runs
// inside the operator's local/private network or in a cloud/external destination.
const (
	RemoteLocalityLocal = "local"
	RemoteLocalityCloud = "cloud"
)

// RemoteServiceDecl 是 providers.ext["remote.service@1"] 的声明对象。
type RemoteServiceDecl struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key,omitempty"`
	// Endpoint 是默认的 HTTPS 基础地址（可选；管理员可在控制台改写 / 补全）。
	Endpoint string `json:"endpoint,omitempty"`
	// Protocol 为空等同 RemoteProtocolV1。
	Protocol string `json:"protocol,omitempty"`
	// Locality declares "local" or "cloud". Cloud services always require member
	// cloud consent before sending member data; local services still enforce cloud
	// consent whenever the actual resolved destination is a public IP.
	Locality string `json:"locality,omitempty"`
	// DataClasses lists the categories of member data processed by this service
	// (for example mail, calendar, contacts, search, ai, metadata).
	DataClasses []string `json:"data_classes,omitempty"`
	// Contracts 是由该服务实现（而不是 WASM）的 callable 契约 ID 列表。
	Contracts      []string `json:"contracts"`
	TimeoutMS      int      `json:"timeout_ms,omitempty"`
	MaxConcurrency int      `json:"max_concurrency,omitempty"`
}

// MCPToolDecl 是 providers.ext["mcp.tool@1"] 的声明对象。
type MCPToolDecl struct {
	// ID 是应用内的工具名；对外暴露为 "<app_id>.<id>"。
	ID          string          `json:"id"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	// Risk 取 MCPRiskRead / MCPRiskWrite / MCPRiskDestructive。
	Risk string `json:"risk"`
	// Service 非空表示由该 remote.service@1 声明的远程服务实现；为空表示由 WASM 导出 on_mcp_tool 实现。
	Service string `json:"service,omitempty"`
	// MaxOutputBytes 限制返回给 MCP 客户端的文本大小（核心另有硬上限）。
	MaxOutputBytes int `json:"max_output_bytes,omitempty"`
	// RateLimitPerMinute 是每用户每分钟调用上限（核心另有默认值与硬上限）。
	RateLimitPerMinute int `json:"rate_limit_per_minute,omitempty"`
}

// MCPToolResult 是 on_mcp_tool / 远程工具调用的 ProviderResponse.Data 约定：
// 返回文本（Text）与 / 或结构化结果（Structured）。核心会限制大小并对内容做不可信处理。
type MCPToolResult struct {
	Text       string          `json:"text,omitempty"`
	Structured json.RawMessage `json:"structured,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
}

// RemoteRequest 是核心向远程服务发起 Provider / MCP 工具调用时的 JSON 请求体
// （POST <endpoint>/urmail/v1/provider）。请求按 remotesig 包的规则签名，远程服务必须先验签再处理。
type RemoteRequest struct {
	Version   int    `json:"v"`
	AppID     string `json:"app_id"`
	ServiceID string `json:"service_id"`
	Contract  string `json:"contract"`
	// ID 是被调用的 Provider / 工具 ID（mcp.tool@1 时为工具名）。
	ID        string          `json:"id"`
	Operation string          `json:"operation,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	MailboxID int64           `json:"mailbox_id"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	// Callback 提供回调核心所需的短期凭据（见 DEVELOPER_GUIDE M3 一章）。
	Callback *RemoteCallback `json:"callback,omitempty"`
}

// RemoteCallback 是随调用附带的短期回调凭据。远程服务用它调用 POST <URL>（/api/plugin/v1/call），
// 令牌自动绑定本次调用的成员主体，≤120 秒有效，核心可随时撤销。
type RemoteCallback struct {
	URL       string `json:"url"`
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
}

// RemoteProviderPath 与 RemotePingPath 是远程服务必须实现的两个相对路径（拼接在端点基础路径之后）。
const (
	RemoteProviderPath = "/urmail/v1/provider"
	RemotePingPath     = "/urmail/v1/ping"
)
