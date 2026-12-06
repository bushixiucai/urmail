package middleware

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db/isolation"
	storepkg "github.com/bushixiucai/urmail/internal/store"
)

const (
	// ContextUserID carries the authenticated actor identifier.
	ContextUserID = "urmail.user_id"
	// ContextTenantID carries the authenticated session tenant identifier.
	ContextTenantID = "urmail.tenant_id"
	// ContextSession carries the authenticated panel session.
	ContextSession = "urmail.session"
	// contextPlatformAdminChecker carries the platform admin checker from RequireAuth.
	contextPlatformAdminChecker = "urmail.platform_admin_checker"
)

// SessionStore provides session lookup by token ID.
type SessionStore interface {
	GetSessionByID(ctx context.Context, id string) (storepkg.Sessions, error)
}

// HashSessionToken derives the database identifier for a bearer token.
// Only the SHA-256 hash is persisted, so a database leak does not expose
// usable bearer tokens.
func HashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// RequireAuth validates the Bearer token in Authorization header or the admin session cookie.
func RequireAuth(store SessionStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var token string
		var authSource string
		if authHeader := c.GetHeader("Authorization"); authHeader != "" {
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": gin.H{"code": "INVALID_TOKEN", "message": "auth.invalid_token"},
				})
				return
			}
			token = strings.TrimSpace(parts[1])
			authSource = "bearer"
		} else {
			cookieToken, ok := ReadAdminSessionCookie(c)
			if !ok {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": gin.H{"code": "UNAUTHORIZED", "message": "auth.unauthorized"},
				})
				return
			}
			token = cookieToken
			authSource = "cookie"
		}
		if store == nil || (reflect.ValueOf(store).Kind() == reflect.Pointer && reflect.ValueOf(store).IsNil()) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "SESSION_EXPIRED", "message": "auth.session_expired"},
			})
			return
		}
		authCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
		session, err := store.GetSessionByID(authCtx, HashSessionToken(token))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR", "message": "error.DB_ERROR"}})
			return
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "SESSION_EXPIRED", "message": "auth.session_expired"},
			})
			return
		}

		// Bound browser credentials cannot be replayed through another host.
		brandID, branded := c.Get(ContextBrandID)
		if !SessionOriginAllowed(c, session.OriginHost) {
			c.AbortWithStatusJSON(401, gin.H{"error": gin.H{"code": "SESSION_ORIGIN_MISMATCH", "message": "error.SESSION_ORIGIN_MISMATCH"}})
			return
		}
		if branded {
			checker, ok := store.(interface {
				PlatformTenantBrandMatches(context.Context, storepkg.PlatformTenantBrandMatchesParams) (bool, error)
			})
			allowed := false
			if ok && session.TenantID.Valid {
				allowed, err = checker.PlatformTenantBrandMatches(authCtx, storepkg.PlatformTenantBrandMatchesParams{ID: session.TenantID.Int64, BrandID: brandID.(int64)})
			}
			if err != nil {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR", "message": "error.DB_ERROR"}})
				return
			}
			if !allowed {
				c.AbortWithStatus(403)
				return
			}
		}
		// Inject user and tenant context
		c.Set(ContextSession, session)
		c.Set(ContextAuthSource, authSource)
		c.Set(ContextUserID, session.UserID)
		if session.TenantID.Valid {
			c.Set(ContextTenantID, session.TenantID.Int64)
		}
		if checker, ok := store.(PlatformAdminChecker); ok {
			c.Set(contextPlatformAdminChecker, checker)
		}

		c.Next()
	}
}

// GetTenantID retrieves the authenticated tenant_id from gin context.
func GetTenantID(c *gin.Context) (int64, bool) {
	val, exists := c.Get(ContextTenantID)
	if !exists {
		return 0, false
	}
	id, ok := val.(int64)
	return id, ok
}

// GetUserID retrieves the authenticated user_id from gin context.
func GetUserID(c *gin.Context) (int64, bool) {
	val, exists := c.Get(ContextUserID)
	if !exists {
		return 0, false
	}
	id, ok := val.(int64)
	return id, ok
}
