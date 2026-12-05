package onboarding

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

const defaultResolverTimeout = 2500 * time.Millisecond

var defaultFallbackUpstreams = []string{"1.1.1.1:53", "223.5.5.5:53", "8.8.8.8:53"}

// MultiResolver tries multiple DNS resolvers in sequence with a short
// per-resolver timeout, falling back on error or NXDOMAIN.
type MultiResolver struct {
	resolvers []*net.Resolver
	timeout   time.Duration
}

// NewFallbackResolver builds a MultiResolver querying public upstreams first
// (defaulting to 1.1.1.1:53, 223.5.5.5:53, 8.8.8.8:53) and falling back to
// net.DefaultResolver last so local stub resolvers cannot mask public records.
func NewFallbackResolver(upstreams ...string) *MultiResolver {
	if len(upstreams) == 0 {
		upstreams = defaultFallbackUpstreams
	}
	resolvers := make([]*net.Resolver, 0, 1+len(upstreams))
	for _, upstream := range upstreams {
		addr := strings.TrimSpace(upstream)
		if addr == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(addr, "53")
		}
		target := addr
		resolvers = append(resolvers, &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, target)
			},
		})
	}
	resolvers = append(resolvers, net.DefaultResolver)
	return &MultiResolver{
		resolvers: resolvers,
		timeout:   defaultResolverTimeout,
	}
}

func (m *MultiResolver) tryResolvers() []*net.Resolver {
	if m == nil || len(m.resolvers) == 0 {
		return []*net.Resolver{net.DefaultResolver}
	}
	return m.resolvers
}

func (m *MultiResolver) perTimeout() time.Duration {
	if m == nil || m.timeout <= 0 {
		return defaultResolverTimeout
	}
	return m.timeout
}

func tryLookup[T any](ctx context.Context, m *MultiResolver, fn func(context.Context, *net.Resolver) (T, error)) (T, error) {
	var zero T
	var lastErr error
	timeout := m.perTimeout()
	for _, r := range m.tryResolvers() {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		subCtx, cancel := context.WithTimeout(ctx, timeout)
		res, err := fn(subCtx, r)
		cancel()
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("DNS_RESOLVER_UNAVAILABLE")
	}
	return zero, lastErr
}

// LookupMX queries MX records across configured resolvers with fallback.
func (m *MultiResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]*net.MX, error) {
		return r.LookupMX(c, name)
	})
}

// LookupTXT queries TXT records across configured resolvers with fallback.
func (m *MultiResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]string, error) {
		return r.LookupTXT(c, name)
	})
}

// LookupCNAME queries CNAME records across configured resolvers with fallback.
// If a resolver returns the queried host itself (Go's convention when no CNAME
// is found on that resolver), keep it as fallback and continue checking others.
func (m *MultiResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	var fallback string
	var lastErr error
	timeout := m.perTimeout()
	for _, r := range m.tryResolvers() {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		subCtx, cancel := context.WithTimeout(ctx, timeout)
		res, err := r.LookupCNAME(subCtx, host)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		cleanRes := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(res)), ".")
		if cleanRes != "" && cleanRes != cleanHost {
			return res, nil
		}
		if fallback == "" {
			fallback = res
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	if lastErr == nil {
		lastErr = errors.New("DNS_RESOLVER_UNAVAILABLE")
	}
	return "", lastErr
}

// LookupNS queries NS records across configured resolvers with fallback.
func (m *MultiResolver) LookupNS(ctx context.Context, name string) ([]*net.NS, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]*net.NS, error) {
		return r.LookupNS(c, name)
	})
}

// LookupA queries IPv4 A records across configured resolvers with fallback.
func (m *MultiResolver) LookupA(ctx context.Context, host string) ([]net.IP, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]net.IP, error) {
		return r.LookupIP(c, "ip4", host)
	})
}

// LookupAAAA queries IPv6 AAAA records across configured resolvers with fallback.
func (m *MultiResolver) LookupAAAA(ctx context.Context, host string) ([]net.IP, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]net.IP, error) {
		return r.LookupIP(c, "ip6", host)
	})
}

// LookupPTR queries reverse DNS PTR records across configured resolvers with fallback.
func (m *MultiResolver) LookupPTR(ctx context.Context, ip string) ([]string, error) {
	return tryLookup(ctx, m, func(c context.Context, r *net.Resolver) ([]string, error) {
		return r.LookupAddr(c, ip)
	})
}
