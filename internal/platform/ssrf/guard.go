// Package ssrf provides SSRF-safe URL validation, dial-time IP filtering, and
// HTTP client construction to prevent access to internal or reserved networks.
package ssrf

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrBlockedIP     = errors.New("ssrf: target IP is blocked")
	ErrInvalidURL    = errors.New("ssrf: invalid URL")
	ErrBlockedScheme = errors.New("ssrf: URL scheme is not allowed")
	ErrResolveFailed = errors.New("ssrf: failed to resolve host")
)

var cgnatNet = func() *net.IPNet {
	_, ipNet, _ := net.ParseCIDR("100.64.0.0/10")
	return ipNet
}()

// Guard enforces SSRF network boundaries during URL validation and dialing.
type Guard struct {
	AllowCIDRs []*net.IPNet
	AllowHosts []string
	AllowHTTP  bool
	LookupIP   func(ctx context.Context, network, host string) ([]net.IP, error)
}

// IsBlockedIP reports whether ip belongs to a blocked internal/reserved range
// and is not explicitly permitted by g.AllowCIDRs.
func (g *Guard) IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}

	if g != nil {
		for _, allowed := range g.AllowCIDRs {
			if allowed != nil && allowed.Contains(ip) {
				return false
			}
		}
	}

	if ip.IsUnspecified() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() {
		return true
	}

	if cgnatNet.Contains(ip) {
		return true
	}

	if v4 := ip.To4(); v4 != nil && v4.Equal(net.IPv4bcast) {
		return true
	}

	return false
}

// DialContext resolves the target host, validates all resolved IPs against
// IsBlockedIP, and dials the validated IP directly to prevent DNS rebinding.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

	if g.isAllowedHost(host) {
		return dialer.DialContext(ctx, network, addr)
	}

	if ip := net.ParseIP(host); ip != nil {
		if g.IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedIP, ip.String())
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	ips, err := g.lookupIPs(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrResolveFailed, host)
	}

	for _, ip := range ips {
		if g.IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: %s resolved to %s", ErrBlockedIP, host, ip.String())
		}
	}

	return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

// NewHTTPClient returns an http.Client whose transport uses g.DialContext and
// disables automatic redirects to prevent redirect-based SSRF bypasses.
func (g *Guard) NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := &http.Transport{
		DialContext:           g.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ValidateURL verifies that rawURL uses an allowed scheme and does not resolve
// to any blocked IP address.
func (g *Guard) ValidateURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return ErrInvalidURL
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(g != nil && g.AllowHTTP && scheme == "http") {
		return fmt.Errorf("%w: %s", ErrBlockedScheme, u.Scheme)
	}

	host := u.Hostname()
	if g.isAllowedHost(host) {
		return nil
	}

	if ip := net.ParseIP(host); ip != nil {
		if g.IsBlockedIP(ip) {
			return fmt.Errorf("%w: %s", ErrBlockedIP, ip.String())
		}
		return nil
	}

	ips, err := g.lookupIPs(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%w: %s", ErrResolveFailed, host)
	}
	for _, ip := range ips {
		if g.IsBlockedIP(ip) {
			return fmt.Errorf("%w: %s resolved to %s", ErrBlockedIP, host, ip.String())
		}
	}
	return nil
}

func (g *Guard) isAllowedHost(host string) bool {
	if g == nil {
		return false
	}
	for _, allowed := range g.AllowHosts {
		if strings.EqualFold(allowed, host) {
			return true
		}
	}
	return false
}

func (g *Guard) lookupIPs(ctx context.Context, host string) ([]net.IP, error) {
	if g != nil && g.LookupIP != nil {
		return g.LookupIP(ctx, "ip", host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}
