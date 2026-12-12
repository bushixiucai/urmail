package engine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

func TestSyncViewAndPatch(t *testing.T) {
	v := newEnv(t, envOpts{noWritable: true})
	views, err := v.e.SyncViews(v.ctx, v.owner, []int64{v.linkID})
	if err != nil {
		t.Fatal(err)
	}
	sv := views[v.linkID]
	if sv.Direction != "pull" || sv.State != StateActive || sv.Topology != "dedicated" || sv.WritableBlockedReason != "CONSENT" && sv.WritableBlockedReason != "" {
		t.Fatalf("unexpected view %+v", sv)
	}
	dir := "both"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &dir}); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("enabling without consent: %v", err)
	}
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &dir, Consent: "v1:abc"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := v.linkState(); st != StateInitialSync {
		t.Fatalf("state=%s", st)
	}
	policy := "remote_wins"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{ConflictPolicy: &policy}); err != nil {
		t.Fatal(err)
	}
	bad := "nonsense"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{DeletePolicy: &bad}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("bad enum: %v", err)
	}
	pull := "pull"
	if err := v.e.PatchSync(v.ctx, v.owner, v.linkID, PatchSyncParams{Direction: &pull}); err != nil {
		t.Fatal(err)
	}
	views, _ = v.e.SyncViews(v.ctx, v.owner, []int64{v.linkID})
	if views[v.linkID].Direction != "pull" || views[v.linkID].ConflictPolicy != "remote_wins" {
		t.Fatalf("after disable: %+v", views[v.linkID])
	}
	// 其他邮箱看不到该来源。
	other := synctypes.Owner{TenantID: 1, MailboxID: 2}
	if m, _ := v.e.SyncViews(v.ctx, other, []int64{v.linkID}); len(m) != 0 {
		t.Fatal("cross-mailbox view must be empty")
	}
}

func TestIssuesAndActions(t *testing.T) {
	v := newEnv(t, envOpts{})
	// 一个失败项（dead）与一个冲突（lww_lost_local）。
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Edit One")
	v.remoteEdit("a.ics", "Remote One")
	v.setLink(`conflict_policy='remote_wins'`)
	v.settle(3)
	issues, _, err := v.e.Issues(v.ctx, v.owner, "conflict", 0, "", 10)
	if err != nil || len(issues) != 1 || issues[0].Reason != "lww_lost_local" || issues[0].Title != "Remote One" && issues[0].Title == "" {
		t.Fatalf("conflict issues: %+v err=%v", issues, err)
	}
	// 恢复败方版本 = 一次新的本地编辑，随后推送到上游。
	if err := v.e.IssueAction(v.ctx, v.owner, issues[0].ID, "restore"); err != nil {
		t.Fatal(err)
	}
	v.settle(3)
	if !v.remoteSummaries()["Edit One"] {
		t.Fatalf("restored version must be pushed: %v", v.remoteSummaries())
	}
	if rest, _, _ := v.e.Issues(v.ctx, v.owner, "conflict", 0, "", 10); len(rest) != 0 {
		t.Fatalf("restored conflict must be resolved: %+v", rest)
	}
	// 被拒绝的推送 → failed，retry 重新排队。
	v.patch.mu.Lock()
	v.patch.unpatch["Cannot Patch"] = true
	v.patch.mu.Unlock()
	cur, _ := v.findLocal("Edit One")
	v.memberEdit(cur.ID, "Cannot Patch")
	v.settle(2)
	failed, _, err := v.e.Issues(v.ctx, v.owner, "failed", v.linkID, "", 10)
	if err != nil || len(failed) != 1 {
		t.Fatalf("failed issues: %+v err=%v", failed, err)
	}
	v.patch.mu.Lock()
	delete(v.patch.unpatch, "Cannot Patch")
	v.patch.mu.Unlock()
	if err := v.e.IssueAction(v.ctx, v.owner, failed[0].ID, "retry"); err != nil {
		t.Fatal(err)
	}
	v.settle(3)
	if !v.remoteSummaries()["Cannot Patch"] {
		t.Fatalf("retried item must be pushed: %v", v.remoteSummaries())
	}
	// 他人的问题不可见 / 不可操作。
	if err := v.e.IssueAction(v.ctx, synctypes.Owner{TenantID: 1, MailboxID: 2}, failed[0].ID, "discard"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-mailbox action: %v", err)
	}
}

func TestAdminPolicyAndSuspend(t *testing.T) {
	v := newEnv(t, envOpts{})
	if err := v.e.SavePolicy(v.ctx, 1, 0, map[string]any{"mass_delete_floor": float64(5), "delete_grace_seconds": float64(30)}); err != nil {
		t.Fatal(err)
	}
	pol, _ := v.e.Policy(v.ctx, 1)
	if pol.MassDeleteFloor != 5 || pol.DeleteGraceSeconds != 30 || !pol.WritableEnabled {
		t.Fatalf("policy %+v", pol)
	}
	if err := v.e.SavePolicy(v.ctx, 1, 0, map[string]any{"mass_delete_floor": float64(100000)}); !errors.Is(err, ErrPolicyBounds) {
		t.Fatalf("bounds: %v", err)
	}
	if err := v.e.SavePolicy(v.ctx, 1, 0, map[string]any{"tenant_id": float64(2)}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unknown column: %v", err)
	}
	links, err := v.e.AdminLinks(v.ctx, 1)
	if err != nil || len(links) != 1 || links[0].Direction != "both" {
		t.Fatalf("links %+v err=%v", links, err)
	}
	id := v.memberCreate("Pending")
	_ = id
	if err := v.e.AdminSuspend(v.ctx, 1, v.linkID); err != nil {
		t.Fatal(err)
	}
	if st, reason := v.linkState(); st != StateSuspended || reason != ReasonAdminPause {
		t.Fatalf("%s/%s", st, reason)
	}
	if !slices.Contains(v.conflictReasons(), "orphaned_local_edit") || v.outboxCount("") != 0 {
		t.Fatal("suspension must preserve unsynced edits")
	}
	// ADMIN_PAUSE 不属于授权类原因：不会被自动续跑。
	v.e.resumeSuspended(v.ctx)
	if st, _ := v.linkState(); st != StateSuspended {
		t.Fatalf("admin suspension must not auto-resume, state=%s", st)
	}
}

func TestCtlStatusPauseResumeAndDisable(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.memberCreate("Ctl One")
	st, err := v.e.CtlStatus(v.ctx)
	if err != nil || st.LinksByDirection["both"] != 1 || st.OutboxByStatus == nil {
		t.Fatalf("status %+v err=%v", st, err)
	}

	// 范围非法
	if _, err := v.e.CtlPause(v.ctx, CtlScope{}, true, ""); !errors.Is(err, ErrCtlScope) {
		t.Fatalf("empty scope: %v", err)
	}
	if _, err := v.e.CtlPause(v.ctx, CtlScope{Plugin: "a%b"}, true, ""); !errors.Is(err, ErrCtlScope) {
		t.Fatalf("bad plugin scope: %v", err)
	}

	// 全实例暂停 / 恢复
	n, err := v.e.CtlPause(v.ctx, CtlScope{All: true}, true, "maintenance")
	if err != nil || n != 1 {
		t.Fatalf("pause all n=%d err=%v", n, err)
	}
	if s, reason := v.linkState(); s != StatePaused || reason != ReasonAdminPause {
		t.Fatalf("after pause %s/%s", s, reason)
	}
	if n, _ := v.e.CtlPause(v.ctx, CtlScope{All: true}, true, ""); n != 0 {
		t.Fatalf("second pause must be a no-op, n=%d", n)
	}
	if n, err := v.e.CtlPause(v.ctx, CtlScope{All: true}, false, ""); err != nil || n != 1 {
		t.Fatalf("resume all n=%d err=%v", n, err)
	}
	if s, _ := v.linkState(); s != StateActive {
		t.Fatalf("after resume %s", s)
	}

	// 调度锁：不改变链路状态
	if n, err := v.e.CtlPause(v.ctx, CtlScope{Scheduling: true}, true, ""); err != nil || n != 1 {
		t.Fatalf("scheduling lock n=%d err=%v", n, err)
	}
	var lock string
	if err := v.pool.QueryRow(v.ctx, `SELECT sched_lock FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&lock); err != nil || lock != "ADMIN" {
		t.Fatalf("sched_lock=%q err=%v", lock, err)
	}
	if s, _ := v.linkState(); s != StateActive {
		t.Fatalf("scheduling lock must not stop sync, state=%s", s)
	}
	if n, err := v.e.CtlPause(v.ctx, CtlScope{Scheduling: true}, false, ""); err != nil || n != 1 {
		t.Fatalf("scheduling unlock n=%d err=%v", n, err)
	}

	// 回滚准备：导出到私有目录并切回只读
	dir := filepath.Join(t.TempDir(), "export")
	n, err = v.e.CtlDisableWritable(v.ctx, dir)
	if err != nil || n != 1 {
		t.Fatalf("disable n=%d err=%v", n, err)
	}
	var dir0 string
	if err := v.pool.QueryRow(v.ctx, `SELECT direction FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&dir0); err != nil || dir0 != "pull" {
		t.Fatalf("direction=%q err=%v", dir0, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "sync_outbox.jsonl"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("export file: %v %v", fi, err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("export dir mode %v", di.Mode().Perm())
	}
}
