package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// M5 T6 混沌：断连、乱序、重复响应、etag 漂移、写成功后响应丢失 → 对账收敛、不双发 / 不误删。

func TestChaosDisconnectDuringPullConverges(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.seedRemote("b.ics", v.ics("uid-b", "B"))
	v.runOK()
	v.fx.Fault().Timeout(false, davfixture.On("changes"), davfixture.Times(1))
	_, _ = v.run()
	v.settle(4)
	live := v.liveSummaries()
	if live["A"] != 1 || live["B"] != 1 {
		t.Fatalf("disconnect must not lose local rows: %v", live)
	}
}

func TestChaosReorderListingDoesNotMisapply(t *testing.T) {
	v := newEnv(t, envOpts{fixture: []davfixture.Option{davfixture.WithCursor(davfixture.None)}})
	for i := range 5 {
		v.seedRemote(fmt.Sprintf("r%d.ics", i), v.ics(fmt.Sprintf("uid-r%d", i), fmt.Sprintf("R%d", i)))
	}
	v.runOK()
	rule := v.fx.Fault().ReorderItems(davfixture.On("changes"), davfixture.Times(2))
	v.settle(3)
	rule.Remove()
	if n := len(v.liveSummaries()); n != 5 {
		t.Fatalf("reordered listing changed local set: %v", v.liveSummaries())
	}
}

func TestChaosDuplicateListingRejectedOrIdempotent(t *testing.T) {
	v := newEnv(t, envOpts{fixture: []davfixture.Option{davfixture.WithCursor(davfixture.None)}})
	for i := range 4 {
		v.seedRemote(fmt.Sprintf("d%d.ics", i), v.ics(fmt.Sprintf("uid-d%d", i), fmt.Sprintf("D%d", i)))
	}
	v.runOK()
	baseline := len(v.liveSummaries())
	rule := v.fx.Fault().DupHref(davfixture.On("changes"), davfixture.Times(1))
	_, _ = v.run()
	rule.Remove()
	v.settle(3)
	if n := len(v.liveSummaries()); n != baseline {
		t.Fatalf("dup href listing must not invent rows: before=%d after=%d %v", baseline, n, v.liveSummaries())
	}
}

func TestChaosETagDriftReconcilesWithoutBlindReplay(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Local Edit")
	v.fx.Fault().TamperETag(davfixture.On("upsert"), davfixture.Times(1))
	v.settle(5)
	// 不应出现两条上游资源；本地仍有且仅有一行存活。
	if n := len(v.liveSummaries()); n != 1 {
		t.Fatalf("etag drift must converge to one live row: %v", v.liveSummaries())
	}
	if n := len(v.remoteSummaries()); n != 1 {
		t.Fatalf("etag drift must not create duplicate upstream: %v", v.remoteSummaries())
	}
}

func TestChaosUncertainWriteAfterApplyDoesNotDoublePush(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	id := v.memberCreate("New Uncertain")
	_ = id
	before := len(v.calls("upsert"))
	v.fx.Fault().Timeout(true, davfixture.On("upsert"), davfixture.Times(1)) // 写已落地、响应丢失
	v.settle(5)
	after := len(v.calls("upsert"))
	// 允许有限重试 / 对账读回，但不得指数级双写。
	if after > before+4 {
		t.Fatalf("uncertain write replayed too many times: before=%d after=%d", before, after)
	}
	if n := len(v.remoteSummaries()); n < 2 {
		t.Fatalf("applied write must eventually be visible upstream: %v", v.remoteSummaries())
	}
}

func TestChaosClockSkewAncientDoesNotBreakLease(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	v.fx.Fault().ClockSkew(-40 * 365 * 24 * time.Hour) // 远古
	v.remoteEdit("a.ics", "Ancient Remote")
	v.fx.Fault().ClockSkew(0)
	v.settle(3)
	if st, _ := v.linkState(); st != StateActive && st != StateNeedsAttention {
		t.Fatalf("ancient clock must not corrupt link state: %s", st)
	}
	if len(v.liveSummaries()) == 0 {
		t.Fatal("ancient clock wiped local")
	}
}
