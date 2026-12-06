package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// BodyLimit caps request bodies before JSON decoding. This keeps a single
// tenant from forcing the process to buffer an unbounded payload.
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// BodyLimitWithMailboxUploads preserves the default limit except for the two
// authenticated native-mail upload routes. Wrapping is lazy: authentication can
// reject a request without reading any of its body.
func BodyLimitWithMailboxUploads(defaultBytes, uploadBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		maxBytes := defaultBytes
		switch {
		case c.Request.Method == http.MethodPost &&
			strings.HasPrefix(c.Request.URL.Path, "/api/v1/system/caddy-sites/") &&
			strings.HasSuffix(c.Request.URL.Path, "/files/deploy-zip"):
			maxBytes = 105 << 20
		case c.Request.Method == http.MethodPost &&
			strings.HasPrefix(c.Request.URL.Path, "/api/v1/system/caddy-sites/") &&
			strings.HasSuffix(c.Request.URL.Path, "/fs/upload"):
			maxBytes = 55 << 20
		case (c.Request.Method == http.MethodPost && c.Request.URL.Path == "/api/v1/mailbox/send") ||
			(c.Request.Method == http.MethodPut && c.Request.URL.Path == "/api/v1/mailbox/drafts") ||
			(c.Request.Method == http.MethodPost && c.Request.URL.Path == "/api/v1/mailbox/imports/preview") ||
			(c.Request.Method == http.MethodPost && strings.HasPrefix(c.Request.URL.Path, "/api/v1/mailbox/imports/") && strings.HasSuffix(c.Request.URL.Path, "/confirm")):
			maxBytes = uploadBytes
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}
