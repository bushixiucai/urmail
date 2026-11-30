// Package readproxy implements the W3 restricted read-only collection entry:
// a minimal, unprivileged, host-side proxy that forwards exactly one route —
// GET /metrics — to ONE fixed upstream (the pushgateway endpoint), for the
// approved collector only. It is not a generic proxy: the destination is
// fixed at startup, request paths/queries are ignored, redirects are never
// followed, writes are refused, and non-allowlisted source identities are
// rejected before any upstream contact. Fail-closed: without a valid
// configuration it refuses to start.
package readproxy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultMaxBodyBytes bounds the upstream response read so a runaway
	// upstream cannot exhaust host memory (bounded buffer, not unbounded).
	// /metrics for this stack is far smaller.
	DefaultMaxBodyBytes = 32 << 20
	// UpstreamTimeout bounds each upstream request.
	UpstreamTimeout = 10 * time.Second
)

// Config is the startup configuration. Every field is required; Run refuses
// to start when anything is missing or malformed (fail-closed, default off).
type Config struct {
	ListenAddr string   // e.g. the private bridge gateway IP:9101
	Upstream   string   // e.g. http://172.x.x.x:9091 — fixed, no per-request override
	AllowFrom  []string // CIDR allowlist of collector source identities (loopback may be included for synthetic tests)
	// MaxBodyBytes bounds the upstream response read. 0 selects
	// DefaultMaxBodyBytes. The response is read FULLY into bounded memory and
	// verified within the limit BEFORE any success is reported: truncated or
	// interrupted upstream responses degrade to a generic non-200 and never
	// leak partial metrics.
	// Heap accounting note: io.ReadAll grows the backing slice by doubling —
	// len is capped at MaxBodyBytes+1 but cap can reach ~2x; per-in-flight
	// heap is therefore bounded by ~2*MaxBodyBytes (plus per-request header
	// and bufio overhead), never by an unbounded queue.
	MaxBodyBytes int64
	// MaxInFlight caps concurrently in-flight requests (admission BEFORE any
	// upstream contact or response-buffer allocation). 0 selects
	// DefaultMaxInFlight. Over-limit requests receive an immediate 503 —
	// no queuing, no unbounded backlog, no metric bytes.
	MaxInFlight int
	// UpstreamTimeout bounds each upstream request (0 selects
	// DefaultUpstreamTimeout). On timeout or client cancellation the slot and
	// all buffers are released before the response is written.
	UpstreamTimeout time.Duration
	// MaxAcceptedConns caps SIMULTANEOUSLY OPEN accepted connections before
	// the HTTP handler (slow headers, idle keep-alive and in-flight requests
	// all occupy a slot; counted separately from MaxInFlight). 0 selects
	// DefaultMaxAcceptedConns; negative values are rejected by Validate. An
	// over-budget connection is closed at accept time — never handed to the
	// handler. The application counter is NOT the kernel listen backlog and
	// NOT site RSS.
	MaxAcceptedConns int
}

// DefaultMaxAcceptedConns bounds simultaneous accepted upstream conns.
const DefaultMaxAcceptedConns = 64

const (
	// DefaultMaxInFlight is the conservative default admission bound.
	DefaultMaxInFlight = 8
	// DefaultUpstreamTimeout bounds each upstream request.
	DefaultUpstreamTimeout = 10 * time.Second
	// IdleConnTimeout bounds idle keep-alive lifetimes (server and upstream
	// transport), so idle connections cannot accumulate without bound.
	IdleConnTimeout = 60 * time.Second
)

// Validate checks the configuration without binding anything.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("listen address is required")
	}
	if strings.TrimSpace(c.Upstream) == "" {
		return fmt.Errorf("upstream is required")
	}
	if !strings.HasPrefix(c.Upstream, "http://") && !strings.HasPrefix(c.Upstream, "https://") {
		return fmt.Errorf("upstream must be an http(s) URL")
	}
	if len(c.AllowFrom) == 0 {
		return fmt.Errorf("allow-from is required (fail-closed: refuse-all until configured)")
	}
	for _, cidr := range c.AllowFrom {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return fmt.Errorf("invalid allow-from CIDR %q: %w", cidr, err)
		}
	}
	if c.MaxAcceptedConns < 0 {
		return fmt.Errorf("max-accepted-conns must be >= 0 (got %d)", c.MaxAcceptedConns)
	}
	return nil
}

func allowedCIDRs(list []string) ([]*net.IPNet, error) {
	out := make([]*net.IPNet, 0, len(list))
	for _, cidr := range list {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, err
		}
		out = append(out, ipnet)
	}
	return out, nil
}

func ipAllowed(ips []*net.IPNet, ip net.IP) bool {
	for _, n := range ips {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Handler returns the restricted read-only http.Handler.
func Handler(cfg Config) (http.Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	ips, err := allowedCIDRs(cfg.AllowFrom)
	if err != nil {
		return nil, err
	}
	maxInFlight := cfg.MaxInFlight
	if maxInFlight <= 0 {
		maxInFlight = DefaultMaxInFlight
	}
	upstreamTimeout := cfg.UpstreamTimeout
	if upstreamTimeout <= 0 {
		upstreamTimeout = DefaultUpstreamTimeout
	}
	// Bounded idle lifecycle for upstream keep-alive connections.
	transport := &http.Transport{
		MaxIdleConns:        maxInFlight,
		MaxIdleConnsPerHost: maxInFlight,
		IdleConnTimeout:     IdleConnTimeout,
	}
	client := &http.Client{
		Timeout:   upstreamTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			// Never follow redirects: the fixed upstream must answer the
			// fixed route directly; anything else is refused upstream noise.
			return http.ErrUseLastResponse
		},
	}
	// Admission gate: fixed-size slots acquired BEFORE any upstream contact
	// or response-buffer allocation; released on success, error, timeout and
	// cancellation alike (deferred at handler exit).
	slots := make(chan struct{}, maxInFlight)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		// Source identity check FIRST (before admission slot acquisition):
		// a non-allowlisted or malformed source is rejected by rule even when
		// the pool is full — slot state must never change refusal semantics.
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ip := net.ParseIP(host)
		if ip == nil || !ipAllowed(ips, ip) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			// Over-limit (allowlisted source): immediate non-200, no
			// queuing, no unbounded backlog, no upstream contact, no metric
			// bytes.
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many in-flight requests", http.StatusServiceUnavailable)
			return
		}
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimSuffix(cfg.Upstream, "/")+"/metrics", nil)
		if err != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		limit := cfg.MaxBodyBytes
		if limit <= 0 {
			limit = DefaultMaxBodyBytes
		}
		resp, err := client.Do(upReq)
		if err != nil {
			// Generic degradation only: no upstream error detail is leaked.
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		// Read the response FULLY into bounded memory first. Success (200) is
		// reported only after the complete body is in hand and verified to be
		// within the limit: an over-limit or mid-stream-interrupted upstream
		// degrades to a generic non-200 and never leaks partial metrics.
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if readErr != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		if int64(len(body)) > limit {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	return mux, nil
}

// Run binds, serves and blocks until ctx is canceled or the listener fails.
func Run(ctx context.Context, cfg Config, errf func(format string, args ...any)) error {
	return Serve(ctx, cfg, nil, errf)
}

// Serve runs the restricted entry on a caller-provided listener (testable
// with fake listeners; zero network required). The listener is wrapped with
// the accepted-connection budget BEFORE the HTTP handler.
func Serve(ctx context.Context, cfg Config, ln net.Listener, errf func(format string, args ...any)) error {
	h, err := Handler(cfg)
	if err != nil {
		return err
	}
	if ln == nil {
		ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
		if err != nil {
			if errf != nil {
				errf("listen failed: %v", err)
			}
			return err
		}
	}
	maxConns := cfg.MaxAcceptedConns
	if maxConns == 0 {
		maxConns = DefaultMaxAcceptedConns
	}
	ln = &trackedListener{Listener: ln, cap: maxConns}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       IdleConnTimeout,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if errf != nil {
		errf("read-only collection entry listening on %s (fixed upstream %s; accepted-conn budget %d)", cfg.ListenAddr, cfg.Upstream, maxConns)
	}
	return srv.Serve(ln)
}
