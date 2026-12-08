package mcp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

const defaultMaxHTTPBodyBytes = 1 << 20 // 1 MiB

// HTTPAuthenticator resolves a Principal from an incoming HTTP request.
type HTTPAuthenticator func(ctx context.Context, r *http.Request) (principal.Principal, error)

// HTTPTransportConfig configures the Remote Streamable HTTP (/mcp) handler.
type HTTPTransportConfig struct {
	ResourceBaseURL string
	Authenticator   HTTPAuthenticator
	MaxBodyBytes    int64
}

// HandleHTTP returns a gin.HandlerFunc implementing MCP Streamable HTTP on POST /mcp.
func (s *Server) HandleHTTP(cfg HTTPTransportConfig) gin.HandlerFunc {
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxHTTPBodyBytes
	}

	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Header("Allow", http.MethodPost)
			c.JSON(http.StatusMethodNotAllowed, gin.H{
				"error":   "method_not_allowed",
				"message": "POST is required for MCP Streamable HTTP",
			})
			return
		}

		p, ok := principal.FromContext(c.Request.Context())
		if !ok || !isAuthenticated(p) {
			if cfg.Authenticator != nil {
				authP, err := cfg.Authenticator(c.Request.Context(), c.Request)
				if err == nil && isAuthenticated(authP) {
					p = authP
					ok = true
				}
			}
		}

		if !ok || !isAuthenticated(p) {
			base := resolveResourceBaseURL(cfg.ResourceBaseURL, c.Request)
			c.Header("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, base))
			c.JSON(http.StatusUnauthorized, gin.H{
				"error":   "unauthorized",
				"message": "authentication required",
			})
			return
		}

		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBody+1))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "invalid_request",
				"message": "failed to read request body",
			})
			return
		}
		if int64(len(body)) > maxBody {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error":   "payload_too_large",
				"message": "request body exceeds maximum size",
			})
			return
		}

		resp, err := s.HandleJSONRPC(c.Request.Context(), p, body)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{
				"error":   "internal_error",
				"message": err.Error(),
			})
			return
		}
		if resp == nil {
			// Per MCP Streamable HTTP, notifications return 202 Accepted with empty body.
			c.Status(http.StatusAccepted)
			return
		}

		c.JSON(http.StatusOK, resp)
	}
}

func resolveResourceBaseURL(configured string, r *http.Request) string {
	if trimmed := strings.TrimRight(strings.TrimSpace(configured), "/"); trimmed != "" {
		return trimmed
	}
	if r == nil {
		return "https://localhost"
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		if idx := strings.IndexByte(proto, ','); idx >= 0 {
			proto = strings.TrimSpace(proto[:idx])
		}
		if strings.EqualFold(proto, "https") {
			scheme = "https"
		} else if strings.EqualFold(proto, "http") {
			scheme = "http"
		}
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host != "" {
		if idx := strings.IndexByte(host, ','); idx >= 0 {
			host = strings.TrimSpace(host[:idx])
		}
		if !isValidResourceHost(host) {
			host = ""
		}
	}
	if host == "" {
		if candidate := strings.TrimSpace(r.Host); isValidResourceHost(candidate) {
			host = candidate
		}
	}
	if host == "" {
		host = "localhost"
	}

	return scheme + "://" + host
}

func isValidResourceHost(host string) bool {
	if host == "" || strings.ContainsAny(host, " \t\r\n\v\f/\\@?#") {
		return false
	}
	u, err := url.Parse("http://" + host)
	if err != nil || u.Host != host || u.User != nil || u.Hostname() == "" {
		return false
	}
	return true
}
