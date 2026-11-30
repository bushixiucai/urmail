package composev2

// Consumption registry fail-closed tests (r3 R3.3, PM 0b05876e): atomic
// persistence, replay rejection, clock-skew rejection, registry-unreadable
// fail-closed, concurrent consume serialization.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConsumptionRegistryConsumeAndReplay(t *testing.T) {
	reg := NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json"))
	rec := ConsumptionRecord{Nonce: "n-1", Generation: 7, Candidate: "cand-a", ConsumedAt: time.Now()}
	if err := reg.Consume(rec); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if err := reg.Consume(rec); err == nil {
		t.Fatal("replay (same nonce second consume) must be rejected")
	}
	has, err := reg.Has("n-1")
	if err != nil || !has {
		t.Fatalf("Has(n-1) = %v %v, want true", has, err)
	}
}

func TestConsumptionRegistryCrossRestartReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consumption.json")
	rec := ConsumptionRecord{Nonce: "n-x", Generation: 3, Candidate: "cand-b", ConsumedAt: time.Now()}
	// 第一实例（进程模拟）注册
	reg1 := NewConsumptionRegistry(path)
	if err := reg1.Consume(rec); err != nil {
		t.Fatalf("first-instance consume: %v", err)
	}
	// 第二实例（跨重启重放模拟）同 nonce
	reg2 := NewConsumptionRegistry(path)
	if err := reg2.Consume(rec); err == nil {
		t.Fatal("cross-restart replay must be rejected")
	}
}

func TestConsumptionRegistryClockSkewReject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consumption.json")
	rec := ConsumptionRecord{Nonce: "n-future", Generation: 1, Candidate: "c", ConsumedAt: time.Now().Add(1 * time.Hour)}
	// 直接写文件模拟未来时间戳（绕过 Consume 的正常流程）
	if err := writeConsumptionFile(path, []ConsumptionRecord{rec}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	reg := NewConsumptionRegistry(path)
	// loadLocked 应拒绝未来时间戳
	if err := reg.Consume(ConsumptionRecord{Nonce: "n-other"}); err == nil {
		t.Fatal("clock skew must fail-closed reject")
	}
}

func TestConsumptionRegistryUnreadableFailClosed(t *testing.T) {
	reg := NewConsumptionRegistry("/proc/nonexistent/consumption.json")
	if err := reg.Consume(ConsumptionRecord{Nonce: "n-1"}); err == nil {
		t.Fatal("registry unreadable must fail-closed reject")
	}
}

func TestConsumptionRegistryConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consumption.json")
	reg := NewConsumptionRegistry(path)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_ = reg.Consume(ConsumptionRecord{Nonce: nonceFor(n), Generation: uint64(n)})
		}(i)
	}
	wg.Wait()
	has, err := reg.Has(nonceFor(0))
	if err != nil || !has {
		t.Fatalf("Has(0) = %v %v", has, err)
	}
}

func nonceFor(n int) string { return "nonce-" + string(rune('a'+n%26)) + string(rune('0'+n/26%10)) }

func writeConsumptionFile(path string, recs []ConsumptionRecord) error {
	f := consumptionFile{Records: recs}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return osWriteFile(path, b)
}

// 并发去重：同 nonce 只留一条
func TestConsumptionRegistrySameNonceConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consumption.json")
	reg := NewConsumptionRegistry(path)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = reg.Consume(ConsumptionRecord{Nonce: "same", Generation: 1})
		}()
	}
	wg.Wait()
	has, _ := reg.Has("same")
	if !has {
		t.Fatal("same nonce should be recorded")
	}
}

func TestConsumptionRegistryCrossInstanceConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consumption.json")

	// Same nonce across separate ConsumptionRegistry instances: exactly 1 wins.
	const sameCallers = 5
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < sameCallers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			inst := NewConsumptionRegistry(path)
			if err := inst.Consume(ConsumptionRecord{Nonce: "cross-same", Generation: 1, OpLockFingerprint: "fp"}); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("cross-instance same nonce wins=%d, want 1", got)
	}

	// Distinct nonces across separate ConsumptionRegistry instances: all persisted, zero loss.
	const distinct = 8
	errs := make([]error, distinct)
	for i := 0; i < distinct; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			inst := NewConsumptionRegistry(path)
			errs[idx] = inst.Consume(ConsumptionRecord{
				Nonce:             fmt.Sprintf("cross-n-%d", idx),
				Generation:        uint64(idx + 1),
				OpLockFingerprint: "fp",
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("distinct nonce %d failed: %v", i, err)
		}
	}
	reader := NewConsumptionRegistry(path)
	for i := 0; i < distinct; i++ {
		has, err := reader.Has(fmt.Sprintf("cross-n-%d", i))
		if err != nil || !has {
			t.Fatalf("Has(cross-n-%d) = (%v, %v), want (true, nil)", i, has, err)
		}
	}
}

func osWriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}
