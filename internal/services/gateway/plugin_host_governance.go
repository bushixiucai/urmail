package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// pgPluginGovernance implements PluginWorkspaceGovernanceStore on top of PostgreSQL.
// It is wired explicitly into PluginHostDeps.Governance; the data plane denies every
// mailbox operation when no governance store is configured (fail-closed).
type pgPluginGovernance struct {
	plugins *plugin.Service
	access  *plugin.PGWorkspaceAccessStore
	pool    *pgxpool.Pool
}

var _ PluginWorkspaceGovernanceStore = (*pgPluginGovernance)(nil)

func newPGPluginGovernance(plugins *plugin.Service, pool *pgxpool.Pool) *pgPluginGovernance {
	return &pgPluginGovernance{
		plugins: plugins,
		access:  plugin.NewPGWorkspaceAccessStore(pool),
		pool:    pool,
	}
}

// IsPluginVisibleToMailbox uses the same effective scope as workspace applications.
func (g *pgPluginGovernance) IsPluginVisibleToMailbox(ctx context.Context, pluginID string, mailboxID int64) (bool, error) {
	if g == nil || g.access == nil {
		return false, errors.New("plugin governance is not configured")
	}
	return g.access.IsEnabled(ctx, plugin.AppPlugin, pluginID, plugin.BuiltinTenantID, mailboxID)
}

// IsPluginAllowedForMailbox applies the operator-managed domain_scope of the plugin to
// the mailbox's domain (integration.plugins.domain_scope + plugin_domain_scopes).
func (g *pgPluginGovernance) IsPluginAllowedForMailbox(ctx context.Context, pluginID string, mailboxID int64) (bool, error) {
	if g == nil || g.plugins == nil {
		return false, errors.New("plugin governance is not configured")
	}
	var domainID int64
	if g.pool != nil && mailboxID > 0 {
		err := g.pool.QueryRow(ctx,
			`SELECT COALESCE(domain_id, 0) FROM public.mailboxes WHERE id = $1 AND tenant_id = $2`,
			mailboxID, plugin.BuiltinTenantID,
		).Scan(&domainID)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return g.plugins.IsPluginAllowedForDomain(ctx, pluginID, domainID)
}

// GetMailboxPluginGrant returns the mailbox's consent record for the plugin, if any.
func (g *pgPluginGovernance) GetMailboxPluginGrant(ctx context.Context, pluginID string, mailboxID int64) (plugin.MailboxPluginGrant, bool, error) {
	if g == nil || g.access == nil {
		return plugin.MailboxPluginGrant{}, false, errors.New("plugin governance is not configured")
	}
	grants, err := g.access.ListMailboxGrants(ctx, plugin.BuiltinTenantID, mailboxID)
	if err != nil {
		return plugin.MailboxPluginGrant{}, false, err
	}
	for _, grant := range grants {
		if grant.PluginID == pluginID {
			return grant, true, nil
		}
	}
	return plugin.MailboxPluginGrant{}, false, nil
}

// GetPluginAccountLinkingPolicy reports whether the plugin's manifest requires per-user
// account links and which scopes it asks users to delegate.
func (g *pgPluginGovernance) GetPluginAccountLinkingPolicy(ctx context.Context, pluginID string) (bool, []string, error) {
	if g == nil || g.plugins == nil {
		return false, nil, errors.New("plugin governance is not configured")
	}
	rec, err := g.plugins.GetPlugin(ctx, strings.TrimSpace(pluginID))
	if err != nil {
		return false, nil, err
	}
	return rec.Manifest.SupportsAccountLinking(), slices.Clone(rec.Manifest.DelegatedScopes), nil
}

// selfCheckPluginHostGovernance logs whether the data plane has a governance store. A
// missing store is not fatal for the core, but every mailbox operation is then denied
// (fail-closed), so the condition must be loud at startup.
func selfCheckPluginHostGovernance(logger *zap.Logger, deps *PluginHostDeps) bool {
	if logger == nil {
		return deps != nil && (deps.Governance != nil || storeHasGovernance(deps.Store))
	}
	if deps == nil || (deps.Governance == nil && !storeHasGovernance(deps.Store)) {
		logger.Error("plugin governance store is not configured: all plugin mailbox operations will be denied (fail-closed)")
		return false
	}
	logger.Info("plugin governance self-check passed: visibility, domain_scope and consent checks are enforced")
	return true
}

func storeHasGovernance(store PluginHostStore) bool {
	_, ok := store.(PluginWorkspaceGovernanceStore)
	return ok
}
