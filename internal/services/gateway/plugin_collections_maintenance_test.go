package gateway

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakePurger struct {
	calls atomic.Int32
	err   error
	boom  bool
}

func (f *fakePurger) PurgeExpired(context.Context) (int64, error) {
	f.calls.Add(1)
	if f.boom {
		panic("boom")
	}
	return 3, f.err
}

func waitCalls(t *testing.T, f *fakePurger, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for f.calls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %d, want >= %d", f.calls.Load(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// 失败与 panic 只记日志，调度循环继续按周期执行；取消后退出。
func TestCollectionMaintenanceKeepsRunningAfterFailures(t *testing.T) {
	for name, f := range map[string]*fakePurger{
		"error": {err: errors.New("db down")},
		"panic": {boom: true},
		"ok":    {},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				runCollectionMaintenance(ctx, f, nil, time.Millisecond, 5*time.Millisecond, nil)
				close(done)
			}()
			waitCalls(t, f, 3)
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("scheduler did not stop after cancel")
			}
		})
	}
}

// 恢复隔离期间不得清除数据。
func TestCollectionMaintenanceHonoursPause(t *testing.T) {
	f := &fakePurger{}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	runCollectionMaintenance(ctx, f, nil, time.Millisecond, 5*time.Millisecond, func() bool { return true })
	if f.calls.Load() != 0 {
		t.Fatalf("paused scheduler purged %d times", f.calls.Load())
	}
}

func TestCollectionMaintenanceDefaults(t *testing.T) {
	if collectionMaintenanceInterval != 24*time.Hour {
		t.Fatalf("retention purge must run daily, got %s", collectionMaintenanceInterval)
	}
	(&Service{}).startCollectionMaintenance(t.Context()) // 无连接池：安全跳过
}
