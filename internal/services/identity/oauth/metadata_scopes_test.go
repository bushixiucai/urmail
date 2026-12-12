package oauth

import (
	"slices"
	"testing"
)

// MCP 应用工具的三个风险 scope 必须出现在授权服务器 / 受保护资源元数据里（客户端据此发现并向成员请求），
// 且 apps:destructive 只以字面量出现，不存在会隐式包含它的通配项（如 apps:*）。
func TestMetadataAdvertisesAppToolScopesWithoutWildcard(t *testing.T) {
	for name, scopes := range map[string][]string{
		"authorization server": AuthorizationServerMetadata("https://mail.example.test").ScopesSupported,
		"protected resource":   ProtectedResourceMetadata("https://mail.example.test/mcp", "https://mail.example.test").ScopesSupported,
	} {
		for _, want := range []string{"apps:read", "apps:write", "apps:destructive"} {
			if !slices.Contains(scopes, want) {
				t.Errorf("%s metadata is missing %q: %v", name, want, scopes)
			}
		}
		for _, bad := range []string{"*", "apps:*"} {
			if slices.Contains(scopes, bad) {
				t.Errorf("%s metadata must not advertise wildcard %q", name, bad)
			}
		}
	}
}
