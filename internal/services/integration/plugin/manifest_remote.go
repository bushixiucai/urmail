package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
)

// M3 远程 Provider 与 MCP 插件工具对清单的静态约束。通用部分（契约已注册、scope 已声明、
// 声明符合 declaration_schema）由 validateProviderExt 完成；这里补充描述符 schema 表达不了的跨字段规则。

// remoteUsed 返回清单使用了的 M3 契约（用于下限校验与报错）。
func remoteUsed(m *Manifest) []string {
	if m.Providers == nil {
		return nil
	}
	var used []string
	for _, id := range contracts.M3ContractIDs() {
		if len(m.Providers.Ext[id]) > 0 {
			used = append(used, "providers.ext "+id)
		}
	}
	return used
}

// UsesRemoteServices 报告清单是否声明了远程服务。安装闸门据此要求官方签名。
func (m Manifest) UsesRemoteServices() bool {
	return m.Providers != nil && m.Providers.UsesRemote()
}

// RemoteServiceDecls 返回清单声明的远程服务。
func (m Manifest) RemoteServiceDecls() []plugingo.RemoteServiceDecl {
	if m.Providers == nil {
		return nil
	}
	return m.Providers.RemoteServices()
}

// MCPToolDecls 返回清单声明的 MCP 工具。
func (m Manifest) MCPToolDecls() []plugingo.MCPToolDecl {
	if m.Providers == nil {
		return nil
	}
	return m.Providers.MCPTools()
}

// mcpToolIDPattern：应用内工具名。不含 "."，使 "<app_id>.<tool>" 在最后一个点处可无歧义拆分。
var mcpToolIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

func validateRemoteManifest(m *Manifest) error {
	if err := contracts.ValidateRemoteFloor(m.Compatibility.UrmailVersion, remoteUsed(m)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if m.Providers == nil {
		return nil
	}
	services, err := validateRemoteServiceDecls(m)
	if err != nil {
		return err
	}
	return validateMCPToolDecls(m, services)
}

func validateRemoteServiceDecls(m *Manifest) (map[string]plugingo.RemoteServiceDecl, error) {
	p := m.Providers
	decls := p.RemoteServices()
	if len(decls) == 0 {
		return map[string]plugingo.RemoteServiceDecl{}, nil
	}
	if len(decls) > contracts.MaxRemoteServicesPerApp {
		return nil, fmt.Errorf("%w: providers.ext[%q] declares %d services, max %d",
			ErrInvalidManifest, plugingo.ProviderRemoteService, len(decls), contracts.MaxRemoteServicesPerApp)
	}
	// 远程服务把数据送出核心，必须由管理员批准的 scope 授权（不能只放在 delegated_scopes 里由成员同意）。
	if !slices.Contains(m.Scopes, contracts.ScopeRemoteService) {
		return nil, fmt.Errorf("%w: providers.ext[%q] requires %q in scopes (admin approval)",
			ErrInvalidManifest, plugingo.ProviderRemoteService, contracts.ScopeRemoteService)
	}
	declared := p.DeclaredCallableContracts()
	byID := make(map[string]plugingo.RemoteServiceDecl, len(decls))
	bound := make(map[string]string)
	for _, d := range decls {
		byID[d.ID] = d
		if d.Endpoint != "" {
			if _, err := remotehttp.ParseEndpoint(d.Endpoint); err != nil {
				return nil, fmt.Errorf("%w: remote service %q endpoint: %w", ErrInvalidManifest, d.ID, err)
			}
		}
		if d.LabelKey != "" && !tokenPattern.MatchString(d.LabelKey) {
			return nil, fmt.Errorf("%w: remote service %q has invalid label_key", ErrInvalidManifest, d.ID)
		}
		for _, c := range d.Contracts {
			desc, ok := contracts.BuiltinDescriptors().Lookup(c)
			switch {
			case !ok || desc.Mode != contracts.ContractModeCallable || desc.Status == contracts.StateRemoved:
				return nil, fmt.Errorf("%w: remote service %q: contract %q is not a callable contract", ErrInvalidManifest, d.ID, c)
			case c == plugingo.ProviderMCPTool:
				return nil, fmt.Errorf("%w: remote service %q: bind MCP tools with the tool's own \"service\" field, not through contracts", ErrInvalidManifest, d.ID)
			case !slices.Contains(declared, c):
				return nil, fmt.Errorf("%w: remote service %q binds %q but the application declares no provider for it", ErrInvalidManifest, d.ID, c)
			}
			if other, dup := bound[c]; dup {
				return nil, fmt.Errorf("%w: contract %q is bound to both remote services %q and %q", ErrInvalidManifest, c, other, d.ID)
			}
			bound[c] = d.ID
		}
	}
	return byID, nil
}

func validateMCPToolDecls(m *Manifest, services map[string]plugingo.RemoteServiceDecl) error {
	tools := m.Providers.MCPTools()
	if len(tools) == 0 {
		return nil
	}
	if len(tools) > contracts.MaxMCPToolsPerApp {
		return fmt.Errorf("%w: providers.ext[%q] declares %d tools, max %d",
			ErrInvalidManifest, plugingo.ProviderMCPTool, len(tools), contracts.MaxMCPToolsPerApp)
	}
	// 工具被成员的 MCP 客户端调用，必须由成员显式授权（delegated_scopes）；管理员批准在 scopes。
	if !slices.Contains(m.DelegatedScopes, contracts.ScopeMCPTool) || !slices.Contains(m.Scopes, contracts.ScopeMCPTool) {
		return fmt.Errorf("%w: providers.ext[%q] requires %q in both scopes (admin approval) and delegated_scopes (member consent)",
			ErrInvalidManifest, plugingo.ProviderMCPTool, contracts.ScopeMCPTool)
	}
	seen := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		if !mcpToolIDPattern.MatchString(t.ID) {
			return fmt.Errorf("%w: mcp tool id %q must match %s", ErrInvalidManifest, t.ID, mcpToolIDPattern)
		}
		if _, dup := seen[t.ID]; dup {
			return fmt.Errorf("%w: duplicate mcp tool id %q", ErrInvalidManifest, t.ID)
		}
		seen[t.ID] = struct{}{}
		switch t.Risk {
		case plugingo.MCPRiskRead, plugingo.MCPRiskWrite, plugingo.MCPRiskDestructive:
		default:
			return fmt.Errorf("%w: mcp tool %q risk must be read, write or destructive", ErrInvalidManifest, t.ID)
		}
		if t.MaxOutputBytes < 0 || t.RateLimitPerMinute < 0 {
			return fmt.Errorf("%w: mcp tool %q limits must not be negative", ErrInvalidManifest, t.ID)
		}
		if err := ValidateMCPToolText(t.Description); err != nil {
			return fmt.Errorf("%w: mcp tool %q description: %w", ErrInvalidManifest, t.ID, err)
		}
		if len(t.InputSchema) > contracts.MaxMCPInputSchemaBytes {
			return fmt.Errorf("%w: mcp tool %q input_schema exceeds %d bytes", ErrInvalidManifest, t.ID, contracts.MaxMCPInputSchemaBytes)
		}
		if err := contracts.ValidateSchemaDocument(t.InputSchema); err != nil {
			return fmt.Errorf("%w: mcp tool %q input_schema: %w", ErrInvalidManifest, t.ID, err)
		}
		if err := validateToolInputSchemaShape(t.InputSchema); err != nil {
			return fmt.Errorf("%w: mcp tool %q input_schema: %w", ErrInvalidManifest, t.ID, err)
		}
		if t.Service != "" {
			if _, ok := services[t.Service]; !ok {
				return fmt.Errorf("%w: mcp tool %q references unknown remote service %q", ErrInvalidManifest, t.ID, t.Service)
			}
		}
	}
	return nil
}

// ValidateMCPToolText 检查工具描述 / 说明文本：必须是合法 UTF-8，不含控制字符（换行与制表除外）、
// 双向覆盖字符与零宽字符。这些字符常被用来向 LLM 隐藏指令（提示注入）。
func ValidateMCPToolText(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("must be valid UTF-8")
	}
	if strings.TrimSpace(s) == "" {
		return errors.New("must not be blank")
	}
	if len(s) > contracts.MaxMCPToolDescriptionBytes {
		return fmt.Errorf("exceeds %d bytes", contracts.MaxMCPToolDescriptionBytes)
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || isInvisibleFormatRune(r) {
			return fmt.Errorf("contains a control or invisible formatting character (U+%04X)", r)
		}
	}
	return nil
}

func isInvisibleFormatRune(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F, // 零宽 / 方向标记
		r >= 0x202A && r <= 0x202E, // 双向嵌入 / 覆盖
		r >= 0x2060 && r <= 0x2064, // word joiner 等
		r >= 0x2066 && r <= 0x2069, // 双向隔离
		r == 0xFEFF, r == 0x00AD, r == 0x061C, r == 0x180E,
		r >= 0xE0000 && r <= 0xE007F: // Unicode tag 字符（常见的隐形提示注入载体）
		return true
	}
	return false
}

// validateToolInputSchemaShape 要求 MCP 工具的 input_schema 顶层是 type=object。
func validateToolInputSchemaShape(schema []byte) error {
	var doc struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(schema, &doc); err != nil {
		return err
	}
	if doc.Type != "object" {
		return errors.New("top-level type must be \"object\"")
	}
	return nil
}

// IsValidMCPToolID 报告 id 是否是合法的应用内 MCP 工具名（不含 "."）。
func IsValidMCPToolID(id string) bool { return mcpToolIDPattern.MatchString(id) }
