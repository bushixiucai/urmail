package middleware

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// AdminSessionCookieHost is the __Host- prefixed admin session cookie used over HTTPS.
	AdminSessionCookieHost = "__Host-urmail_admin_sid"
	// AdminSessionCookieFallback is the non-TLS local/test fallback for the admin session cookie.
	AdminSessionCookieFallback = "urmail_admin_sid"

	// MailboxSessionCookieHost is the __Host- prefixed webmail session cookie used over HTTPS.
	MailboxSessionCookieHost = "__Host-urmail_mail_sid"
	// MailboxSessionCookieFallback is the non-TLS local/test fallback for the webmail session cookie.
	MailboxSessionCookieFallback = "urmail_mail_sid"

	// CSRFCookieName is the readable double-submit CSRF cookie.
	CSRFCookieName = "urmail_csrf"

	// ContextAuthSource records whether the request authenticated via "bearer" or "cookie".
	ContextAuthSource = "urmail.auth_source"

	contextCORSAllowed = "urmail.cors_allowed"
	contextCORSOrigin  = "urmail.cors_origin"
)

// IsHTTPSRequest reports whether the request arrived over TLS or an HTTPS-terminating proxy.
func IsHTTPSRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if c.Request.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https")
}

// AdminSessionCookieName returns the appropriate admin session cookie name for the request transport.
func AdminSessionCookieName(c *gin.Context) string {
	if IsHTTPSRequest(c) {
		return AdminSessionCookieHost
	}
	return AdminSessionCookieFallback
}

// MailboxSessionCookieName returns the appropriate mailbox session cookie name for the request transport.
func MailboxSessionCookieName(c *gin.Context) string {
	if IsHTTPSRequest(c) {
		return MailboxSessionCookieHost
	}
	return MailboxSessionCookieFallback
}

// SetAdminSessionCookie writes the admin session cookie with __Host- hardening on HTTPS.
func SetAdminSessionCookie(c *gin.Context, token string, maxAge int) {
	if c == nil {
		return
	}
	setHostCookie(c, AdminSessionCookieName(c), token, maxAge, true)
}

// ClearAdminSessionCookie expires the admin session cookie.
func ClearAdminSessionCookie(c *gin.Context) {
	if c == nil {
		return
	}
	setHostCookie(c, AdminSessionCookieName(c), "", -1, true)
}

// SetMailboxSessionCookie writes the webmail session cookie with __Host- hardening on HTTPS.
func SetMailboxSessionCookie(c *gin.Context, token string, maxAge int) {
	if c == nil {
		return
	}
	setHostCookie(c, MailboxSessionCookieName(c), token, maxAge, true)
}

// ClearMailboxSessionCookie expires the webmail session cookie.
func ClearMailboxSessionCookie(c *gin.Context) {
	if c == nil {
		return
	}
	setHostCookie(c, MailboxSessionCookieName(c), "", -1, true)
}

// SetCSRFCookie writes the non-HttpOnly double-submit CSRF cookie.
func SetCSRFCookie(c *gin.Context, token string, maxAge int) {
	if c == nil {
		return
	}
	setHostCookie(c, CSRFCookieName, token, maxAge, false)
}

// ClearCSRFCookie expires the double-submit CSRF cookie.
func ClearCSRFCookie(c *gin.Context) {
	if c == nil {
		return
	}
	setHostCookie(c, CSRFCookieName, "", -1, false)
}

func setHostCookie(c *gin.Context, name, value string, maxAge int, httpOnly bool) {
	//nolint:gosec // G124: Secure tracks request TLS and HttpOnly is false for the double-submit CSRF cookie.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		Domain:   "",
		MaxAge:   maxAge,
		Secure:   IsHTTPSRequest(c),
		HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode,
	})
}

// ReadAdminSessionCookie reads the admin session cookie. Over HTTPS, only the
// __Host- prefixed cookie is accepted to prevent subdomain cookie tossing.
func ReadAdminSessionCookie(c *gin.Context) (string, bool) {
	return readSessionCookie(c, AdminSessionCookieHost, AdminSessionCookieFallback)
}

// ReadMailboxSessionCookie reads the webmail session cookie. Over HTTPS, only the
// __Host- prefixed cookie is accepted to prevent subdomain cookie tossing.
func ReadMailboxSessionCookie(c *gin.Context) (string, bool) {
	return readSessionCookie(c, MailboxSessionCookieHost, MailboxSessionCookieFallback)
}

func readSessionCookie(c *gin.Context, hostName, fallbackName string) (string, bool) {
	if c == nil || c.Request == nil {
		return "", false
	}
	if val, err := c.Cookie(hostName); err == nil && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val), true
	}
	if IsHTTPSRequest(c) {
		return "", false
	}
	if val, err := c.Cookie(fallbackName); err == nil && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val), true
	}
	return "", false
}

// IsCORSAllowed reports whether the current request's Origin matched CORSAllowlist.
func IsCORSAllowed(c *gin.Context) bool {
	if c == nil {
		return false
	}
	allowed, ok := c.Get(contextCORSAllowed)
	if !ok {
		return false
	}
	v, ok := allowed.(bool)
	return ok && v
}

// CORSAllowlist enforces an explicit origin allowlist for cross-origin requests.
// Same-origin requests pass through without CORS headers. Non-allowlisted
// cross-origin requests (including OPTIONS preflight) are rejected with 403.
func CORSAllowlist(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, raw := range allowedOrigins {
		if norm, ok := normalizeOrigin(raw); ok {
			allowed[norm] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin == "" {
			c.Next()
			return
		}
		if isSameOriginRequest(c, origin) {
			c.Next()
			return
		}

		c.Writer.Header().Add("Vary", "Origin")
		norm, ok := normalizeOrigin(origin)
		if !ok {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{"code": "CORS_ORIGIN_DENIED", "message": "error.CORS_ORIGIN_DENIED"},
			})
			return
		}
		if _, exists := allowed[norm]; !exists {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{"code": "CORS_ORIGIN_DENIED", "message": "error.CORS_ORIGIN_DENIED"},
			})
			return
		}

		c.Set(contextCORSAllowed, true)
		c.Set(contextCORSOrigin, norm)
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Allow-Credentials", "true")

		if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CSRF-Token, X-Requested-With")
			c.Header("Access-Control-Max-Age", "600")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func normalizeOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func isSameOriginRequest(c *gin.Context, origin string) bool {
	if c == nil || c.Request == nil {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	reqScheme := "http"
	if IsHTTPSRequest(c) {
		reqScheme = "https"
	}
	return strings.EqualFold(u.Scheme, reqScheme) && strings.EqualFold(u.Host, c.Request.Host)
}
