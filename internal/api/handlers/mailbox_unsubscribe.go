package handlers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
)

type unsubscribeRequest struct {
	URL string `json:"url"`
}

var errSSRFBlocked = errors.New("unsubscribe target address is not permitted")

func isPrivateOrBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	// Block CGNAT 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

func newSSRFSafeUnsubscribeClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errSSRFBlocked
			}
			ip := net.ParseIP(host)
			if isPrivateOrBlockedIP(ip) {
				return errSSRFBlocked
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			DisableKeepAlives:     true,
			ForceAttemptHTTP2:     false,
			ResponseHeaderTimeout: 8 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "https" && scheme != "http" {
				return errSSRFBlocked
			}
			return nil
		},
	}
}

// UnsubscribeMessage performs an RFC 8058 one-click POST to a List-Unsubscribe HTTPS endpoint.
func (h *MailboxNativeHandler) UnsubscribeMessage(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if _, ok := middleware.GetMailboxSession(c); !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var req unsubscribeRequest
	if c.ShouldBindJSON(&req) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && isPrivateOrBlockedIP(ip) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("User-Agent", "urMail-Unsubscribe/1.0")

	resp, err := newSSRFSafeUnsubscribeClient().Do(httpReq)
	if err != nil {
		if errors.Is(err, errSSRFBlocked) {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		authError(c, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE")
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		authError(c, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusOK, gin.H{"unsubscribed": true, "status": resp.StatusCode})
}
