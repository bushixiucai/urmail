package handlers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
)

type unsubscribeRequest struct {
	URL string `json:"url"`
}

var errSSRFBlocked = errors.New("unsubscribe target address is not permitted")

var rfc6890BlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "This" network (RFC 1122 / 6890)
	netip.MustParsePrefix("10.0.0.0/8"),         // Private-Use (RFC 1918)
	netip.MustParsePrefix("100.64.0.0/10"),      // Shared Address Space / CGNAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),        // Loopback (RFC 1122)
	netip.MustParsePrefix("169.254.0.0/16"),     // Link-Local (RFC 3927)
	netip.MustParsePrefix("172.16.0.0/12"),      // Private-Use (RFC 1918)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF Protocol Assignments (RFC 6890)
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("192.88.99.0/24"),     // 6to4 Relay Anycast (RFC 3068)
	netip.MustParsePrefix("192.168.0.0/16"),     // Private-Use (RFC 1918)
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking (RFC 2544)
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("224.0.0.0/4"),        // Multicast (RFC 5771)
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved for Future Use (RFC 1112)
	netip.MustParsePrefix("255.255.255.255/32"), // Limited Broadcast (RFC 919)
	netip.MustParsePrefix("::/128"),             // Unspecified
	netip.MustParsePrefix("::1/128"),            // Loopback
	netip.MustParsePrefix("100::/64"),           // Discard-Only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),          // TEREDO (RFC 4380)
	netip.MustParsePrefix("2001:2::/48"),        // Benchmarking (RFC 5180)
	netip.MustParsePrefix("2001:db8::/32"),      // Documentation (RFC 3849)
	netip.MustParsePrefix("2002::/16"),          // 6to4 (RFC 3056)
	netip.MustParsePrefix("fc00::/7"),           // Unique Local Address (RFC 4193)
	netip.MustParsePrefix("fe80::/10"),          // Link-Local Unicast (RFC 4291)
	netip.MustParsePrefix("ff00::/8"),           // Multicast (RFC 4291)
}

const (
	unsubscribeRateLimitMax    = 10
	unsubscribeRateLimitWindow = time.Minute
)

type unsubscribeRateBucket struct {
	count   int
	resetAt time.Time
}

var unsubscribeLimiter = struct {
	mu      sync.Mutex
	buckets map[int64]unsubscribeRateBucket
	now     func() time.Time
}{
	buckets: make(map[int64]unsubscribeRateBucket),
	now:     time.Now,
}

func allowUnsubscribeRequest(mailboxID int64) bool {
	now := unsubscribeLimiter.now().UTC()
	unsubscribeLimiter.mu.Lock()
	defer unsubscribeLimiter.mu.Unlock()
	for id, b := range unsubscribeLimiter.buckets {
		if !now.Before(b.resetAt) {
			delete(unsubscribeLimiter.buckets, id)
		}
	}
	b, ok := unsubscribeLimiter.buckets[mailboxID]
	if !ok || !now.Before(b.resetAt) {
		unsubscribeLimiter.buckets[mailboxID] = unsubscribeRateBucket{
			count:   1,
			resetAt: now.Add(unsubscribeRateLimitWindow),
		}
		return true
	}
	if b.count >= unsubscribeRateLimitMax {
		return false
	}
	b.count++
	unsubscribeLimiter.buckets[mailboxID] = b
	return true
}

func isPrivateOrBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, prefix := range rfc6890BlockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func isAllowedUnsubscribePort(port string) bool {
	return port == "" || port == "80" || port == "443"
}

func newSSRFSafeUnsubscribeClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return errSSRFBlocked
			}
			if port != "80" && port != "443" {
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
			if !isAllowedUnsubscribePort(req.URL.Port()) {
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
	sess, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if !allowUnsubscribeRequest(sess.MailboxID) {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	var req unsubscribeRequest
	if c.ShouldBindJSON(&req) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || !isAllowedUnsubscribePort(parsed.Port()) {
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
