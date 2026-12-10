// Package breaker provides small, dependency-free helpers that let the core
// stop waiting on a misbehaving plugin host: a consecutive-failure circuit
// breaker and a per-stage cache of the host's last known fail-closed policy.
//
// The core must never be slowed down or broken by extension infrastructure.
// Call sites ask Allow before dialing urmail-plugin-host and report the
// outcome through Success or Failure; while the breaker is open the caller
// applies its own failure semantics immediately instead of waiting for a
// network timeout.
package breaker

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// DefaultThreshold is the number of consecutive failures that opens the breaker.
	DefaultThreshold = 5
	// DefaultOpenFor is how long the breaker stays open before a half-open probe is allowed.
	DefaultOpenFor = 30 * time.Second
)

// ErrOpen is returned by Do when the breaker rejects the call without running it.
var ErrOpen = errors.New("breaker: circuit open")

// State is the externally visible breaker state.
type State int

// Breaker states.
const (
	// StateClosed lets every call through.
	StateClosed State = iota
	// StateOpen rejects calls until the open window elapses.
	StateOpen
	// StateHalfOpen lets a single probe call through.
	StateHalfOpen
)

// String implements fmt.Stringer.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "unknown"
	}
}

// Config configures a Breaker. Zero values select the documented defaults.
type Config struct {
	// Threshold is the number of consecutive failures that opens the breaker (default 5).
	Threshold int
	// OpenFor is how long the breaker stays open before probing (default 30s).
	OpenFor time.Duration
	// Now is an injectable clock (default time.Now).
	Now func() time.Time
}

// Breaker is a concurrency-safe consecutive-failure circuit breaker.
//
// Closed: all calls pass; Threshold consecutive failures open it.
// Open: calls are rejected for OpenFor.
// Half-open: after OpenFor exactly one probe call is admitted; its success
// closes the breaker, its failure re-opens it for another OpenFor.
type Breaker struct {
	threshold int
	openFor   time.Duration
	now       func() time.Time

	mu          sync.Mutex
	failures    int
	openedAt    time.Time
	open        bool
	probing     bool
	probeBegins time.Time
}

// New builds a Breaker from cfg.
func New(cfg Config) *Breaker {
	b := &Breaker{
		threshold: cfg.Threshold,
		openFor:   cfg.OpenFor,
		now:       cfg.Now,
	}
	if b.threshold <= 0 {
		b.threshold = DefaultThreshold
	}
	if b.openFor <= 0 {
		b.openFor = DefaultOpenFor
	}
	if b.now == nil {
		b.now = time.Now
	}
	return b
}

// Allow reports whether a call may proceed. When it returns true the caller
// must report the outcome with Success or Failure (or Forget when the outcome
// says nothing about host health, for example a caller-side cancellation).
// A nil Breaker always allows.
func (b *Breaker) Allow() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return true
	}
	now := b.now()
	if now.Sub(b.openedAt) < b.openFor {
		return false
	}
	// Half-open: admit one probe. A probe whose outcome was never reported
	// (for example a leaked call) is superseded after another open window so
	// the breaker cannot wedge shut.
	if b.probing && now.Sub(b.probeBegins) < b.openFor {
		return false
	}
	b.probing = true
	b.probeBegins = now
	return true
}

// Success records a successful call and closes the breaker.
func (b *Breaker) Success() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.failures = 0
	b.open = false
	b.probing = false
	b.mu.Unlock()
}

// Failure records a failed call. It opens the breaker after Threshold
// consecutive failures, or re-opens it when a half-open probe fails.
func (b *Breaker) Failure() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		// Only a failed half-open probe restarts the window; stragglers that
		// were already in flight when the breaker opened are ignored.
		if b.probing {
			b.openedAt = b.now()
			b.probing = false
		}
		return
	}
	b.failures++
	if b.failures >= b.threshold {
		b.open = true
		b.openedAt = b.now()
		b.probing = false
	}
}

// Forget releases a half-open probe slot without counting a success or a
// failure. Use it when the outcome says nothing about host health.
func (b *Breaker) Forget() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.probing = false
	b.mu.Unlock()
}

// ReportError classifies a transport-level error from a host call. Connection
// errors, resets and timeouts (including a deadline) say the host is unhealthy
// and count as failures; an explicit cancellation means the caller went away
// and says nothing about the host, so it only releases a half-open probe slot.
func (b *Breaker) ReportError(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		b.Forget()
		return
	}
	b.Failure()
}

// ReportStatus classifies a non-2xx HTTP status from a host call. Only 5xx
// responses count as host failures. A 4xx (bad request, wrong secret, unknown
// plugin, payload too large, ...) is the host correctly refusing one request
// and is attacker-triggerable, so it must never trip the breaker: it only
// releases a half-open probe slot. It returns true when the status was
// counted as a failure.
func (b *Breaker) ReportStatus(code int) bool {
	if code >= 500 {
		b.Failure()
		return true
	}
	b.Forget()
	return false
}

// State returns the current state without mutating it.
func (b *Breaker) State() State {
	if b == nil {
		return StateClosed
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return StateClosed
	}
	if b.now().Sub(b.openedAt) < b.openFor {
		return StateOpen
	}
	return StateHalfOpen
}

// Do runs fn when the breaker allows it and records the outcome. A nil error
// is a success; any other error is a failure. It returns ErrOpen when the call
// was rejected without running fn.
func (b *Breaker) Do(fn func() error) error {
	if !b.Allow() {
		return ErrOpen
	}
	if err := fn(); err != nil {
		b.Failure()
		return err
	}
	b.Success()
	return nil
}
