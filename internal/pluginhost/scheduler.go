package pluginhost

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

const defaultMinTickInterval = 500 * time.Millisecond

type tickKey struct {
	pluginID string
	tickName string
}

type tickEntry struct {
	interval time.Duration
	cancel   context.CancelFunc
	inFlight atomic.Bool
}

// Scheduler runs declared on_tick loops for active plugins with a single-flight
// guard per (plugin_id, tick_name).
type Scheduler struct {
	manager     *HostManager
	logger      *slog.Logger
	minInterval time.Duration

	mu      sync.Mutex
	rootCtx context.Context
	cancel  context.CancelFunc
	entries map[tickKey]*tickEntry
	wg      sync.WaitGroup
}

// NewScheduler creates a Scheduler bound to manager.
func NewScheduler(manager *HostManager, logger *slog.Logger) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{
		manager:     manager,
		logger:      logger,
		minInterval: defaultMinTickInterval,
		entries:     make(map[tickKey]*tickEntry),
	}
}

// Start initializes the scheduler lifecycle context and performs an initial Sync.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.rootCtx == nil {
		s.rootCtx, s.cancel = context.WithCancel(ctx)
	}
	s.mu.Unlock()
	s.Sync()
}

// Sync reconciles active tick goroutines with the currently loaded plugins.
func (s *Scheduler) Sync() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.rootCtx == nil {
		return
	}

	desired := make(map[tickKey]time.Duration)
	for _, id := range s.manager.ListIDs() {
		rt, ok := s.manager.Get(id)
		if !ok {
			continue
		}
		for _, t := range rt.manifest.Ticks {
			if t.Name == "" || t.Interval == "" {
				continue
			}
			d, err := time.ParseDuration(t.Interval)
			if err != nil {
				s.logger.Warn("invalid tick interval", "plugin_id", id, "tick", t.Name, "interval", t.Interval, "error", err)
				continue
			}
			if d < s.minInterval {
				d = s.minInterval
			}
			desired[tickKey{pluginID: id, tickName: t.Name}] = d
		}
	}

	// Stop removed or changed ticks.
	for k, entry := range s.entries {
		want, ok := desired[k]
		if !ok || want != entry.interval {
			entry.cancel()
			delete(s.entries, k)
		}
	}

	// Start new ticks.
	for k, interval := range desired {
		if _, exists := s.entries[k]; exists {
			continue
		}
		tickCtx, tickCancel := context.WithCancel(s.rootCtx)
		entry := &tickEntry{
			interval: interval,
			cancel:   tickCancel,
		}
		s.entries[k] = entry
		s.wg.Add(1)
		go s.runLoop(tickCtx, k, entry)
	}
}

// Stop cancels all tick goroutines and waits for them to exit.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	for k, entry := range s.entries {
		entry.cancel()
		delete(s.entries, k)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Scheduler) runLoop(ctx context.Context, k tickKey, entry *tickEntry) {
	defer s.wg.Done()
	ticker := time.NewTicker(entry.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			// Single-flight guard: skip if a previous tick for (plugin_id, tick_name) is still running.
			if !entry.inFlight.CompareAndSwap(false, true) {
				continue
			}
			s.wg.Add(1)
			go func(ts int64) {
				defer s.wg.Done()
				defer entry.inFlight.Store(false)

				resp, err := s.manager.CallTick(ctx, k.pluginID, plugingo.TickRequest{
					TickName: k.tickName,
					NowUnix:  ts,
				})
				if err != nil && ctx.Err() == nil {
					s.logger.Debug("on_tick failed", "plugin_id", k.pluginID, "tick", k.tickName, "error", err)
				} else if err == nil && !resp.OK && resp.Error != "" {
					s.logger.Warn("on_tick returned error", "plugin_id", k.pluginID, "tick", k.tickName, "error", resp.Error)
				}
			}(now.Unix())
		}
	}
}
