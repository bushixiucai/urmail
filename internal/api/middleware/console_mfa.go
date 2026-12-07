package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	storepkg "github.com/bushixiucai/urmail/internal/store"
)

// ConsoleMFAVerifier checks whether the current authenticated admin session has
// completed MFA verification.
type ConsoleMFAVerifier func(ctx context.Context, userID int64, sessionToken string) (mfaVerified bool, err error)

// RequireConsoleMFA enforces that authenticated console sessions have
// completed MFA when enforce is true, exempting self-service auth/MFA routes so
// an admin can inspect their session, enroll/verify MFA, step-up, or log out.
func RequireConsoleMFA(enforce bool, verifier func(ctx context.Context, userID int64, sessionToken string) (mfaVerified bool, err error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !enforce {
			c.Next()
			return
		}
		if isConsoleMFAExemptPath(c.Request.URL.Path) || isConsoleMFAExemptPath(c.FullPath()) {
			c.Next()
			return
		}

		userID, _ := GetUserID(c)
		sessionToken := extractSessionToken(c)
		if sessionToken == "" {
			if val, exists := c.Get(ContextSession); exists {
				if session, ok := val.(storepkg.Sessions); ok {
					sessionToken = session.ID
				}
			}
		}

		if verifier != nil {
			verified, err := verifier(c.Request.Context(), userID, sessionToken)
			if err != nil {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
					"error": gin.H{"code": "DB_ERROR", "message": "error.DB_ERROR"},
				})
				return
			}
			if !verified {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "MFA_REQUIRED_FOR_CONSOLE", "message": "error.MFA_REQUIRED_FOR_CONSOLE"},
				})
				return
			}
			c.Next()
			return
		}

		if val, exists := c.Get(ContextSession); exists {
			if session, ok := val.(storepkg.Sessions); ok && session.MfaVerifiedAt > 0 {
				c.Next()
				return
			}
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{"code": "MFA_REQUIRED_FOR_CONSOLE", "message": "error.MFA_REQUIRED_FOR_CONSOLE"},
		})
	}
}

func isConsoleMFAExemptPath(path string) bool {
	if path == "" {
		return false
	}
	if strings.HasSuffix(path, "/auth/me") ||
		strings.HasSuffix(path, "/auth/logout") ||
		strings.HasSuffix(path, "/auth/step-up") ||
		strings.Contains(path, "/auth/step-up/") ||
		strings.HasSuffix(path, "/auth/mfa") ||
		strings.Contains(path, "/auth/mfa/") {
		return true
	}
	return false
}

func extractSessionToken(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if authHeader := c.GetHeader("Authorization"); authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			if tok := strings.TrimSpace(parts[1]); tok != "" {
				return tok
			}
		}
	}
	if cookieToken, ok := ReadAdminSessionCookie(c); ok {
		return cookieToken
	}
	return ""
}
