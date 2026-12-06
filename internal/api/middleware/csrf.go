package middleware

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/store"
)

// CSRFHeader is the header carrying the synchronizer CSRF token.
const CSRFHeader = "X-CSRF-Token"

// RequireCSRF verifies Sec-Fetch-Site, Origin/Referer (allowing same-origin or
// explicit CORS allowlist), and X-CSRF-Token against the active session or
// double-submit CSRF cookie.
func RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		if strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")), "cross-site") && !IsCORSAllowed(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{"code": "CSRF_CROSS_SITE_DENIED", "message": "auth.csrf_invalid_origin"},
			})
			return
		}

		val, hasPanelSession := c.Get(ContextSession)
		authSrc, _ := c.Get(ContextAuthSource)
		isCookieAuth := authSrc == "cookie"
		csrfCookie, cookieErr := c.Cookie(CSRFCookieName)
		hasCSRFCookie := cookieErr == nil && csrfCookie != ""

		if !hasPanelSession && !isCookieAuth && !hasCSRFCookie {
			// If not an authenticated session or cookie-backed flow, let the auth middleware or handler reject
			c.Next()
			return
		}

		// 1. Validate Origin or Referer against request Host (or explicit CORS allowlist)
		reqHost := c.Request.Host
		origin := c.GetHeader("Origin")
		if origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (!strings.EqualFold(u.Host, reqHost) && !IsCORSAllowed(c)) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_INVALID_ORIGIN", "message": "auth.csrf_invalid_origin"},
				})
				return
			}
		} else {
			referer := c.GetHeader("Referer")
			if referer != "" {
				u, err := url.Parse(referer)
				if err != nil || !strings.EqualFold(u.Host, reqHost) {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
						"error": gin.H{"code": "CSRF_INVALID_ORIGIN", "message": "auth.csrf_invalid_origin"},
					})
					return
				}
			}
		}

		// 2. Validate X-CSRF-Token against session token and/or double-submit cookie
		inboundToken := c.GetHeader(CSRFHeader)
		if hasPanelSession {
			session, ok := val.(store.Sessions)
			if !ok || session.CsrfToken == "" {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_ERROR", "message": "auth.csrf_missing"},
				})
				return
			}
			if inboundToken == "" || subtle.ConstantTimeCompare([]byte(inboundToken), []byte(session.CsrfToken)) != 1 {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_INVALID", "message": "auth.csrf_invalid"},
				})
				return
			}
			if isCookieAuth && hasCSRFCookie && subtle.ConstantTimeCompare([]byte(inboundToken), []byte(csrfCookie)) != 1 {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_INVALID", "message": "auth.csrf_invalid"},
				})
				return
			}
		} else {
			if !hasCSRFCookie {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_ERROR", "message": "auth.csrf_missing"},
				})
				return
			}
			if inboundToken == "" || subtle.ConstantTimeCompare([]byte(inboundToken), []byte(csrfCookie)) != 1 {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error": gin.H{"code": "CSRF_INVALID", "message": "auth.csrf_invalid"},
				})
				return
			}
		}

		c.Next()
	}
}
