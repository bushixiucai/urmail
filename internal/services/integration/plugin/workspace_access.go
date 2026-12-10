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

// Positive scope modes. An empty custom allow-list matches no mailbox.
const (
	VisibilityAll         = "all"
	VisibilityDomains     = "domains"
	VisibilityDepartments = "departments"
	VisibilityGroups      = "groups"
	VisibilityCustom      = "custom"
)

// ErrInvalidVisibilityMode is returned when a visibility policy mode is not supported.
var ErrInvalidVisibilityMode = errors.New("plugin: visibility_mode must be all, domains, departments, groups, or custom")

// VisibilityPolicy identifies the allowed and explicitly denied mailbox audiences.
type VisibilityPolicy struct {
	PluginID            string    `json:"plugin_id"`
	VisibilityMode      string    `json:"visibility_mode"`
	DomainIDs           []int64   `json:"domain_ids"`
	DepartmentIDs       []int64   `json:"department_ids"`
	GroupIDs            []int64   `json:"group_ids"`
	DenyAll             bool      `json:"deny_all,omitempty"`
	DeniedDomainIDs     []int64   `json:"denied_domain_ids,omitempty"`
	DeniedDepartmentIDs []int64   `json:"denied_department_ids,omitempty"`
	DeniedGroupIDs      []int64   `json:"denied_group_ids,omitempty"`
	UpdatedAt           time.Time `json:"updated_at,omitempty"`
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
	if policy.DenyAll || (domainID > 0 && slices.Contains(policy.DeniedDomainIDs, domainID)) ||
		hasAnyInt64(policy.DeniedDepartmentIDs, deptIDs) || hasAnyInt64(policy.DeniedGroupIDs, groupIDs) {
		return false
	}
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

// GetVisibilityPolicy and SetVisibilityPolicy preserve the plugin administration API.
func (s *PGWorkspaceAccessStore) GetVisibilityPolicy(ctx context.Context, pluginID string) (VisibilityPolicy, error) {
	return s.GetAppPolicy(ctx, AppPlugin, pluginID)
}

// SetVisibilityPolicy stores the application visibility rules for a plugin.
func (s *PGWorkspaceAccessStore) SetVisibilityPolicy(ctx context.Context, policy VisibilityPolicy) (VisibilityPolicy, error) {
	return s.SetAppPolicy(ctx, AppPlugin, policy)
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
