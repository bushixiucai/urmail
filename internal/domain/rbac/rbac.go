// Package rbac defines single-platform granular permissions, role presets,
// domain scoping, and Open API scope mapping for urMail.cn administrators.
package rbac

import (
	"fmt"
	"slices"
	"strings"
)

// Granular permission constants across 16 resource groups (32 permissions).
const (
	PermDomainsRead    = "domains:read"
	PermDomainsWrite   = "domains:write"
	PermMailboxesRead  = "mailboxes:read"
	PermMailboxesWrite = "mailboxes:write"
	PermAliasesRead    = "aliases:read"
	PermAliasesWrite   = "aliases:write"

	PermDeliveryRead   = "delivery:read"
	PermDeliveryManage = "delivery:manage"

	PermArchiveRead    = "archive:read"
	PermArchiveContent = "archive:content"
	PermArchiveManage  = "archive:manage"

	PermMarketingRead  = "marketing:read"
	PermMarketingWrite = "marketing:write"

	PermAuditRead   = "audit:read"
	PermAuditExport = "audit:export"

	PermAIRead   = "ai:read"
	PermAIManage = "ai:manage"

	PermOpenAPIRead  = "open_api:read"
	PermOpenAPIWrite = "open_api:write"

	PermPluginsRead  = "plugins:read"
	PermPluginsWrite = "plugins:write"

	PermSSORead  = "sso:read"
	PermSSOWrite = "sso:write"

	PermNotificationsRead   = "notifications:read"
	PermNotificationsManage = "notifications:manage"

	PermSystemRead   = "system:read"
	PermSystemManage = "system:manage"

	PermBackupRead   = "backup:read"
	PermBackupManage = "backup:manage"

	PermMonitoringRead = "monitoring:read"

	PermAdminsRead   = "admins:read"
	PermAdminsManage = "admins:manage"
)

// Role preset identifiers.
const (
	PresetSuperAdmin      = "super_admin"
	PresetMailAdmin       = "mail_admin"
	PresetOpsAdmin        = "ops_admin"
	PresetSecurityAuditor = "security_auditor"
	PresetMarketingAdmin  = "marketing_admin"
	PresetCustom          = "custom"
)

// Domain scope modes.
const (
	DomainScopeAll      = "all"
	DomainScopeSelected = "selected"
)

var allPermissions = []string{
	PermDomainsRead,
	PermDomainsWrite,
	PermMailboxesRead,
	PermMailboxesWrite,
	PermAliasesRead,
	PermAliasesWrite,
	PermDeliveryRead,
	PermDeliveryManage,
	PermArchiveRead,
	PermArchiveContent,
	PermArchiveManage,
	PermMarketingRead,
	PermMarketingWrite,
	PermAuditRead,
	PermAuditExport,
	PermAIRead,
	PermAIManage,
	PermOpenAPIRead,
	PermOpenAPIWrite,
	PermPluginsRead,
	PermPluginsWrite,
	PermSSORead,
	PermSSOWrite,
	PermNotificationsRead,
	PermNotificationsManage,
	PermSystemRead,
	PermSystemManage,
	PermBackupRead,
	PermBackupManage,
	PermMonitoringRead,
	PermAdminsRead,
	PermAdminsManage,
}

var validPermissionSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(allPermissions))
	for _, p := range allPermissions {
		m[p] = struct{}{}
	}
	return m
}()

var presetPermissionsMap = map[string][]string{
	PresetSuperAdmin: allPermissions,
	PresetMailAdmin: {
		PermDomainsRead, PermDomainsWrite,
		PermMailboxesRead, PermMailboxesWrite,
		PermAliasesRead, PermAliasesWrite,
		PermDeliveryRead,
		PermNotificationsRead,
	},
	PresetOpsAdmin: {
		PermDomainsRead,
		PermDeliveryRead, PermDeliveryManage,
		PermAIRead, PermAIManage,
		PermOpenAPIRead, PermOpenAPIWrite,
		PermPluginsRead, PermPluginsWrite,
		PermSSORead, PermSSOWrite,
		PermNotificationsRead, PermNotificationsManage,
		PermSystemRead, PermSystemManage,
		PermBackupRead, PermBackupManage,
		PermMonitoringRead,
	},
	PresetSecurityAuditor: {
		PermArchiveRead, PermArchiveContent, PermArchiveManage,
		PermAuditRead, PermAuditExport,
		PermNotificationsRead,
	},
	PresetMarketingAdmin: {
		PermDomainsRead,
		PermMarketingRead, PermMarketingWrite,
		PermDeliveryRead,
		PermNotificationsRead,
	},
}

// AllPermissions returns a copy of all 32 granular permissions in canonical order.
func AllPermissions() []string {
	out := make([]string, len(allPermissions))
	copy(out, allPermissions)
	return out
}

// ValidPreset reports whether preset is a recognized role preset name.
func ValidPreset(preset string) bool {
	switch preset {
	case PresetSuperAdmin, PresetMailAdmin, PresetOpsAdmin, PresetSecurityAuditor, PresetMarketingAdmin, PresetCustom:
		return true
	default:
		return false
	}
}

// PresetPermissions returns a copy of the default permissions for a preset.
// Unknown or custom presets return an empty slice.
func PresetPermissions(preset string) []string {
	perms, ok := presetPermissionsMap[preset]
	if !ok {
		return nil
	}
	out := make([]string, len(perms))
	copy(out, perms)
	return out
}

// ValidatePermissions normalizes, deduplicates, sorts in canonical order, and
// validates that every permission is recognized.
func ValidatePermissions(perms []string) ([]string, error) {
	seen := make(map[string]struct{}, len(perms))
	for _, raw := range perms {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if _, ok := validPermissionSet[p]; !ok {
			return nil, fmt.Errorf("unknown permission: %q", p)
		}
		seen[p] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for _, p := range allPermissions {
		if _, ok := seen[p]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// EffectivePermissions returns all permissions for super admins, or the
// validated canonical subset for non-super admins.
func EffectivePermissions(isSuperAdmin bool, perms []string) []string {
	if isSuperAdmin {
		return AllPermissions()
	}
	clean, err := ValidatePermissions(perms)
	if err != nil {
		// Fall back to keeping only known permissions.
		seen := make(map[string]struct{}, len(perms))
		for _, raw := range perms {
			p := strings.TrimSpace(raw)
			if _, ok := validPermissionSet[p]; ok {
				seen[p] = struct{}{}
			}
		}
		out := make([]string, 0, len(seen))
		for _, p := range allPermissions {
			if _, ok := seen[p]; ok {
				out = append(out, p)
			}
		}
		return out
	}
	return clean
}

// HasPermission reports whether the actor holds perm.
func HasPermission(isSuperAdmin bool, perms []string, perm string) bool {
	if isSuperAdmin {
		return true
	}
	return slices.Contains(perms, perm)
}

// HasAnyPermission reports whether the actor holds any of required.
func HasAnyPermission(isSuperAdmin bool, perms []string, required ...string) bool {
	if isSuperAdmin {
		return true
	}
	for _, req := range required {
		if slices.Contains(perms, req) {
			return true
		}
	}
	return false
}

// DomainAllowed reports whether an admin with (isSuperAdmin, domainScope, allowed)
// may access domainID.
func DomainAllowed(isSuperAdmin bool, domainScope string, allowed []int64, domainID int64) bool {
	if isSuperAdmin || domainScope == "" || domainScope == DomainScopeAll {
		return true
	}
	if domainID <= 0 {
		return false
	}
	return slices.Contains(allowed, domainID)
}

// AllowedOpenAPIScopes maps granular admin permissions to Open API scopes.
// It never emits multi-tenant scopes (tenants:read / tenants:write).
func AllowedOpenAPIScopes(isSuperAdmin bool, perms []string) []string {
	effective := EffectivePermissions(isSuperAdmin, perms)
	has := func(p string) bool {
		return slices.Contains(effective, p)
	}
	scopeSet := make(map[string]struct{})
	add := func(s string) {
		scopeSet[s] = struct{}{}
	}

	if has(PermDomainsRead) {
		add("domains:read")
	}
	if has(PermDomainsWrite) {
		add("domains:read")
		add("domains:write")
		add("directory:sync")
	}
	if has(PermMailboxesRead) {
		add("mailboxes:read")
	}
	if has(PermMailboxesWrite) {
		add("mailboxes:read")
		add("mailboxes:write")
		add("directory:sync")
	}
	if has(PermAliasesRead) {
		add("aliases:read")
	}
	if has(PermAliasesWrite) {
		add("aliases:read")
		add("aliases:write")
	}
	if has(PermOpenAPIRead) {
		add("api_keys:read")
		add("webhooks:read")
		add("pats:read")
		add("oauth:read")
	}
	if has(PermOpenAPIWrite) {
		add("api_keys:read")
		add("api_keys:write")
		add("webhooks:read")
		add("webhooks:write")
		add("pats:read")
		add("pats:write")
		add("oauth:read")
		add("oauth:write")
	}
	if has(PermPluginsRead) {
		add("plugins:read")
	}
	if has(PermPluginsWrite) {
		add("plugins:read")
		add("plugins:write")
	}
	if has(PermSSORead) {
		add("sso:read")
	}
	if has(PermSSOWrite) {
		add("sso:read")
		add("sso:write")
	}
	if has(PermArchiveRead) || has(PermArchiveContent) {
		add("compliance:read")
	}
	if has(PermArchiveManage) {
		add("compliance:read")
		add("compliance:write")
	}
	if has(PermDeliveryRead) || has(PermMonitoringRead) || has(PermSystemRead) || has(PermBackupRead) {
		add("ops:read")
	}
	if has(PermDeliveryManage) || has(PermSystemManage) || has(PermBackupManage) {
		add("ops:read")
		add("ops:write")
	}

	out := make([]string, 0, len(scopeSet))
	for s := range scopeSet {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
