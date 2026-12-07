package middleware

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

// ContextAdminAccess is the gin context key holding the authenticated *AdminAccess.
const ContextAdminAccess = "urmail.admin_access"

// AdminAccess describes the authenticated administrator's effective permissions
// and domain scope for the single-platform console.
type AdminAccess struct {
	UserID           int64    `json:"user_id,omitempty"`
	MailboxID        int64    `json:"mailbox_id,omitempty"`
	RolePreset       string   `json:"role_preset"`
	IsSuperAdmin     bool     `json:"is_super_admin"`
	Permissions      []string `json:"permissions"`
	DomainScope      string   `json:"domain_scope"`
	AllowedDomainIDs []int64  `json:"allowed_domain_ids"`
}

// AdminAccessStore loads single-platform RBAC and primary workspace metadata.
type AdminAccessStore interface {
	LoadAdminAccess(ctx context.Context, userID int64) (*AdminAccess, error)
	LoadAdminAccessByMailboxID(ctx context.Context, mailboxID int64) (*AdminAccess, error)
	PrimaryTenantID(ctx context.Context) (int64, error)
}

// PGAdminAccessStore reads admin_profiles and admin_domain_scopes from PostgreSQL.
type PGAdminAccessStore struct {
	Pool *db.Pool
}

// NewPGAdminAccessStore constructs a PG-backed AdminAccessStore.
func NewPGAdminAccessStore(pool *db.Pool) *PGAdminAccessStore {
	if pool == nil {
		return nil
	}
	return &PGAdminAccessStore{Pool: pool}
}

// PrimaryTenantID returns the primary active workspace tenant ID (normally 1).
func (s *PGAdminAccessStore) PrimaryTenantID(ctx context.Context) (int64, error) {
	if s == nil || s.Pool == nil {
		return 1, nil
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `SELECT id FROM public.tenants WHERE status = 'active' ORDER BY id ASC LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.Pool.QueryRow(ctx, `SELECT id FROM public.tenants ORDER BY id ASC LIMIT 1`).Scan(&id)
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// LoadAdminAccess loads the active admin profile and domain scopes for userID.
// Returns (nil, nil) if the user is not an active administrator.
func (s *PGAdminAccessStore) LoadAdminAccess(ctx context.Context, userID int64) (*AdminAccess, error) {
	if s == nil || s.Pool == nil || userID <= 0 {
		return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
	}
	var status string
	if err := s.Pool.QueryRow(ctx, `SELECT status FROM public.users WHERE id = $1`, userID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
		}
		return nil, err
	}
	if status != "active" {
		return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
	}

	var mailboxID int64
	var preset, domainScope string
	var isSuper bool
	var perms []string
	err := s.Pool.QueryRow(ctx,
		`SELECT COALESCE(mailbox_id, 0), role_preset, is_super_admin, permissions, domain_scope
		 FROM identity.admin_profiles
		 WHERE user_id = $1`,
		userID,
	).Scan(&mailboxID, &preset, &isSuper, &perms, &domainScope)
	if err == nil {
		return s.buildAdminAccess(ctx, userID, mailboxID, preset, isSuper, perms, domainScope)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	// Compatibility fallback for fixtures that seed platform_admins or owner/admin directly.
	var isPlatformAdmin bool
	if paErr := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.platform_admins WHERE user_id = $1)`, userID).Scan(&isPlatformAdmin); paErr == nil && isPlatformAdmin {
		return &AdminAccess{
			UserID:           userID,
			RolePreset:       rbac.PresetSuperAdmin,
			IsSuperAdmin:     true,
			Permissions:      rbac.AllPermissions(),
			DomainScope:      rbac.DomainScopeAll,
			AllowedDomainIDs: []int64{},
		}, nil
	}
	var tenantRole string
	if utrErr := s.Pool.QueryRow(ctx,
		`SELECT role FROM public.user_tenant_roles
		 WHERE user_id = $1 AND role IN ('owner', 'admin')
		 ORDER BY CASE role WHEN 'owner' THEN 0 ELSE 1 END LIMIT 1`,
		userID,
	).Scan(&tenantRole); utrErr == nil {
		return &AdminAccess{
			UserID:           userID,
			RolePreset:       rbac.PresetCustom,
			IsSuperAdmin:     false,
			Permissions:      rbac.AllPermissions(),
			DomainScope:      rbac.DomainScopeAll,
			AllowedDomainIDs: []int64{},
		}, nil
	}
	return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
}

// LoadAdminAccessByMailboxID loads the active admin profile bound to mailboxID.
// Returns (nil, nil) if the mailbox is not bound to an active administrator.
func (s *PGAdminAccessStore) LoadAdminAccessByMailboxID(ctx context.Context, mailboxID int64) (*AdminAccess, error) {
	if s == nil || s.Pool == nil || mailboxID <= 0 {
		return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
	}
	var userID, boundMailboxID int64
	var preset, domainScope string
	var isSuper bool
	var perms []string
	err := s.Pool.QueryRow(ctx,
		`SELECT ap.user_id, COALESCE(ap.mailbox_id, 0), ap.role_preset, ap.is_super_admin, ap.permissions, ap.domain_scope
		 FROM identity.admin_profiles ap
		 JOIN public.users u ON u.id = ap.user_id
		 JOIN public.mailboxes m ON m.id = ap.mailbox_id
		 WHERE ap.mailbox_id = $1 AND u.status = 'active' AND m.status = 'active'`,
		mailboxID,
	).Scan(&userID, &boundMailboxID, &preset, &isSuper, &perms, &domainScope)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
		}
		return nil, err
	}
	return s.buildAdminAccess(ctx, userID, boundMailboxID, preset, isSuper, perms, domainScope)
}

func (s *PGAdminAccessStore) buildAdminAccess(ctx context.Context, userID, mailboxID int64, preset string, isSuper bool, perms []string, domainScope string) (*AdminAccess, error) {
	var domainIDs []int64
	if domainScope == rbac.DomainScopeSelected && !isSuper {
		rows, qErr := s.Pool.Query(ctx,
			`SELECT domain_id FROM identity.admin_domain_scopes WHERE user_id = $1 ORDER BY domain_id ASC`,
			userID,
		)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var did int64
			if scanErr := rows.Scan(&did); scanErr == nil {
				domainIDs = append(domainIDs, did)
			}
		}
		rows.Close()
	}
	if domainIDs == nil {
		domainIDs = []int64{}
	}
	effective := rbac.EffectivePermissions(isSuper, perms)
	if !isSuper && len(effective) == 0 {
		return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
	}
	return &AdminAccess{
		UserID:           userID,
		MailboxID:        mailboxID,
		RolePreset:       preset,
		IsSuperAdmin:     isSuper,
		Permissions:      effective,
		DomainScope:      domainScope,
		AllowedDomainIDs: domainIDs,
	}, nil
}

// AttachAdminAccess resolves the authenticated user's AdminAccess and primary
// workspace tenant ID when missing from the session.
func AttachAdminAccess(store AdminAccessStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.Next()
			return
		}
		userID, ok := GetUserID(c)
		if !ok || userID <= 0 {
			c.Next()
			return
		}
		access, err := store.LoadAdminAccess(c.Request.Context(), userID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error": gin.H{"code": "DB_ERROR", "message": "error.DB_ERROR"},
			})
			return
		}
		if access != nil {
			c.Set(ContextAdminAccess, access)
			if _, hasTenant := GetTenantID(c); !hasTenant {
				if tid, tErr := store.PrimaryTenantID(c.Request.Context()); tErr == nil && tid > 0 {
					c.Set(ContextTenantID, tid)
				}
			}
		}
		c.Next()
	}
}

// GetAdminAccess returns the resolved AdminAccess from gin context, if any.
func GetAdminAccess(c *gin.Context) *AdminAccess {
	if c == nil {
		return nil
	}
	val, exists := c.Get(ContextAdminAccess)
	if !exists {
		return nil
	}
	access, _ := val.(*AdminAccess)
	return access
}

// HasPermission reports whether the current request holds perm.
func HasPermission(c *gin.Context, perm string) bool {
	if access := GetAdminAccess(c); access != nil {
		return rbac.HasPermission(access.IsSuperAdmin, access.Permissions, perm)
	}
	// Fallback when AttachAdminAccess is not mounted (bare unit tests).
	role := GetRole(c)
	return role == "owner" || role == "admin"
}

// DomainAllowed reports whether the current request may access domainID.
func DomainAllowed(c *gin.Context, domainID int64) bool {
	if access := GetAdminAccess(c); access != nil {
		return rbac.DomainAllowed(access.IsSuperAdmin, access.DomainScope, access.AllowedDomainIDs, domainID)
	}
	return true
}

// RequirePermission allows the request only when the caller holds any of perms.
func RequirePermission(perms ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if access := GetAdminAccess(c); access != nil {
			if rbac.HasAnyPermission(access.IsSuperAdmin, access.Permissions, perms...) {
				c.Next()
				return
			}
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{"code": "FORBIDDEN_PERMISSION", "message": "error.FORBIDDEN_PERMISSION"},
			})
			return
		}
		// Fallback for unit tests without AttachAdminAccess.
		role := GetRole(c)
		if role == "owner" || role == "admin" {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{"code": "FORBIDDEN_PERMISSION", "message": "error.FORBIDDEN_PERMISSION"},
		})
	}
}

// RequireSuperAdmin allows the request only when the caller is an active super_admin.
func RequireSuperAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if access := GetAdminAccess(c); access != nil && access.IsSuperAdmin {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{"code": "FORBIDDEN_SUPER_ADMIN_REQUIRED", "message": "error.FORBIDDEN_PERMISSION"},
		})
	}
}
