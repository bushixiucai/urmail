package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// TestInitialSyncBaselineBlocksPushUntilPersisted verifies that when the first
// baseline pull fails, times out, or returns an incomplete listing, the link
// stays in initial_sync and never pushes in the same round or the next retry
// until a complete baseline is persisted.
func TestInitialSyncBaselineBlocksPushUntilPersisted(t *testing.T) {
	t.Run("incomplete listing blocks push in same and next round", func(t *testing.T) {
		v := newEnv(t, envOpts{noWritable: true})
		v.enableWritable()
		v.seedRemote("r1.ics", v.ics("uid-r1", "Remote Seed"))
		// Create a local event before initial baseline completes so outbox has work.
		v.memberCreate("Local Pending")

		// Wrap the adapter factory so Changes returns Incomplete=true on the first two runs.
		origFactory := v.e.factory
		var incompleteRuns atomic.Int32
		incompleteRuns.Store(2)
		var pushCalls atomic.Int32
		v.e.factory = &interceptFactory{
			inner: origFactory,
			onChanges: func(res synctypes.Delta, err error) (synctypes.Delta, error) {
				if err == nil && incompleteRuns.Add(-1) >= 0 {
					res.HasMore = true
					res.NextCursor = ""
				}
				return res, err
			},
			onUpsert: func() { pushCalls.Add(1) },
		}

		// Round 1: incomplete listing -> must stay initial_sync, 0 pushes.
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, reason := v.linkState(); st != StateInitialSync || reason != ReasonIncompleteListing {
			t.Fatalf("after round 1: state=%s reason=%s, want initial_sync/%s", st, reason, ReasonIncompleteListing)
		}
		if pushCalls.Load() != 0 {
			t.Fatalf("round 1 pushed %d times before baseline persisted", pushCalls.Load())
		}

		// Round 2 (retry): still incomplete -> still initial_sync, 0 pushes.
		v.clk.advance(time.Minute)
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, _ := v.linkState(); st != StateInitialSync {
			t.Fatalf("after round 2: state=%s, want initial_sync", st)
		}
		if pushCalls.Load() != 0 {
			t.Fatalf("round 2 pushed %d times before baseline persisted", pushCalls.Load())
		}

		// Round 3: complete listing -> persists baseline, transitions to active (still no push in initial_sync round).
		v.clk.advance(time.Minute)
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, _ := v.linkState(); st != StateActive {
			t.Fatalf("after round 3: state=%s, want active", st)
		}
		if pushCalls.Load() != 0 {
			t.Fatalf("round 3 (initial baseline completion) should not push yet, got %d", pushCalls.Load())
		}

		// Round 4: now active with baseline persisted -> pushes local item!
		v.clk.advance(time.Minute)
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if pushCalls.Load() == 0 {
			t.Fatalf("round 4 should push after baseline persisted")
		}
	})

	t.Run("failed and timed-out initial pulls stay initial_sync", func(t *testing.T) {
		v := newEnv(t, envOpts{noWritable: true})
		v.enableWritable()
		v.seedRemote("r1.ics", v.ics("uid-r1", "Remote Seed"))
		v.memberCreate("Local Pending")

		origFactory := v.e.factory
		var mode atomic.Int32 // 1 = temporary error, 2 = deadline exceeded, 0 = ok
		mode.Store(1)
		var pushCalls atomic.Int32
		v.e.factory = &interceptFactory{
			inner: origFactory,
			onChanges: func(res synctypes.Delta, err error) (synctypes.Delta, error) {
				switch mode.Load() {
				case 1:
					return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrTemporary}
				case 2:
					return synctypes.Delta{}, context.DeadlineExceeded
				default:
					return res, err
				}
			},
			onUpsert: func() { pushCalls.Add(1) },
		}

		// Round 1: temporary failure -> must stay initial_sync, NOT degraded.
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, _ := v.linkState(); st != StateInitialSync {
			t.Fatalf("after temporary failure: state=%s, want initial_sync", st)
		}
		if pushCalls.Load() != 0 {
			t.Fatalf("pushed during failed initial sync")
		}

		// Round 2: deadline exceeded -> must stay initial_sync, 0 pushes.
		mode.Store(2)
		v.clk.advance(10 * time.Minute)
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, _ := v.linkState(); st != StateInitialSync {
			t.Fatalf("after timeout: state=%s, want initial_sync", st)
		}
		if pushCalls.Load() != 0 {
			t.Fatalf("pushed during timed-out initial sync")
		}

		// Round 3: succeeds -> becomes active.
		mode.Store(0)
		v.clk.advance(10 * time.Minute)
		if _, err := v.run(); err != nil {
			t.Fatal(err)
		}
		if st, _ := v.linkState(); st != StateActive {
			t.Fatalf("after recovery: state=%s, want active", st)
		}
	})
}

func TestPatchSyncRejectsReservedPushDirection(t *testing.T) {
	v := newEnv(t, envOpts{noWritable: true})
	push := "push"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &push, Consent: "v1:abc"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("PatchSync(push) on pull link: got %v, want ErrInvalidArgument", err)
	}
	both := "both"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &both, Consent: "v1:abc"}); err != nil {
		t.Fatalf("PatchSync(both): %v", err)
	}
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &push}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("PatchSync(push) on writable link: got %v, want ErrInvalidArgument", err)
	}
	// Existing configuration must remain intact ("both").
	views, err := v.e.SyncViews(v.ctx, v.owner, []int64{v.linkID})
	if err != nil || views[v.linkID].Direction != "both" {
		t.Fatalf("existing direction changed: views=%+v err=%v", views, err)
	}
	pull := "pull"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &pull}); err != nil {
		t.Fatalf("PatchSync(pull): %v", err)
	}
}

type interceptFactory struct {
	inner     synctypes.AdapterFactory
	onChanges func(synctypes.Delta, error) (synctypes.Delta, error)
	onUpsert  func()
}

func (f *interceptFactory) Open(ctx context.Context, link synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	ad, err := f.inner.Open(ctx, link)
	if err != nil {
		return nil, err
	}
	return &interceptAdapter{SpokeAdapter: ad, onChanges: f.onChanges, onUpsert: f.onUpsert}, nil
}

type interceptAdapter struct {
	synctypes.SpokeAdapter
	onChanges func(synctypes.Delta, error) (synctypes.Delta, error)
	onUpsert  func()
}

func (a *interceptAdapter) Changes(ctx context.Context, cursor string, limit int) (synctypes.Delta, error) {
	res, err := a.SpokeAdapter.Changes(ctx, cursor, limit)
	if a.onChanges != nil {
		return a.onChanges(res, err)
	}
	return res, err
}

func (a *interceptAdapter) Upsert(ctx context.Context, op synctypes.UpsertOp) (synctypes.UpsertResult, error) {
	if a.onUpsert != nil {
		a.onUpsert()
	}
	return a.SpokeAdapter.Upsert(ctx, op)
}
