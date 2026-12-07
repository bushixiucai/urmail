package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// VisibilityMode values for integration.plugin_visibility_policies.
const (
	VisibilityAll         = "all"
	VisibilityDomains     = "domains"
	VisibilityDepartments = "departments"
	VisibilityGroups      = "groups"
	VisibilityCustom      = "custom"
)

// ErrInvalidVisibilityMode is returned when a visibility policy mode is not supported.
var ErrInvalidVisibilityMode = errors.New("plugin: visibility_mode must be all, domains, departments, groups, or custom")

// VisibilityPolicy represents a row in integration.plugin_visibility_policies.
type VisibilityPolicy struct {
	PluginID       string    `json:"plugin_id"`
	VisibilityMode string    `json:"visibility_mode"`
	DomainIDs      []int64   `json:"domain_ids"`
	DepartmentIDs  []int64   `json:"department_ids"`
	GroupIDs       []int64   `json:"group_ids"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// MailboxPluginGrant represents a row in integration.mailbox_plugin_grants.
type MailboxPluginGrant struct {
	TenantID         int64      `json:"tenant_id"`
	MailboxID        int64      `json:"mailbox_id"`
	PluginID         string     `json:"plugin_id"`
	AddedToWorkspace bool       `json:"added_to_workspace"`
	GrantedScopes    []string   `json:"granted_scopes"`
	GrantedAt        time.Time  `json:"granted_at"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at,omitempty"`
}

// WorkspaceAccessStore abstracts persistence for plugin visibility policies and
// per-mailbox delegated scope grants.
type WorkspaceAccessStore interface {
	GetVisibilityPolicy(ctx context.Context, pluginID string) (VisibilityPolicy, error)
	SetVisibilityPolicy(ctx context.Context, policy VisibilityPolicy) (VisibilityPolicy, error)
	ListMailboxGrants(ctx context.Context, tenantID, mailboxID int64) ([]MailboxPluginGrant, error)
	GrantScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, scopes []string) (MailboxPluginGrant, error)
	RevokeGrant(ctx context.Context, tenantID, mailboxID int64, pluginID string) error
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
}

// PGWorkspaceAccessStore implements WorkspaceAccessStore against PostgreSQL.
type PGWorkspaceAccessStore struct {
	pool *pgxpool.Pool
}

// NewPGWorkspaceAccessStore returns a PostgreSQL-backed WorkspaceAccessStore.
func NewPGWorkspaceAccessStore(pool *pgxpool.Pool) *PGWorkspaceAccessStore {
	return &PGWorkspaceAccessStore{pool: pool}
}

var _ WorkspaceAccessStore = (*PGWorkspaceAccessStore)(nil)

// IsValidVisibilityMode reports whether mode is one of the supported visibility modes.
func IsValidVisibilityMode(mode string) bool {
	switch mode {
	case VisibilityAll, VisibilityDomains, VisibilityDepartments, VisibilityGroups, VisibilityCustom:
		return true
	default:
		return false
	}
}

// IsPluginVisibleToMailbox evaluates whether a plugin with policy is visible to
// a mailbox belonging to domainID, deptIDs, and groupIDs.
func IsPluginVisibleToMailbox(policy VisibilityPolicy, domainID int64, deptIDs, groupIDs []int64) bool {
	switch strings.TrimSpace(policy.VisibilityMode) {
	case "", VisibilityAll:
		return true
	case VisibilityDomains:
		return domainID > 0 && slices.Contains(policy.DomainIDs, domainID)
	case VisibilityDepartments:
		return hasAnyInt64(policy.DepartmentIDs, deptIDs)
	case VisibilityGroups:
		return hasAnyInt64(policy.GroupIDs, groupIDs)
	case VisibilityCustom:
		return (domainID > 0 && slices.Contains(policy.DomainIDs, domainID)) ||
			hasAnyInt64(policy.DepartmentIDs, deptIDs) ||
			hasAnyInt64(policy.GroupIDs, groupIDs)
	default:
		return false
	}
}

func hasAnyInt64(allowed, member []int64) bool {
	if len(allowed) == 0 || len(member) == 0 {
		return false
	}
	for _, id := range member {
		if id > 0 && slices.Contains(allowed, id) {
			return true
		}
	}
	return false
}

func normalizeIDSlice(ids []int64) []int64 {
	if len(ids) == 0 {
		return []int64{}
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func normalizeScopeSlice(scopes []string) []string {
	if len(scopes) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(scopes))
	seen := make(map[string]struct{}, len(scopes))
	for _, s := range scopes {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// GetVisibilityPolicy returns the visibility policy for pluginID, defaulting to "all"
// when no explicit row exists.
func (s *PGWorkspaceAccessStore) GetVisibilityPolicy(ctx context.Context, pluginID string) (VisibilityPolicy, error) {
	if s == nil || s.pool == nil {
		return VisibilityPolicy{}, ErrNilStore
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return VisibilityPolicy{}, fmt.Errorf("%w: empty plugin_id", ErrPluginNotFound)
	}

	var p VisibilityPolicy
	err := s.pool.QueryRow(ctx,
		`SELECT plugin_id, visibility_mode, domain_ids, department_ids, group_ids, updated_at
		   FROM integration.plugin_visibility_policies
		  WHERE plugin_id = $1`,
		pluginID,
	).Scan(&p.PluginID, &p.VisibilityMode, &p.DomainIDs, &p.DepartmentIDs, &p.GroupIDs, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return VisibilityPolicy{
			PluginID:       pluginID,
			VisibilityMode: VisibilityAll,
			DomainIDs:      []int64{},
			DepartmentIDs:  []int64{},
			GroupIDs:       []int64{},
		}, nil
	}
	if err != nil {
		return VisibilityPolicy{}, err
	}
	p.DomainIDs = normalizeIDSlice(p.DomainIDs)
	p.DepartmentIDs = normalizeIDSlice(p.DepartmentIDs)
	p.GroupIDs = normalizeIDSlice(p.GroupIDs)
	return p, nil
}

// SetVisibilityPolicy upserts a plugin's workspace visibility policy.
func (s *PGWorkspaceAccessStore) SetVisibilityPolicy(ctx context.Context, policy VisibilityPolicy) (VisibilityPolicy, error) {
	if s == nil || s.pool == nil {
		return VisibilityPolicy{}, ErrNilStore
	}
	policy.PluginID = strings.TrimSpace(policy.PluginID)
	if policy.PluginID == "" {
		return VisibilityPolicy{}, fmt.Errorf("%w: empty plugin_id", ErrPluginNotFound)
	}
	policy.VisibilityMode = strings.TrimSpace(policy.VisibilityMode)
	if !IsValidVisibilityMode(policy.VisibilityMode) {
		return VisibilityPolicy{}, ErrInvalidVisibilityMode
	}

	domainIDs := normalizeIDSlice(policy.DomainIDs)
	deptIDs := normalizeIDSlice(policy.DepartmentIDs)
	groupIDs := normalizeIDSlice(policy.GroupIDs)

	var out VisibilityPolicy
	err := s.pool.QueryRow(ctx,
		`INSERT INTO integration.plugin_visibility_policies
		     (plugin_id, visibility_mode, domain_ids, department_ids, group_ids, updated_at)
		 VALUES ($1, $2, $3, $4, $5, now())
		 ON CONFLICT (plugin_id) DO UPDATE
		 SET visibility_mode = EXCLUDED.visibility_mode,
		     domain_ids      = EXCLUDED.domain_ids,
		     department_ids  = EXCLUDED.department_ids,
		     group_ids       = EXCLUDED.group_ids,
		     updated_at      = now()
		 RETURNING plugin_id, visibility_mode, domain_ids, department_ids, group_ids, updated_at`,
		policy.PluginID, policy.VisibilityMode, domainIDs, deptIDs, groupIDs,
	).Scan(&out.PluginID, &out.VisibilityMode, &out.DomainIDs, &out.DepartmentIDs, &out.GroupIDs, &out.UpdatedAt)
	if err != nil {
		return VisibilityPolicy{}, err
	}
	out.DomainIDs = normalizeIDSlice(out.DomainIDs)
	out.DepartmentIDs = normalizeIDSlice(out.DepartmentIDs)
	out.GroupIDs = normalizeIDSlice(out.GroupIDs)
	return out, nil
}

// ListMailboxGrants returns all plugin grants (active or revoked) for a mailbox.
func (s *PGWorkspaceAccessStore) ListMailboxGrants(ctx context.Context, tenantID, mailboxID int64) ([]MailboxPluginGrant, error) {
	if s == nil || s.pool == nil {
		return nil, ErrNilStore
	}
	if tenantID <= 0 {
		return nil, ErrInvalidTenantID
	}
	if mailboxID <= 0 {
		return []MailboxPluginGrant{}, nil
	}

	rows, err := s.pool.Query(ctx,
		`SELECT tenant_id, mailbox_id, plugin_id, added_to_workspace,
		        COALESCE(granted_scopes, '{}'), granted_at, revoked_at, updated_at
		   FROM integration.mailbox_plugin_grants
		  WHERE tenant_id = $1 AND mailbox_id = $2
		  ORDER BY plugin_id ASC`,
		tenantID, mailboxID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]MailboxPluginGrant, 0)
	for rows.Next() {
		var g MailboxPluginGrant
		if err := rows.Scan(
			&g.TenantID, &g.MailboxID, &g.PluginID, &g.AddedToWorkspace,
			&g.GrantedScopes, &g.GrantedAt, &g.RevokedAt, &g.UpdatedAt,
		); err != nil {
			return nil, err
		}
		g.GrantedScopes = normalizeScopeSlice(g.GrantedScopes)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GrantScopes records or refreshes a mailbox's consent grant for pluginID and
// marks added_to_workspace = true.
func (s *PGWorkspaceAccessStore) GrantScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, scopes []string) (MailboxPluginGrant, error) {
	if s == nil || s.pool == nil {
		return MailboxPluginGrant{}, ErrNilStore
	}
	if tenantID <= 0 {
		return MailboxPluginGrant{}, ErrInvalidTenantID
	}
	pluginID = strings.TrimSpace(pluginID)
	if mailboxID <= 0 || pluginID == "" {
		return MailboxPluginGrant{}, fmt.Errorf("%w: mailbox_id and plugin_id are required", ErrPluginNotFound)
	}

	cleanScopes := normalizeScopeSlice(scopes)
	var out MailboxPluginGrant
	err := s.pool.QueryRow(ctx,
		`INSERT INTO integration.mailbox_plugin_grants
		     (tenant_id, mailbox_id, plugin_id, added_to_workspace, granted_scopes, granted_at, revoked_at, updated_at)
		 VALUES ($1, $2, $3, true, $4, now(), NULL, now())
		 ON CONFLICT (tenant_id, mailbox_id, plugin_id) DO UPDATE
		 SET added_to_workspace = true,
		     granted_scopes     = EXCLUDED.granted_scopes,
		     granted_at         = now(),
		     revoked_at         = NULL,
		     updated_at         = now()
		 RETURNING tenant_id, mailbox_id, plugin_id, added_to_workspace,
		           COALESCE(granted_scopes, '{}'), granted_at, revoked_at, updated_at`,
		tenantID, mailboxID, pluginID, cleanScopes,
	).Scan(
		&out.TenantID, &out.MailboxID, &out.PluginID, &out.AddedToWorkspace,
		&out.GrantedScopes, &out.GrantedAt, &out.RevokedAt, &out.UpdatedAt,
	)
	if err != nil {
		return MailboxPluginGrant{}, err
	}
	out.GrantedScopes = normalizeScopeSlice(out.GrantedScopes)
	return out, nil
}

// RevokeGrant marks a mailbox's plugin grant as revoked and sets added_to_workspace = false.
func (s *PGWorkspaceAccessStore) RevokeGrant(ctx context.Context, tenantID, mailboxID int64, pluginID string) error {
	if s == nil || s.pool == nil {
		return ErrNilStore
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	pluginID = strings.TrimSpace(pluginID)
	if mailboxID <= 0 || pluginID == "" {
		return nil
	}

	_, err := s.pool.Exec(ctx,
		`UPDATE integration.mailbox_plugin_grants
		    SET added_to_workspace = false,
		        revoked_at = COALESCE(revoked_at, now()),
		        updated_at = now()
		  WHERE tenant_id = $1 AND mailbox_id = $2 AND plugin_id = $3`,
		tenantID, mailboxID, pluginID,
	)
	return err
}

// HasDelegatedScopes reports whether the mailbox holds an active, unrevoked grant
// for pluginID containing all requiredScopes.
func (s *PGWorkspaceAccessStore) HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error) {
	if s == nil || s.pool == nil {
		return false, ErrNilStore
	}
	if tenantID <= 0 {
		return false, ErrInvalidTenantID
	}
	cleanReq := normalizeScopeSlice(requiredScopes)
	if len(cleanReq) == 0 {
		return true, nil
	}
	pluginID = strings.TrimSpace(pluginID)
	if mailboxID <= 0 || pluginID == "" {
		return false, nil
	}

	var granted []string
	var added bool
	err := s.pool.QueryRow(ctx,
		`SELECT added_to_workspace, COALESCE(granted_scopes, '{}')
		   FROM integration.mailbox_plugin_grants
		  WHERE tenant_id = $1 AND mailbox_id = $2 AND plugin_id = $3
		    AND revoked_at IS NULL`,
		tenantID, mailboxID, pluginID,
	).Scan(&added, &granted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !added {
		return false, nil
	}
	for _, req := range cleanReq {
		if !slices.Contains(granted, req) {
			return false, nil
		}
	}
	return true, nil
}
