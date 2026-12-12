package engine

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Decision 是四层授权复核的结论（§10）。
type Decision struct {
	OK     bool
	Reason string // 失败时的稳定码（state_reason）
}

// Authorizer 复核链路的回写授权：L0 实例、L1 租户策略（含直连 DAV 主机白名单）、L2 应用（插件写 scope ∩ 成员委托 + AppAccess）、
// L3 成员同意。任一层失效 → suspended（调用方处理）。只读链路（direction='pull'）不受这些层约束。
type Authorizer interface {
	Authorize(ctx context.Context, l *Link, pol synctypes.Policy, sw Switches) (Decision, error)
}

type layeredAuthorizer struct{ pool *db.Pool }

// NewAuthorizer 返回默认的四层授权复核器。
func NewAuthorizer(pool *db.Pool) Authorizer { return layeredAuthorizer{pool: pool} }

func (a layeredAuthorizer) Authorize(ctx context.Context, l *Link, pol synctypes.Policy, sw Switches) (Decision, error) {
	if !l.Writable() {
		return Decision{OK: true}, nil
	}
	// L0 实例开关。
	if !sw.Writable {
		return Decision{Reason: ReasonInstanceDisabled}, nil
	}
	if l.Kind == synctypes.KindContacts && !sw.ContactsWritable {
		return Decision{Reason: ReasonContactsDisabled}, nil
	}
	// L1 租户策略。
	if !pol.WritableEnabled {
		return Decision{Reason: ReasonPolicyDisabled}, nil
	}
	if !l.IsProvider() {
		if pol.DirectDAVWritable != "allowlist" || !hostAllowed(l.Endpoint, pol.DirectDAVHosts) {
			return Decision{Reason: ReasonHostNotAllowed}, nil
		}
	} else if d, err := a.checkProviderWrite(ctx, l); err != nil || !d.OK { // L2
		return d, err
	}
	// L3 成员同意。
	if l.WritableConsent == "" || l.WritableEnabledAt == nil {
		return Decision{Reason: ReasonConsentMissing}, nil
	}
	return Decision{OK: true}, nil
}

func hostAllowed(endpoint string, allow []string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range allow {
		h = strings.ToLower(strings.TrimSpace(h))
		switch {
		case h == "":
		case h == host:
			return true
		case strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:]) && len(host) > len(h)-1:
			return true
		}
	}
	return false
}

// syncContract 返回 kind 对应的可写同步契约与 scope。
func syncContract(kind synctypes.Kind) (contract, scope string) {
	if kind == synctypes.KindContacts {
		return "source.contacts.sync@1", "source.contacts:write"
	}
	return "source.calendar.sync@1", "source.calendar:write"
}

func (a layeredAuthorizer) checkProviderWrite(ctx context.Context, l *Link) (Decision, error) {
	if a.pool == nil {
		return Decision{Reason: ReasonGrantRevoked}, nil
	}
	pluginID := l.pluginID()
	rest := strings.TrimPrefix(l.Endpoint, "provider://")
	_, sourceID, _ := strings.Cut(rest, "/")
	rec, err := plugin.NewPGStore(a.pool.Pool).GetPlugin(ctx, pluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return Decision{Reason: ReasonGrantRevoked}, nil
	}
	if err != nil {
		return Decision{}, err
	}
	contract, scope := syncContract(l.Kind)
	if !rec.ApprovedByOperator || !rec.Enabled {
		return Decision{Reason: ReasonGrantRevoked}, nil
	}
	if rec.Manifest.Providers == nil || !rec.Manifest.Providers.Declares(contract, sourceID) && !declaresSync(rec, contract) ||
		!slices.Contains(rec.ApprovedScopes, scope) || !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
		return Decision{Reason: ReasonWriteScopeRevoked}, nil
	}
	access := plugin.NewPGWorkspaceAccessStore(a.pool.Pool)
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, l.TenantID, l.MailboxID)
	if err != nil {
		return Decision{}, err
	}
	if !enabled {
		return Decision{Reason: ReasonGrantRevoked}, nil
	}
	ok, err := access.HasDelegatedScopes(ctx, l.TenantID, l.MailboxID, rec.ID, []string{scope})
	if err != nil {
		return Decision{}, err
	}
	if !ok {
		return Decision{Reason: ReasonWriteScopeRevoked}, nil
	}
	return Decision{OK: true}, nil
}

// declaresSync 报告插件是否以任意 id 声明了该同步契约（ext 声明的 id 与来源 id 之间的映射由适配器负责）。
func declaresSync(rec plugin.PluginRecord, contract string) bool {
	return rec.Manifest.Providers != nil && len(rec.Manifest.Providers.SyncDecls(contract)) > 0
}
