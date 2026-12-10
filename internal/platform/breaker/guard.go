package breaker

import (
	"sync"
	"time"
)

// HostGuard bundles the two pieces every core -> plugin-host call site needs:
// circuit breakers (stop waiting on an unhealthy host) and the cache of the
// per-stage fail-closed policy (decide what failure means).
//
// Breakers are kept per hook stage. A breaker shared by every stage would let
// failures on one stage (for example a hostile message that keeps one hook
// failing) shut the host out of every other stage, including fail-closed SMTP
// ones, so each stage trips and recovers independently.
type HostGuard struct {
	Policy *StagePolicyCache

	breakers *Group
}

// NewHostGuard builds a HostGuard. cfg configures every per-stage breaker; its
// Now clock is shared with the policy cache so tests can drive both with one
// fake clock.
func NewHostGuard(cfg Config) *HostGuard {
	return &HostGuard{
		Policy:   NewStagePolicyCache(cfg.Now),
		breakers: NewGroup(cfg, 0),
	}
}

// BreakerFor returns the circuit breaker of stage (created on first use). A nil
// guard yields a nil breaker, which always allows.
func (g *HostGuard) BreakerFor(stage string) *Breaker {
	if g == nil {
		return nil
	}
	return g.breakers.Get(stage)
}

// Learn records the fail_closed flag a host response carried. A nil flag (older
// host that does not report it) leaves the cached value untouched.
func (g *HostGuard) Learn(stage string, failClosed *bool) {
	if g == nil || failClosed == nil {
		return
	}
	g.Policy.Learn(stage, *failClosed)
}

// FailClosed reports the known fail-closed policy for stage; stages nobody has
// ever reported are fail-open.
func (g *HostGuard) FailClosed(stage string) bool {
	if g == nil {
		return false
	}
	return g.Policy.FailClosed(stage)
}

// Group is a small set of independent breakers keyed by name (for example one
// per plugin id or hook stage) so one misbehaving target cannot open the
// breaker for the others. The number of tracked keys is bounded.
type Group struct {
	cfg     Config
	maxKeys int

	mu       sync.Mutex
	breakers map[string]*Breaker
	overflow *Breaker
}

// DefaultGroupMaxKeys bounds the number of independent breakers a Group tracks.
const DefaultGroupMaxKeys = 256

// NewGroup builds a Group whose breakers share cfg. maxKeys <= 0 selects
// DefaultGroupMaxKeys; keys beyond the bound share one overflow breaker.
func NewGroup(cfg Config, maxKeys int) *Group {
	if maxKeys <= 0 {
		maxKeys = DefaultGroupMaxKeys
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Group{
		cfg:      cfg,
		maxKeys:  maxKeys,
		breakers: make(map[string]*Breaker),
		overflow: New(cfg),
	}
}

// Get returns the breaker for key, creating it on first use.
func (g *Group) Get(key string) *Breaker {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if b, ok := g.breakers[key]; ok {
		return b
	}
	if len(g.breakers) >= g.maxKeys {
		return g.overflow
	}
	b := New(g.cfg)
	g.breakers[key] = b
	return b
}
