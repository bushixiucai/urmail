package plugin

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Application kinds distinguish package, built-in and task policy keys. Tiers define their default access.
const (
	AppBuiltin   = "builtin"
	AppPlugin    = "plugin"
	AppAITask    = "ai_task"
	TierAlways   = "always"
	TierDefault  = "default"
	TierOptional = "optional"
)

// BuiltinApp is a core workspace application and its availability tier.
type BuiltinApp struct {
	ID   string `json:"id"`
	Tier string `json:"tier"`
}

// BuiltinApps lists the core applications in navigation order.
func BuiltinApps() []BuiltinApp {
	return []BuiltinApp{{"mail", TierAlways}, {"contacts", TierAlways}, {"calendar", TierAlways}, {"tasks", TierDefault}, {"notes", TierDefault}}
}

func builtinTier(id string) string {
	for _, app := range BuiltinApps() {
		if app.ID == id {
			return app.Tier
		}
	}
	return ""
}

// ErrImmutableApp reports an attempted scope change to an always-enabled application.
var ErrImmutableApp = errors.New("always-enabled app has no editable policy")

func validApp(kind, id string) bool {
	switch kind {
	case AppBuiltin:
		return builtinTier(id) != ""
	case AppPlugin:
		return pluginIDPattern.MatchString(id)
	case AppAITask:
		return strings.TrimSpace(id) != ""
	}
	return false
}

// GetAppPolicy returns the stored audience or the default for the application kind.
func (s *PGWorkspaceAccessStore) GetAppPolicy(ctx context.Context, kind, id string) (VisibilityPolicy, error) {
	if s == nil || s.pool == nil {
		return VisibilityPolicy{}, ErrNilStore
	}
	if !validApp(kind, id) {
		return VisibilityPolicy{}, ErrPluginNotFound
	}
	p := VisibilityPolicy{PluginID: id, VisibilityMode: VisibilityAll}
	if kind == AppBuiltin && builtinTier(id) == TierAlways {
		return p, nil
	}
	err := s.pool.QueryRow(ctx, `SELECT visibility_mode, domain_ids, department_ids, group_ids,
        deny_all, denied_domain_ids, denied_department_ids, denied_group_ids, updated_at
        FROM integration.app_access_policies WHERE app_kind=$1 AND app_id=$2`, kind, id).
		Scan(&p.VisibilityMode, &p.DomainIDs, &p.DepartmentIDs, &p.GroupIDs, &p.DenyAll, &p.DeniedDomainIDs,
			&p.DeniedDepartmentIDs, &p.DeniedGroupIDs, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		if kind == AppPlugin {
			p.VisibilityMode = VisibilityCustom
		}
		return p, nil
	}
	return p, err
}

// SetAppPolicy persists a typed audience after checking that the application is configurable.
func (s *PGWorkspaceAccessStore) SetAppPolicy(ctx context.Context, kind string, p VisibilityPolicy) (VisibilityPolicy, error) {
	if s == nil || s.pool == nil {
		return VisibilityPolicy{}, ErrNilStore
	}
	p.PluginID = strings.TrimSpace(p.PluginID)
	p.VisibilityMode = strings.TrimSpace(p.VisibilityMode)
	if !validApp(kind, p.PluginID) {
		return VisibilityPolicy{}, ErrPluginNotFound
	}
	if kind == AppBuiltin && builtinTier(p.PluginID) == TierAlways {
		return VisibilityPolicy{}, ErrImmutableApp
	}
	if !IsValidVisibilityMode(p.VisibilityMode) {
		return VisibilityPolicy{}, ErrInvalidVisibilityMode
	}
	p.DomainIDs = normalizeIDSlice(p.DomainIDs)
	p.DepartmentIDs = normalizeIDSlice(p.DepartmentIDs)
	p.GroupIDs = normalizeIDSlice(p.GroupIDs)
	p.DeniedDomainIDs = normalizeIDSlice(p.DeniedDomainIDs)
	p.DeniedDepartmentIDs = normalizeIDSlice(p.DeniedDepartmentIDs)
	p.DeniedGroupIDs = normalizeIDSlice(p.DeniedGroupIDs)
	err := s.pool.QueryRow(ctx, `INSERT INTO integration.app_access_policies
        (app_kind, app_id, visibility_mode, domain_ids, department_ids, group_ids, deny_all,
        denied_domain_ids, denied_department_ids, denied_group_ids)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
        ON CONFLICT (app_kind,app_id) DO UPDATE SET visibility_mode=EXCLUDED.visibility_mode,
        domain_ids=EXCLUDED.domain_ids, department_ids=EXCLUDED.department_ids, group_ids=EXCLUDED.group_ids,
        deny_all=EXCLUDED.deny_all, denied_domain_ids=EXCLUDED.denied_domain_ids,
        denied_department_ids=EXCLUDED.denied_department_ids, denied_group_ids=EXCLUDED.denied_group_ids,
        updated_at=now() RETURNING updated_at`, kind, p.PluginID, p.VisibilityMode, p.DomainIDs, p.DepartmentIDs, p.GroupIDs,
		p.DenyAll, p.DeniedDomainIDs, p.DeniedDepartmentIDs, p.DeniedGroupIDs).Scan(&p.UpdatedAt)
	return p, err
}

// ResolveMailboxAudience reads the mailbox and both membership sets in a single snapshot.
// A missing mailbox or any lookup failure must never silently turn a deny-list into an allow.
func (s *PGWorkspaceAccessStore) ResolveMailboxAudience(ctx context.Context, tenantID, mailboxID int64) (domainID int64, depts, groups []int64, err error) {
	if s == nil || s.pool == nil {
		return 0, nil, nil, ErrNilStore
	}
	err = s.pool.QueryRow(ctx, `SELECT m.domain_id,
        ARRAY(SELECT dm.department_id FROM identity.department_members dm
              JOIN identity.departments d ON d.id=dm.department_id
              WHERE dm.mailbox_id=m.id AND d.tenant_id=m.tenant_id),
        ARRAY(SELECT gm.group_id FROM identity.group_members gm
              JOIN identity.groups g ON g.id=gm.group_id
              WHERE gm.mailbox_id=m.id AND g.tenant_id=m.tenant_id)
        FROM public.mailboxes m WHERE m.tenant_id=$1 AND m.id=$2`, tenantID, mailboxID).
		Scan(&domainID, &depts, &groups)
	return
}

// IsEnabled checks the current mailbox audience, application policy and, for packages,
// the runtime enablement and install-domain scope. Delegated grants are checked separately.
func (s *PGWorkspaceAccessStore) IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error) {
	if !validApp(kind, id) || tenantID <= 0 || mailboxID <= 0 {
		return false, nil
	}
	domain, depts, groups, err := s.ResolveMailboxAudience(ctx, tenantID, mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	policy, err := s.GetAppPolicy(ctx, kind, id)
	if err != nil {
		return false, err
	}
	if !IsPluginVisibleToMailbox(policy, domain, depts, groups) {
		return false, nil
	}
	if kind != AppPlugin {
		return true, nil
	}
	var allowed bool
	err = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.plugins p
        WHERE p.id=$1 AND p.enabled AND (p.status='running' OR
        (p.status='pending_reapproval' AND p.active_version<>'' AND p.approved_by_operator)) AND (p.domain_scope='all' OR
        (p.domain_scope='selected' AND EXISTS(SELECT 1 FROM integration.plugin_domain_scopes ds
        WHERE ds.plugin_id=p.id AND ds.domain_id=$2))))`, id, domain).Scan(&allowed)
	return allowed, err
}
