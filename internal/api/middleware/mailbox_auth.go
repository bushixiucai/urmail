package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	// ContextMailboxSession carries the authenticated native webmail session.
	ContextMailboxSession = "urmail.mailbox_session"
	// ContextMailboxAddress is the mailbox email for the bearer token.
	ContextMailboxAddress = "urmail.mailbox_address"
	// ContextMailboxTokenHash is the hashed bearer (for credential vault lookup).
	ContextMailboxTokenHash = "urmail.mailbox_token_hash" //nolint:gosec // Context lookup key, not a credential.
)

// MailboxSessionLookup resolves a still-valid mailbox_sessions row.
type MailboxSessionLookup interface {
	GetMailboxSession(ctx context.Context, tokenHash string) (webmail.Session, error)
}

// RequireMailboxAuth validates a Bearer mailbox token or webmail session cookie.
// It never accepts a panel session and does not require Roundcube HMAC.
func RequireMailboxAuth(lookup MailboxSessionLookup, vaults ...webmail.CredentialVault) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if lookup == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error": gin.H{"code": "WEBMAIL_DISABLED", "message": "error.WEBMAIL_DISABLED"},
			})
			return
		}
		var token string
		var authSource string
		if authHeader := c.GetHeader("Authorization"); authHeader != "" {
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": gin.H{"code": "UNAUTHORIZED", "message": "error.UNAUTHORIZED"},
				})
				return
			}
			token = strings.TrimSpace(parts[1])
			authSource = "bearer"
		} else {
			cookieToken, ok := ReadMailboxSessionCookie(c)
			if !ok {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": gin.H{"code": "UNAUTHORIZED", "message": "error.UNAUTHORIZED"},
				})
				return
			}
			token = cookieToken
			authSource = "cookie"
		}
		hash := mailboxprincipal.HashToken(token)
		session, err := lookup.GetMailboxSession(c.Request.Context(), hash)
		// An aborted HTTP request or temporary database failure does not revoke
		// a still-valid credential. Fail closed without erasing the shared vault.
		status := webmail.ClassifySessionLookup(session, err, time.Now())
		if status == webmail.InfrastructureUnavailable {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR", "message": "error.DB_ERROR"}})
			return
		}
		if status == webmail.RevokedOrInvalid || session.Address == "" {
			for _, vault := range vaults {
				if vault != nil {
					vault.Delete(hash)
				}
			}
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "MAILBOX_AUTHORIZATION_DENIED", "message": "error.MAILBOX_AUTHORIZATION_DENIED"},
			})
			return
		}
		brand, branded := c.Get(ContextBrandID)
		if !SessionOriginAllowed(c, session.OriginHost) {
			c.AbortWithStatusJSON(401, gin.H{"error": gin.H{"code": "SESSION_ORIGIN_MISMATCH", "message": "error.SESSION_ORIGIN_MISMATCH"}})
			return
		}
		if branded {
			bound, ok := lookup.(interface {
				BrandTenantMatches(context.Context, int64, int64) bool
			})
			if !ok || !bound.BrandTenantMatches(c, session.TenantID, brand.(int64)) {
				c.AbortWithStatus(403)
				return
			}
		}
		c.Set(ContextMailboxSession, session)
		c.Set(ContextAuthSource, authSource)
		c.Set(ContextMailboxAddress, session.Address)
		c.Set(ContextMailboxTokenHash, hash)
		c.Set(ContextTenantID, session.TenantID)
		c.Next()
	}
}

// GetMailboxSession returns the native webmail session from context.
func GetMailboxSession(c *gin.Context) (webmail.Session, bool) {
	val, ok := c.Get(ContextMailboxSession)
	if !ok {
		return webmail.Session{}, false
	}
	session, ok := val.(webmail.Session)
	return session, ok
}

// TryResolveAnySession checks whether the request carries a valid mailbox or admin session
// (via Bearer token or session cookie) without aborting unauthenticated requests.
// When a valid mailbox session is found, it populates ContextMailboxSession on c.
func TryResolveAnySession(c *gin.Context, authStore SessionStore, mailboxLookup MailboxSessionLookup) bool {
	if uid, ok := GetUserID(c); ok && uid > 0 {
		return true
	}
	if sess, ok := GetMailboxSession(c); ok && sess.MailboxID > 0 {
		return true
	}
	if c == nil || c.Request == nil {
		return false
	}

	var bearer string
	if authHeader := c.GetHeader("Authorization"); authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			bearer = strings.TrimSpace(parts[1])
		}
	}

	if mailboxLookup != nil {
		mbToken := bearer
		if mbToken == "" {
			if tok, ok := ReadMailboxSessionCookie(c); ok {
				mbToken = tok
			}
		}
		if mbToken != "" {
			sess, err := mailboxLookup.GetMailboxSession(c.Request.Context(), mailboxprincipal.HashToken(mbToken))
			if webmail.ClassifySessionLookup(sess, err, time.Now()) == webmail.SessionValid {
				c.Set(ContextMailboxSession, sess)
				c.Set(ContextMailboxAddress, sess.Address)
				return true
			}
		}
	}

	if authStore != nil {
		adminToken := bearer
		if adminToken == "" {
			if tok, ok := ReadAdminSessionCookie(c); ok {
				adminToken = tok
			}
		}
		if adminToken != "" {
			session, err := authStore.GetSessionByID(c.Request.Context(), HashSessionToken(adminToken))
			if err == nil && session.UserID > 0 && session.ExpiresAt > time.Now().Unix() {
				c.Set(ContextUserID, session.UserID)
				return true
			}
		}
	}

	return false
}
