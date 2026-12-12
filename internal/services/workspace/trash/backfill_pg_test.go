package trash_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// clock 是可手动拨动的测试时钟（Backfill / Purger 的 Now 注入）。
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Now().UTC().Truncate(time.Second)} }
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func (e *env) backfill(c *clock) *trash.Backfill {
	zero := time.Duration(0)
	b := trash.NewBackfill(e.platform, 4000)
	b.Interval, b.DoneCheckEvery, b.Now = &zero, &zero, c.Now
	return b
}

func (e *env) purger(c *clock) *trash.Purger {
	p := trash.NewPurger(e.platform)
	p.Now = c.Now
	return p
}

type rowState struct {
	version   int64
	trashedBy string
	purge     *time.Time
	deleted   *time.Time
}

func (e *env) rowOf(table string, id int64) rowState {
	e.t.Helper()
	var r rowState
	if err := e.platform.QueryRow(e.ctx, fmt.Sprintf(`SELECT version, trashed_by, purge_after, deleted_at FROM %s WHERE id=$1`, table), id).Scan(&r.version, &r.trashedBy, &r.purge, &r.deleted); err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) tickUntil(b *trash.Backfill, stage trash.Stage) trash.Status {
	e.t.Helper()
	for i := 0; i < 200; i++ {
		if _, err := b.Tick(e.ctx); err != nil {
			e.t.Fatal(err)
		}
		st, err := b.Status(e.ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		if st.Stage == stage {
			return st
		}
	}
	e.t.Fatalf("never reached stage %s", stage)
	return trash.Status{}
}

// TestBackfillStampsAcrossTheCutoff：升级前 30 天内删除 → 可见（legacy）；更早 → 不可见（legacy_expired）；
// 边界 ±1s；只读镜像里的墓碑、联系人同样处理；已有 purge_after 的新墓碑不被改写；打标不改 version、不写 change、不入出站队列。
func TestBackfillStampsAcrossTheCutoff(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	cutoff := c.Now().Add(-30 * 24 * time.Hour)

	evNew := e.legacyEvent(e.boxA, e.calA, "new", c.Now().Add(-3*24*time.Hour))
	evEdgeIn := e.legacyEvent(e.boxA, e.calA, "edge-in", cutoff.Add(time.Second))
	evEdgeOut := e.legacyEvent(e.boxA, e.calA, "edge-out", cutoff.Add(-time.Second))
	evOld := e.legacyEvent(e.boxA, e.calA, "old", c.Now().Add(-120*24*time.Hour))
	ctNew := e.legacyContact(e.boxA, e.bookA, "new", c.Now().Add(-10*24*time.Hour))
	ctOld := e.legacyContact(e.boxA, e.bookA, "old", c.Now().Add(-100*24*time.Hour))

	// 只读镜像里的墓碑（引擎写者删除，升级前没有 purge_after）。
	link := e.link("calendar", e.boxA, e.calA, "pull")
	mirrorNew := e.engineEvent(link, e.boxA, e.calA, "mirror-new")
	mirrorOld := e.engineEvent(link, e.boxA, e.calA, "mirror-old")
	for id, ago := range map[int64]time.Duration{mirrorNew: 2 * 24 * time.Hour, mirrorOld: 200 * 24 * time.Hour} {
		if err := e.run(engineGUC(link), `UPDATE mailbox_events SET deleted_at=$2, status='cancelled', version=version+1 WHERE id=$1`, id, c.Now().Add(-ago)); err != nil {
			t.Fatal(err)
		}
		if err := e.run(engineGUC(link), `UPDATE mailbox_events SET trashed_by='', purge_after=NULL WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	// 升级后才删除的新墓碑已经由触发器打过标，清理器不得改写。
	stamped := e.event(e.boxB, e.calB, "stamped")
	e.softDeleteEvent(stamped)

	ids := []int64{evNew, evEdgeIn, evEdgeOut, evOld, mirrorNew, mirrorOld, stamped}
	before := map[int64]rowState{}
	for _, id := range ids {
		before[id] = e.rowOf("mailbox_events", id)
	}
	contactBefore := map[int64]rowState{ctNew: e.rowOf("mailbox_contacts", ctNew), ctOld: e.rowOf("mailbox_contacts", ctOld)}
	changes := e.count(`SELECT count(*) FROM mailbox_changes`)
	outbox := e.count(`SELECT count(*) FROM workspace.sync_outbox`)

	b := e.backfill(c)
	st := e.tickUntil(b, trash.StageWait)
	armed := c.Now().Add(24 * time.Hour)
	if st.ArmedAt == nil || !st.ArmedAt.Equal(armed) || st.T0 == nil || !st.T0.Equal(c.Now()) || !st.Cutoff.Equal(cutoff) {
		t.Fatalf("t0/cutoff/armed_at = %v / %v / %v", st.T0, st.Cutoff, st.ArmedAt)
	}

	for _, id := range []int64{evNew, evEdgeIn, mirrorNew} {
		r := e.rowOf("mailbox_events", id)
		if r.trashedBy != "legacy" || r.purge == nil || !r.purge.Equal(r.deleted.Add(30*24*time.Hour)) {
			t.Fatalf("event %d should be a visible legacy tombstone: %+v", id, r)
		}
	}
	for _, id := range []int64{evEdgeOut, evOld, mirrorOld} {
		r := e.rowOf("mailbox_events", id)
		if r.trashedBy != "legacy_expired" || r.purge == nil || r.purge.Before(armed) || !r.purge.Before(armed.Add(6*24*time.Hour)) {
			t.Fatalf("event %d should be hidden and scheduled inside [armed_at, armed_at+6d): %+v", id, r)
		}
	}
	if r := e.rowOf("mailbox_contacts", ctNew); r.trashedBy != "legacy" || !r.purge.Equal(r.deleted.Add(30*24*time.Hour)) {
		t.Fatalf("new contact tombstone: %+v", r)
	}
	if r := e.rowOf("mailbox_contacts", ctOld); r.trashedBy != "legacy_expired" || r.purge.Before(armed) {
		t.Fatalf("old contact tombstone: %+v", r)
	}
	if after, b4 := e.rowOf("mailbox_events", stamped), before[stamped]; after.version != b4.version || after.trashedBy != b4.trashedBy || !after.purge.Equal(*b4.purge) {
		t.Fatalf("an already stamped tombstone was rewritten: %+v -> %+v", b4, after)
	}
	for id, b4 := range before {
		if after := e.rowOf("mailbox_events", id); after.version != b4.version || !after.deleted.Equal(*b4.deleted) {
			t.Fatalf("event %d: version/deleted_at changed by stamping: %+v -> %+v", id, b4, after)
		}
	}
	for id, b4 := range contactBefore {
		if after := e.rowOf("mailbox_contacts", id); after.version != b4.version {
			t.Fatalf("contact %d version changed", id)
		}
	}
	if e.count(`SELECT count(*) FROM mailbox_changes`) != changes || e.count(`SELECT count(*) FROM workspace.sync_outbox`) != outbox {
		t.Fatal("stamping must not write mailbox_changes or enqueue outbox rows")
	}
	if st.Counts.StampedVisible != 4 || st.Counts.StampedExpired != 4 {
		t.Fatalf("counts = %+v, want 4 visible / 4 hidden", st.Counts)
	}

	// 回收站里：可见的存量墓碑出现，更早的不可见。
	page, err := e.svc().List(e.ctx, e.ownerA(), trash.KindEvent, "", 50)
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("A's event trash = %+v err=%v, want the 3 legacy tombstones", page.Items, err)
	}
	cpage, err := e.svc().List(e.ctx, e.ownerA(), trash.KindContact, "", 50)
	if err != nil || len(cpage.Items) != 1 {
		t.Fatalf("A's contact trash = %+v err=%v", cpage.Items, err)
	}
	if e.auditCount("trash.backfill.started") != 1 {
		t.Fatal("start must be audited exactly once")
	}
}

// TestBackfillWaitsTwentyFourHoursBeforeAnyPurge：上膛前（armed_at = t0+24h）零清理，之后才放行。
func TestBackfillWaitsTwentyFourHoursBeforeAnyPurge(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	var ids []int64
	for i := 0; i < 4; i++ {
		ids = append(ids, e.legacyEvent(e.boxA, e.calA, fmt.Sprintf("old-%d", i), c.Now().Add(-90*24*time.Hour)))
	}
	b, p := e.backfill(c), e.purger(c)
	e.tickUntil(b, trash.StageWait)
	for _, id := range ids {
		e.expire("mailbox_events", id) // 即使 purge_after 已到期，上膛前也不得清理
	}
	for _, advance := range []time.Duration{0, time.Hour, 22*time.Hour + 58*time.Minute} {
		c.Advance(advance)
		if _, err := b.Tick(e.ctx); err != nil {
			t.Fatal(err)
		}
		if res, err := p.Tick(e.ctx); err != nil || res.Events != 0 {
			t.Fatalf("purged inside the 24h arming delay: %+v err=%v", res, err)
		}
	}
	if st, _ := b.Status(e.ctx); st.Stage != trash.StageWait {
		t.Fatalf("stage = %s, want wait", st.Stage)
	}
	c.Advance(2 * time.Minute) // 越过 armed_at
	st := e.tickUntil(b, trash.StagePurge)
	if st.Counts.Purged != 0 {
		t.Fatal("nothing purged yet")
	}
	res, err := p.Tick(e.ctx)
	if err != nil || res.Events != 4 || res.LegacyExpired != 4 {
		t.Fatalf("purge after arming = %+v err=%v", res, err)
	}
	if st, _ = b.Status(e.ctx); st.Counts.Purged != 4 {
		t.Fatalf("purged count = %d", st.Counts.Purged)
	}
	// 全部清完 → done，写 completed 与 progress 审计。
	e.tickUntil(b, trash.StageDone)
	if e.auditCount("trash.backfill.completed") != 1 || e.auditCount("trash.backfill.progress") != 1 || e.auditCount("trash.backfill.armed") != 1 {
		t.Fatalf("audit started/armed/progress/completed = %d/%d/%d/%d", e.auditCount("trash.backfill.started"), e.auditCount("trash.backfill.armed"),
			e.auditCount("trash.backfill.progress"), e.auditCount("trash.backfill.completed"))
	}
}

// TestBackfillSpreadsMailboxesOverSixDays：每邮箱的清理时刻落在 [armed_at, armed_at+6d)，同一邮箱共享同一时刻（按邮箱哈希摊平）。
func TestBackfillSpreadsMailboxesOverSixDays(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	var domain int64
	e.scan(&domain, `SELECT id FROM domains WHERE tenant_id=$1`, e.tenant)
	var boxC, calC int64
	e.scan(&boxC, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'third','third@trash.test','x','active') RETURNING id`, e.tenant, domain)
	e.scan(&calC, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Work') RETURNING id`, e.tenant, boxC)
	boxes := map[int64]int64{e.boxA: e.calA, e.boxB: e.calB, boxC: calC}
	for box, cal := range boxes {
		for i := 0; i < 12; i++ {
			e.legacyEvent(box, cal, fmt.Sprintf("u-%d-%d", box, i), c.Now().Add(-45*24*time.Hour))
		}
	}
	e.tickUntil(e.backfill(c), trash.StageWait)
	armed := c.Now().Add(24 * time.Hour)
	seen := map[time.Time]bool{}
	for box := range boxes {
		var n int64
		var lo, hi time.Time
		e.scan(&n, `SELECT count(DISTINCT purge_after) FROM mailbox_events WHERE mailbox_id=$1`, box)
		e.scan(&lo, `SELECT min(purge_after) FROM mailbox_events WHERE mailbox_id=$1`, box)
		e.scan(&hi, `SELECT max(purge_after) FROM mailbox_events WHERE mailbox_id=$1`, box)
		if n != 1 || lo.Before(armed) || !lo.Before(armed.Add(6*24*time.Hour)) {
			t.Fatalf("mailbox %d: %d distinct purge times, lo=%v hi=%v (armed %v)", box, n, lo, hi, armed)
		}
		seen[lo] = true
	}
	if len(seen) < 2 {
		t.Fatalf("all 3 mailboxes were scheduled at the same instant: %v", seen)
	}
}

func TestBackfillPauseResumeAbort(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	for i := 0; i < 6; i++ {
		e.legacyEvent(e.boxA, e.calA, fmt.Sprintf("o%d", i), c.Now().Add(-70*24*time.Hour))
	}
	for i := 0; i < 2; i++ {
		e.legacyContact(e.boxA, e.bookA, fmt.Sprintf("c%d", i), c.Now().Add(-5*24*time.Hour))
	}
	b := e.backfill(c)
	b.BatchSize, b.MaxBatchesPerTick = 2, 1

	if err := b.Pause(e.ctx, "x"); !errors.Is(err, trash.ErrNotStarted) {
		t.Fatalf("pause before start = %v", err)
	}
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	progress := e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NOT NULL`)
	if progress != 2 {
		t.Fatalf("first tick stamped %d rows, want one batch of 2", progress)
	}
	if err := b.Pause(e.ctx, "maintenance window"); err != nil {
		t.Fatal(err)
	}
	if err := b.Pause(e.ctx, "again"); err != nil {
		t.Fatalf("pause must be idempotent: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err := b.Tick(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NOT NULL`) != progress {
		t.Fatal("a paused backfill must not stamp anything")
	}
	st, _ := b.Status(e.ctx)
	if st.Stage != trash.StagePaused || st.PauseReason != "maintenance window" || st.ResumeStage != trash.StageStamp {
		t.Fatalf("paused status = %+v", st)
	}
	if err := b.Resume(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Resume(e.ctx); !errors.Is(err, trash.ErrBadState) {
		t.Fatalf("resume while running = %v", err)
	}
	st = e.tickUntil(b, trash.StageWait)
	if e.count(`SELECT count(*) FROM mailbox_events WHERE deleted_at IS NOT NULL AND purge_after IS NULL`) != 0 {
		t.Fatal("resume must continue to completion")
	}
	if st.Counts.StampedExpired != 6 || st.Counts.StampedVisible != 2 {
		t.Fatalf("counts after resume = %+v (no row may be counted twice)", st.Counts)
	}

	// 中止：legacy_expired 回到「永久保留」（purge_after = NULL），可见的 legacy 保持不变；之后无法续跑。
	if err := b.Abort(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Abort(e.ctx); err != nil {
		t.Fatalf("abort must be idempotent: %v", err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE trashed_by='legacy_expired' AND purge_after IS NULL`) != 6 {
		t.Fatal("abort must clear purge_after of hidden tombstones")
	}
	if e.count(`SELECT count(*) FROM mailbox_contacts WHERE trashed_by='legacy' AND purge_after IS NOT NULL`) != 2 {
		t.Fatal("abort must keep the visible legacy tombstones stamped")
	}
	if err := b.Resume(e.ctx); !errors.Is(err, trash.ErrBadState) {
		t.Fatalf("resume after abort = %v", err)
	}
	if err := b.Pause(e.ctx, "x"); !errors.Is(err, trash.ErrBadState) {
		t.Fatalf("pause after abort = %v", err)
	}
	c.Advance(10 * 24 * time.Hour)
	if res, err := e.purger(c).Tick(e.ctx); err != nil || res.LegacyExpired != 0 {
		t.Fatalf("purger after abort = %+v err=%v", res, err)
	}
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE trashed_by='legacy_expired'`) != 6 {
		t.Fatal("hidden tombstones must survive an aborted backfill")
	}
	if e.auditCount("trash.backfill.paused") != 1 || e.auditCount("trash.backfill.resumed") != 1 || e.auditCount("trash.backfill.aborted") != 1 {
		t.Fatalf("audit paused/resumed/aborted = %d/%d/%d", e.auditCount("trash.backfill.paused"), e.auditCount("trash.backfill.resumed"), e.auditCount("trash.backfill.aborted"))
	}
}

func TestBackfillAbortMidwayLeavesUnstampedRowsAlone(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	for i := 0; i < 6; i++ {
		e.legacyEvent(e.boxA, e.calA, fmt.Sprintf("m%d", i), c.Now().Add(-70*24*time.Hour))
	}
	b := e.backfill(c)
	b.BatchSize, b.MaxBatchesPerTick = 2, 1
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Abort(e.ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := b.Tick(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NOT NULL`) != 0 {
		t.Fatal("an aborted backfill must leave every tombstone unscheduled")
	}
}

// TestBackfillAutoPausesAfterRestoreEpochChange：备份恢复纪元变化 → 自动暂停（RESTORE），resume 后重新打标并重新计 24h 上膛延迟。
func TestBackfillAutoPausesAfterRestoreEpochChange(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	for i := 0; i < 3; i++ {
		e.legacyEvent(e.boxA, e.calA, fmt.Sprintf("r%d", i), c.Now().Add(-70*24*time.Hour))
	}
	b := e.backfill(c)
	b.BatchSize, b.MaxBatchesPerTick = 2, 1
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO settings(scope,scope_id,key,value) VALUES('platform',0,'restore_replay_review','{"sync_epoch": 9}')
		ON CONFLICT (scope,scope_id,key) DO UPDATE SET value='{"sync_epoch": 9}'`)
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	st, _ := b.Status(e.ctx)
	if st.Stage != trash.StagePaused || st.PauseReason != trash.PauseRestore {
		t.Fatalf("after a restore epoch change: %+v", st)
	}
	stamped := e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NOT NULL`)
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NOT NULL`) != stamped {
		t.Fatal("must stay paused until an operator resumes")
	}
	c.Advance(2 * time.Hour)
	if err := b.Resume(e.ctx); err != nil {
		t.Fatal(err)
	}
	b.BatchSize, b.MaxBatchesPerTick = 0, 0
	st = e.tickUntil(b, trash.StageWait)
	if want := c.Now().Add(24 * time.Hour); !st.ArmedAt.Equal(want) {
		t.Fatalf("armed_at = %v, want re-armed at now+24h = %v", st.ArmedAt, want)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE purge_after IS NULL AND deleted_at IS NOT NULL`) != 0 {
		t.Fatal("re-scan must stamp everything")
	}
	// 同一纪元不会再次触发暂停。
	if _, err := b.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = b.Status(e.ctx); st.Stage != trash.StageWait {
		t.Fatalf("stage = %s after resume with a settled epoch", st.Stage)
	}
}

func TestBackfillIsIdempotentAcrossRestartsAndSingleInstance(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	for i := 0; i < 8; i++ {
		e.legacyEvent(e.boxA, e.calA, fmt.Sprintf("i%d", i), c.Now().Add(-70*24*time.Hour))
	}
	// 另一个实例持有单实例锁：本实例空转，也不创建状态。
	hold, err := e.platform.Acquire(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = hold.Exec(e.ctx, `SELECT pg_advisory_lock(hashtext('urmail.trash_backfill'))`); err != nil {
		t.Fatal(err)
	}
	b := e.backfill(c)
	info, err := b.Tick(e.ctx)
	if err != nil || info.Locked {
		t.Fatalf("tick while another instance holds the lock = %+v err=%v", info, err)
	}
	if st, _ := b.Status(e.ctx); st.Started {
		t.Fatal("a non-leader must not create state")
	}
	if _, err = hold.Exec(e.ctx, `SELECT pg_advisory_unlock(hashtext('urmail.trash_backfill'))`); err != nil {
		t.Fatal(err)
	}
	hold.Release()

	// 两个实例同时跑：每行只被打标一次、状态只创建一次。
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bi := e.backfill(c)
			for j := 0; j < 20; j++ {
				if _, terr := bi.Tick(e.ctx); terr != nil {
					t.Error(terr)
					return
				}
			}
		}()
	}
	wg.Wait()
	st, _ := b.Status(e.ctx)
	if st.Stage != trash.StageWait || st.Counts.StampedExpired != 8 {
		t.Fatalf("after concurrent runs: %+v", st)
	}
	if e.auditCount("trash.backfill.started") != 1 {
		t.Fatalf("started audited %d times", e.auditCount("trash.backfill.started"))
	}

	// 重启（全新实例，时钟已走）：沿用 t0 / armed_at，不重复打标。
	c.Advance(time.Hour)
	again := e.backfill(c)
	if _, err = again.Tick(e.ctx); err != nil {
		t.Fatal(err)
	}
	st2, _ := again.Status(e.ctx)
	if !st2.T0.Equal(*st.T0) || !st2.ArmedAt.Equal(*st.ArmedAt) || st2.Counts != st.Counts || st2.Stage != trash.StageWait {
		t.Fatalf("restart changed state: %+v -> %+v", st, st2)
	}
}

// TestBackfillPausesItselfAfterRepeatedFailures：连续失败退避，累计 20 次后自动暂停（ERRORS）。
func TestBackfillPausesItselfAfterRepeatedFailures(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	e.legacyEvent(e.boxA, e.calA, "boom", c.Now().Add(-70*24*time.Hour))
	e.exec(`CREATE FUNCTION public.trash_test_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$`)
	e.exec(`CREATE TRIGGER trash_test_boom BEFORE UPDATE OF purge_after ON mailbox_events FOR EACH ROW WHEN (NEW.trashed_by = 'legacy_expired') EXECUTE FUNCTION public.trash_test_boom()`)

	b := e.backfill(c)
	for i := 1; i <= 25; i++ {
		c.Advance(10 * time.Minute) // 跳过退避窗口
		_, err := b.Tick(e.ctx)
		st, _ := b.Status(e.ctx)
		if st.Stage == trash.StagePaused {
			if i != 20 || st.PauseReason != trash.PauseErrors {
				t.Fatalf("paused at attempt %d with reason %q", i, st.PauseReason)
			}
			if err == nil {
				t.Fatal("the pausing tick must report the failure")
			}
			return
		}
		if err == nil {
			t.Fatalf("attempt %d unexpectedly succeeded", i)
		}
	}
	t.Fatal("never paused after repeated failures")
}

func TestBackfillStatusAggregatesPerTenant(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	e.legacyEvent(e.boxA, e.calA, "v1", c.Now().Add(-4*24*time.Hour))
	e.legacyEvent(e.boxA, e.calA, "v2", c.Now().Add(-8*24*time.Hour))
	e.legacyEvent(e.boxA, e.calA, "h1", c.Now().Add(-60*24*time.Hour))
	e.legacyEvent(e.boxB, e.calB, "h2", c.Now().Add(-61*24*time.Hour))
	e.legacyContact(e.boxB, e.bookB, "h3", c.Now().Add(-90*24*time.Hour))
	b := e.backfill(c)
	if st, err := b.Status(e.ctx); err != nil || st.Started || len(st.Tenants) != 0 {
		t.Fatalf("status before start = %+v err=%v", st, err)
	}
	st := e.tickUntil(b, trash.StageWait)
	if len(st.Tenants) != 1 {
		t.Fatalf("tenants = %+v", st.Tenants)
	}
	ts := st.Tenants[0]
	if ts.TenantID != e.tenant || ts.Visible != 2 || ts.ToPurge != 3 || ts.Mailboxes != 2 || ts.EarliestPurge == nil || ts.LatestPurge == nil || ts.LatestPurge.Before(*ts.EarliestPurge) {
		t.Fatalf("tenant aggregate = %+v", ts)
	}
}
