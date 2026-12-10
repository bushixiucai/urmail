package breaker

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// DefaultStagePolicyRefreshInterval is how often an out-of-band source (the
// database for urmaild, the plugin host's stage-policy endpoint for the
// milters) is re-read.
const DefaultStagePolicyRefreshInterval = 60 * time.Second

// StagePolicyCache remembers, per hook stage, whether the stage must fail
// closed (defer / 451) when the plugin host cannot be reached.
//
// Two writers feed it, and the most recent write for a stage wins:
//
//   - Learn: the fail_closed flag carried by a successful host response.
//   - Replace: an authoritative snapshot read out-of-band (database or the
//     host's stage-policy endpoint). Replace is what closes the cold-start
//     hole: a process that has never completed a hook call still knows which
//     stages are protected.
//
// Entries never expire. An expiring entry would silently turn a protected
// stage back into fail-open while the host is down, which is exactly when the
// answer matters. A stage nobody has ever reported is fail-open (without any
// installed security plugin a host outage must not defer all mail).
type StagePolicyCache struct {
	now func() time.Time

	mu      sync.RWMutex
	entries map[string]stagePolicyEntry
	synced  bool
}

type stagePolicyEntry struct {
	failClosed bool
	learnedAt  time.Time
}

// NewStagePolicyCache builds a cache. A nil clock selects time.Now.
func NewStagePolicyCache(now func() time.Time) *StagePolicyCache {
	if now == nil {
		now = time.Now
	}
	return &StagePolicyCache{
		now:     now,
		entries: make(map[string]stagePolicyEntry),
	}
}

// Learn records the host-reported fail_closed value for stage.
func (c *StagePolicyCache) Learn(stage string, failClosed bool) {
	if c == nil || stage == "" {
		return
	}
	c.mu.Lock()
	c.entries[stage] = stagePolicyEntry{failClosed: failClosed, learnedAt: c.now()}
	c.mu.Unlock()
}

// Replace installs an authoritative snapshot: every stage in failClosedStages
// becomes fail-closed and every other stage the cache has ever heard of
// becomes fail-open. Call it only with a complete, successfully read snapshot;
// on a read failure keep the previous state by not calling Replace.
func (c *StagePolicyCache) Replace(failClosedStages []string) {
	if c == nil {
		return
	}
	set := make(map[string]struct{}, len(failClosedStages))
	for _, s := range failClosedStages {
		if s != "" {
			set[s] = struct{}{}
		}
	}
	now := c.now()
	c.mu.Lock()
	for stage := range c.entries {
		if _, ok := set[stage]; !ok {
			c.entries[stage] = stagePolicyEntry{failClosed: false, learnedAt: now}
		}
	}
	for stage := range set {
		c.entries[stage] = stagePolicyEntry{failClosed: true, learnedAt: now}
	}
	c.synced = true
	c.mu.Unlock()
}

// Synced reports whether an authoritative snapshot has ever been installed.
func (c *StagePolicyCache) Synced() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.synced
}

// FailClosedStages returns the stages currently marked fail-closed, sorted.
func (c *StagePolicyCache) FailClosedStages() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []string
	for stage, e := range c.entries {
		if e.failClosed {
			out = append(out, stage)
		}
	}
	sort.Strings(out)
	return out
}

// FailClosed reports the last known fail-closed value for stage. A stage that
// was never reported is fail-open; a reported value never expires.
func (c *StagePolicyCache) FailClosed(stage string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	e, ok := c.entries[stage]
	c.mu.RUnlock()
	return ok && e.failClosed
}

// StagePolicyFetcher reads the complete set of fail-closed stages from an
// authoritative source.
type StagePolicyFetcher func(ctx context.Context) ([]string, error)

// RefreshStagePolicy reads one snapshot with fetch and installs it. On error
// the previous cache contents are kept untouched and the error is returned.
func RefreshStagePolicy(ctx context.Context, cache *StagePolicyCache, fetch StagePolicyFetcher) error {
	if cache == nil || fetch == nil {
		return nil
	}
	stages, err := fetch(ctx)
	if err != nil {
		return err
	}
	cache.Replace(stages)
	return nil
}

// RunStagePolicyRefresher refreshes cache from fetch once immediately and then
// every interval until ctx ends. It blocks, so run it in a goroutine. While
// the source is unreachable the last snapshot stays in force (stale rather
// than empty); when no snapshot has ever been read it warns that unknown
// stages default to fail-open. interval <= 0 selects
// DefaultStagePolicyRefreshInterval; a nil logger selects slog.Default().
func RunStagePolicyRefresher(ctx context.Context, cache *StagePolicyCache, fetch StagePolicyFetcher, interval time.Duration, logger *slog.Logger) {
	if cache == nil || fetch == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultStagePolicyRefreshInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	failing := false
	refresh := func() {
		err := RefreshStagePolicy(ctx, cache, fetch)
		switch {
		case err == nil:
			if failing {
				logger.Info("hook stage policy source recovered")
			}
			failing = false
		case ctx.Err() != nil:
			// Shutting down; not a source failure.
		case !failing:
			failing = true
			if cache.Synced() {
				logger.Warn("hook stage policy refresh failed; keeping the last known policy", "error", err)
			} else {
				logger.Warn("hook stage policy never loaded; stages default to fail-open until it is available", "error", err)
			}
		}
	}
	refresh()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}
