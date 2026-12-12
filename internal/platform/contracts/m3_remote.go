package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// M3：远程 Provider（remote.service@1）与 MCP 插件工具（mcp.tool@1）。
// 两个契约都走开放契约注册表（描述符 + providers.ext），不改 13 个内建 Provider 契约。

// RemoteMinCoreVersion 是首个理解远程服务与 MCP 插件工具声明的核心版本。
// 声明它们的清单必须声明 compatibility.urmail_version 下限不低于该版本，旧核心的 Catalog 才会过滤掉它们。
const RemoteMinCoreVersion = "2.7.0"

// M3 使用的 scope（普通 scope，由管理员批准）。
const (
	// ScopeRemoteService 允许应用把契约调用交给远程 HTTPS 服务实现（仅官方签名清单可用）。
	ScopeRemoteService = "remote.service:use"
	// ScopeMCPTool 允许应用向 MCP 暴露工具。具体调用还要经过成员授权与风险分级。
	ScopeMCPTool = "mcp.tool:expose"
)

// 远程协议版本。
const (
	RemoteProtocolV1 = plugingo.RemoteProtocolV1
)

// SupportedRemoteProtocols 是本核心支持的远程协议版本。其它版本的远程服务安装后处于 unsupported 状态。
func SupportedRemoteProtocols() []string { return []string{RemoteProtocolV1} }

// IsSupportedRemoteProtocol 报告协议是否受支持；空串视为 v1。
func IsSupportedRemoteProtocol(p string) bool {
	if p == "" {
		return true
	}
	return slices.Contains(SupportedRemoteProtocols(), p)
}

// 限额。
const (
	// MaxMCPToolDescriptionBytes 是工具描述长度上限（描述属于不可信输入，会被消毒后再暴露）。
	MaxMCPToolDescriptionBytes = 1024
	// MaxMCPInputSchemaBytes 是单个工具 input_schema 的大小上限。
	MaxMCPInputSchemaBytes = 8 << 10
	// MaxMCPToolsPerApp 限制单个应用声明的工具数。
	MaxMCPToolsPerApp = 32
	// MaxRemoteServicesPerApp 限制单个应用声明的远程服务数。
	MaxRemoteServicesPerApp = 4
)

const (
	m3IDPattern       = `^[a-z][a-z0-9_]{0,39}$`
	m3ContractPattern = `^[a-z][a-z0-9_]*(\\.[a-z][a-z0-9_]*)*@[1-9][0-9]{0,5}$`
)

const remoteServiceDeclSchema = `{
  "type": "object",
  "required": ["id", "contracts"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + m3IDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "endpoint": {"type": "string", "minLength": 12, "maxLength": 512, "pattern": "^https://"},
    "protocol": {"type": "string", "pattern": "^urmail-remote-v[1-9][0-9]{0,2}$"},
    "locality": {"type": "string", "enum": ["local", "cloud"]},
    "data_classes": {"type": "array", "maxItems": 16, "items": {"type": "string", "pattern": "^[a-z][a-z0-9_.:-]{0,31}$"}},
    "contracts": {"type": "array", "minItems": 1, "maxItems": 16, "items": {"type": "string", "pattern": "` + m3ContractPattern + `"}},
    "timeout_ms": {"type": "integer", "minimum": 100, "maximum": 30000},
    "max_concurrency": {"type": "integer", "minimum": 1, "maximum": 64}
  }
}`

const mcpToolDeclSchema = `{
  "type": "object",
  "required": ["id", "description", "input_schema", "risk"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + m3IDPattern + `"},
    "description": {"type": "string", "minLength": 1, "maxLength": 1024},
    "input_schema": {"type": "object"},
    "risk": {"type": "string", "enum": ["read", "write", "destructive"]},
    "service": {"type": "string", "pattern": "` + m3IDPattern + `"},
    "max_output_bytes": {"type": "integer", "minimum": 256, "maximum": 262144},
    "rate_limit_per_minute": {"type": "integer", "minimum": 1, "maximum": 600}
  }
}`

// M3ContractIDs 是 M3 新增的契约 ID。
func M3ContractIDs() []string {
	return []string{plugingo.ProviderRemoteService, plugingo.ProviderMCPTool}
}

// IsM3Contract 报告 id 是否是 M3 契约。
func IsM3Contract(id string) bool { return slices.Contains(M3ContractIDs(), id) }

// m3Descriptors 返回 M3 契约描述符。remote.service@1 是声明式的（核心直接读取声明，不调用应用）；
// mcp.tool@1 是 callable（WASM 实现的工具经 on_mcp_tool 调用）。
func m3Descriptors() []ContractDescriptor {
	return []ContractDescriptor{
		{
			ID: plugingo.ProviderRemoteService, Kind: ContractKindProvider, Mode: ContractModeDeclarative,
			Scopes:            []string{ScopeRemoteService},
			DeclarationSchema: json.RawMessage(remoteServiceDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderMCPTool, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_mcp_tool", TimeoutMS: 20000, Scopes: []string{ScopeMCPTool},
			DeclarationSchema: json.RawMessage(mcpToolDeclSchema), Status: StateActive,
		},
	}
}

// ErrRemoteFloor 表示清单使用了 M3 契约却没有声明足够高的 urmail_version 下限。
var ErrRemoteFloor = errors.New("contracts: manifest uses remote service / MCP tool contracts newer than its urmail_version floor")

// ValidateRemoteFloor 校验使用了 M3 契约（used 非空）的清单声明了不低于 RemoteMinCoreVersion 的下限。
func ValidateRemoteFloor(urmailVersionRange string, used []string) error {
	if len(used) == 0 {
		return nil
	}
	list := strings.Join(used, ", ")
	if strings.TrimSpace(urmailVersionRange) == "" {
		return fmt.Errorf("%w: %s require compatibility.urmail_version \">=%s\" or higher", ErrRemoteFloor, list, RemoteMinCoreVersion)
	}
	ok, err := RangeExcludesBelow(urmailVersionRange, RemoteMinCoreVersion)
	if err != nil {
		return fmt.Errorf("compatibility.urmail_version %q: %w", urmailVersionRange, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s require compatibility.urmail_version to exclude cores older than %s (got %q)",
			ErrRemoteFloor, list, RemoteMinCoreVersion, urmailVersionRange)
	}
	return nil
}

// RemoteServices 解析 providers.ext["remote.service@1"]。无法解析的条目被跳过（清单校验已拒绝它们）。
func (p Providers) RemoteServices() []plugingo.RemoteServiceDecl {
	raws := p.Ext[plugingo.ProviderRemoteService]
	out := make([]plugingo.RemoteServiceDecl, 0, len(raws))
	for _, raw := range raws {
		var d plugingo.RemoteServiceDecl
		if err := json.Unmarshal(raw, &d); err != nil || d.ID == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// MCPTools 解析 providers.ext["mcp.tool@1"]。
func (p Providers) MCPTools() []plugingo.MCPToolDecl {
	raws := p.Ext[plugingo.ProviderMCPTool]
	out := make([]plugingo.MCPToolDecl, 0, len(raws))
	for _, raw := range raws {
		var d plugingo.MCPToolDecl
		if err := json.Unmarshal(raw, &d); err != nil || d.ID == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// RemoteServiceFor 返回实现该契约的远程服务声明（按声明顺序的第一个）。
// mcp.tool@1 不走这里：它按工具的 service 字段逐个绑定，见 MCPToolService。
func (p Providers) RemoteServiceFor(contract string) (plugingo.RemoteServiceDecl, bool) {
	if contract == plugingo.ProviderMCPTool || contract == plugingo.ProviderRemoteService {
		return plugingo.RemoteServiceDecl{}, false
	}
	for _, s := range p.RemoteServices() {
		if slices.Contains(s.Contracts, contract) {
			return s, true
		}
	}
	return plugingo.RemoteServiceDecl{}, false
}

// RemoteServiceByID 按 ID 查找远程服务声明。
func (p Providers) RemoteServiceByID(id string) (plugingo.RemoteServiceDecl, bool) {
	for _, s := range p.RemoteServices() {
		if s.ID == id {
			return s, true
		}
	}
	return plugingo.RemoteServiceDecl{}, false
}

// MCPToolService 返回工具的实现服务：远程服务声明 + true，或 false 表示 WASM 实现 / 工具不存在。
func (p Providers) MCPToolService(toolID string) (plugingo.RemoteServiceDecl, bool) {
	for _, t := range p.MCPTools() {
		if t.ID != toolID {
			continue
		}
		if t.Service == "" {
			return plugingo.RemoteServiceDecl{}, false
		}
		return p.RemoteServiceByID(t.Service)
	}
	return plugingo.RemoteServiceDecl{}, false
}

// UsesRemote 报告应用是否声明了任何远程服务。
func (p Providers) UsesRemote() bool { return len(p.Ext[plugingo.ProviderRemoteService]) > 0 }

// UsesMCPTools 报告应用是否声明了 MCP 工具。
func (p Providers) UsesMCPTools() bool { return len(p.Ext[plugingo.ProviderMCPTool]) > 0 }

// DeclaredCallableContracts 返回应用声明了的全部 callable 契约（含完全由远程服务实现的）。
// CallableContracts 则只返回需要 WASM 导出函数的那部分。
func (p Providers) DeclaredCallableContracts() []string {
	return builtinDescriptors.CallableContracts(p)
}

// wasmCallable 过滤掉完全由远程服务实现的契约：它们不需要 WASM 导出函数。
func (p Providers) wasmCallable(ids []string) []string {
	if !p.UsesRemote() {
		return ids
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == plugingo.ProviderMCPTool {
			if slices.ContainsFunc(p.MCPTools(), func(t plugingo.MCPToolDecl) bool { return t.Service == "" }) {
				out = append(out, id)
			}
			continue
		}
		if _, remote := p.RemoteServiceFor(id); remote {
			continue
		}
		out = append(out, id)
	}
	return out
}

// m3AccessEntry 返回 M3 声明的内容敏感权限条目：端点、绑定契约、风险等级任何一项变化都必须重新批准
// （只用 id 作键会让「同名工具从 read 悄悄升级为 destructive」或「换一个远程端点」绕过审批）。
func m3AccessEntry(contract string, raw json.RawMessage) (string, bool) {
	switch contract {
	case plugingo.ProviderRemoteService:
		var d plugingo.RemoteServiceDecl
		if json.Unmarshal(raw, &d) != nil || d.ID == "" {
			return "", false
		}
		cs := slices.Clone(d.Contracts)
		slices.Sort(cs)
		return "ext:" + contract + ":" + d.ID + ":" + d.Endpoint + ":" + d.Protocol + ":" + strings.Join(cs, ","), true
	case plugingo.ProviderMCPTool:
		var d plugingo.MCPToolDecl
		if json.Unmarshal(raw, &d) != nil || d.ID == "" {
			return "", false
		}
		return "ext:" + contract + ":" + d.ID + ":" + d.Risk + ":" + d.Service, true
	}
	return "", false
}

// RemoteServiceCompat 是用于兼容性评估的远程服务摘要。
type RemoteServiceCompat struct {
	ID       string `json:"id"`
	Protocol string `json:"protocol,omitempty"`
}

// checkRemoteServices 评估远程服务声明：协议版本本核心不支持时，该服务被标记为 unsupported
// （休眠、其余契约照常生效），而不是让整个应用不兼容。
func checkRemoteServices(services []RemoteServiceCompat) []ContractInstallStatus {
	var states []ContractInstallStatus
	for _, s := range services {
		if IsSupportedRemoteProtocol(s.Protocol) {
			continue
		}
		states = append(states, ContractInstallStatus{
			Kind: "remote_service", ID: s.ID, State: InstallStateUnsupported,
			Reason: "remote protocol " + s.Protocol + " is not supported by this core (supported: " + strings.Join(SupportedRemoteProtocols(), ", ") + ")",
		})
	}
	return states
}
