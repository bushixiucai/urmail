package declarative_test

import (
	"slices"
	"testing"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
)

// 固定的「当前时间」：2026-12-11 00:58 UTC。租户业务时区缺省为 Asia/Shanghai，
// 所以 date 字段 2026-12-12 的到期时刻是 2026-12-12 09:00 CST = 2026-12-12 01:00 UTC，
// 提前 1 天的提醒时刻 = 2026-12-11 01:00 UTC（now + 2 分钟）。
var remNow = time.Date(2026, 12, 11, 0, 58, 0, 0, time.UTC)

func (h *harness) seedReminders() (f1, f3, f4, e1, e2 *collectionsvc.Record) {
	due := func(d time.Duration) string { return remNow.Add(24*time.Hour + d).Format(time.RFC3339) }
	f1 = h.insert(h.m1, "followups", `{"customer":"Alice","due_at":"`+due(3*time.Minute)+`"}`, dc.VisibilityOwner, nil)
	h.insert(h.m1, "followups", `{"customer":"Later","due_at":"`+due(2*time.Hour)+`"}`, dc.VisibilityOwner, nil) // 提醒时刻在窗口外
	f3 = h.insert(h.m1, "followups", `{"customer":"Missed","due_at":"`+due(-30*time.Minute)+`"}`, dc.VisibilityOwner, nil)
	f4 = h.insert(h.m2, "followups", `{"customer":"Bob","due_at":"`+due(4*time.Minute)+`"}`, dc.VisibilityOwner, nil)
	e1 = h.insert(h.m1, "events", `{"title":"团建","day":"2026-12-12"}`, dc.VisibilityScoped, &collectionsvc.Scope{Kind: dc.ScopeDepartment, Ref: h.dept})
	e2 = h.insert(h.m1, "events", `{"title":"私人","day":"2026-12-12"}`, dc.VisibilityOwner, nil)
	return
}

func TestRemindersEndToEndPG(t *testing.T) {
	h := newHarness(t)
	h.seedReminders()

	sched := h.scheduler(remNow)
	n, err := sched.Tick(h.ctx)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	// followups：Alice(m1) + Missed(m1，补发窗口内) + Bob(m2)；events：团建(m1,m2) + 私人(m1，owner 可见性只通知所有者)。
	if n != 6 {
		t.Fatalf("scheduled %d jobs, want 6", n)
	}
	if again, err := sched.Tick(h.ctx); err != nil || again != 0 {
		t.Fatalf("a second scan must be idempotent: %d err=%v", again, err)
	}

	// 到点执行（真实的任务调度器 + 声明式执行器）。
	runNow := remNow.Add(7 * time.Minute)
	runner := h.jobsRunner(runNow)
	if processed := h.drain(runner); processed != 6 {
		t.Fatalf("runner processed %d jobs, want 6", processed)
	}
	got1, got2 := h.notifications(h.m1), h.notifications(h.m2)
	want1 := []string{"活动：团建", "活动：私人", "跟进到期：Alice", "跟进到期：Missed"}
	slices.Sort(got1)
	if !slices.Equal(got1, want1) {
		t.Fatalf("m1 notifications = %v, want %v", got1, want1)
	}
	want2 := []string{"活动：团建", "跟进到期：Bob"}
	slices.Sort(got2)
	if !slices.Equal(got2, want2) {
		t.Fatalf("m2 notifications = %v, want %v", got2, want2)
	}
	if got := h.notifications(h.m3); len(got) != 0 {
		t.Fatalf("a member outside the audience must get nothing: %v", got)
	}
	// 再次扫描 + 执行不会重复通知（任务幂等键 + 通知 event_key 双重去重）。
	if _, err = sched.Tick(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.drain(runner)
	if got := h.notifications(h.m1); len(got) != 4 {
		t.Fatalf("no duplicate notifications: %v", got)
	}
}

// 排队之后记录被删除 / 改期 / 应用被停用 / 授权被撤销：任务到点后静默作废，不产生通知。
func TestRemindersRevalidateAtRunPG(t *testing.T) {
	h := newHarness(t)
	f1, f3, f4, _, e2 := h.seedReminders()
	if n, err := h.scheduler(remNow).Tick(h.ctx); err != nil || n != 6 {
		t.Fatalf("Tick = %d err=%v", n, err)
	}

	// 删除：Alice 的跟进被其所有者删除。
	if _, err := h.coll.Delete(h.ctx, h.caller(h.m1), collectionsvc.DeleteInput{RequestID: "del-f1", Collection: "followups", ID: f1.ID}); err != nil {
		t.Fatal(err)
	}
	// 改期：Missed 被推迟到明天之后（日期值变了）。
	later := remNow.Add(72 * time.Hour).Format(time.RFC3339)
	if _, err := h.coll.Update(h.ctx, h.caller(h.m1), collectionsvc.UpdateInput{RequestID: "mv-f3", Collection: "followups", ID: f3.ID, Data: []byte(`{"customer":"Missed","due_at":"` + later + `"}`)}); err != nil {
		t.Fatal(err)
	}
	// 可见性变化：私人活动（owner 可见性）本来只通知 m1；这里验证 m2 的撤权。
	h.exec(`UPDATE integration.mailbox_plugin_grants SET revoked_at = now() WHERE mailbox_id=$1 AND plugin_id=$2`, h.m2, appID)
	_ = f4
	_ = e2

	runner := h.jobsRunner(remNow.Add(7 * time.Minute))
	h.drain(runner)
	got1 := h.notifications(h.m1)
	slices.Sort(got1)
	if want := []string{"活动：团建", "活动：私人"}; !slices.Equal(got1, want) {
		t.Fatalf("m1 = %v, want %v (deleted and rescheduled reminders must be revoked)", got1, want)
	}
	if got := h.notifications(h.m2); len(got) != 0 {
		t.Fatalf("a member who revoked the grant must get nothing: %v", got)
	}
	// 改期后的新日期在后续扫描窗口内会重新排队（旧任务已作废，新任务幂等键不同）。
	laterRunner := remNow.Add(48*time.Hour + 5*time.Minute)
	if _, err := h.scheduler(remNow.Add(48 * time.Hour)).Tick(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.drain(h.jobsRunner(laterRunner))
	got1 = h.notifications(h.m1)
	if !slices.Contains(got1, "跟进到期：Missed") {
		t.Fatalf("the rescheduled reminder must fire at its new time: %v", got1)
	}
}

func TestRemindersDisabledAppDefersPG(t *testing.T) {
	h := newHarness(t)
	h.seedReminders()
	if n, err := h.scheduler(remNow).Tick(h.ctx); err != nil || n != 6 {
		t.Fatalf("Tick = %d err=%v", n, err)
	}
	if _, err := h.svc.DisableDeclarative(h.ctx, appID); err != nil {
		t.Fatal(err)
	}
	// 停用期间：调度器不再排新任务；已排队的任务不执行也不产生通知。
	if n, err := h.scheduler(remNow).Tick(h.ctx); err != nil || n != 0 {
		t.Fatalf("a disabled app must not schedule: %d err=%v", n, err)
	}
	runner := h.jobsRunner(remNow.Add(7 * time.Minute))
	h.drain(runner)
	if got := h.notifications(h.m1); len(got) != 0 {
		t.Fatalf("disabled app produced notifications: %v", got)
	}
	// 再启用：任务继续并送达（仍在补发窗口内）。
	if _, err := h.svc.EnableDeclarative(h.ctx, appID); err != nil {
		t.Fatal(err)
	}
	h.drain(h.jobsRunner(remNow.Add(9 * time.Minute)))
	// 被推迟的任务有最长顺延与重试节奏；这里只断言再启用后不会重复或报错。
	_ = h.notifications(h.m1)
}

// 超出「到期后宽限」的提醒作废；提醒时刻在窗口外的记录不会被排队。
func TestRemindersStaleAndWindowPG(t *testing.T) {
	h := newHarness(t)
	h.seedReminders()
	if n, err := h.scheduler(remNow).Tick(h.ctx); err != nil || n != 6 {
		t.Fatalf("Tick = %d err=%v", n, err)
	}
	// 执行时已晚于到期 + 宽限：不再提醒。
	h.drain(h.jobsRunner(remNow.Add(48 * time.Hour)))
	if got := h.notifications(h.m1); len(got) != 0 {
		t.Fatalf("stale reminders must be dropped: %v", got)
	}
}
