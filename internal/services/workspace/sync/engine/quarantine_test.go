package engine

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// ---- M5 引擎遗留修复 #1：条目级错误不得拖住 initial_sync（隔离记录 + 问题清单）----

func oversizeICS(uid string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261201T000000Z\r\nDTSTART:20261215T100000Z\r\n" +
		"DTEND:20261215T110000Z\r\nSUMMARY:Huge\r\nDESCRIPTION:" + strings.Repeat("x", MaxItemBytes+4096) + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

func (v *testEnv) failedIssues() []Issue {
	v.t.Helper()
	out, _, err := v.e.Issues(v.ctx, v.owner, "failed", v.linkID, "", 100)
	if err != nil {
		v.t.Fatal(err)
	}
	return out
}

func quarantineIssues(is []Issue) map[string]int {
	out := map[string]int{}
	for _, i := range is {
		if strings.HasPrefix(i.ID, "q") {
			out[i.Reason]++
		}
	}
	return out
}

func (v *testEnv) quarantineRows() int {
	v.t.Helper()
	var n int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id<0 AND item_state='readonly_item'`, v.linkID).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	return n
}

// 初始同步遇到「无法解析 / 超限 / 被锁」的条目：整体不 partial，链路进入 active，问题清单可见，其余条目照常同步；
// 之后不再重复取回；上游删掉坏条目 → 记录被清理且不触发任何本地删除。
func TestInitialSyncQuarantinesBadItemsAndReachesActive(t *testing.T) {
	for _, inline := range []bool{false, true} {
		t.Run(fmt.Sprintf("inline=%v", inline), func(t *testing.T) {
			v := newEnv(t, envOpts{noWritable: true, fixture: []davfixture.Option{davfixture.WithProviderInlineContent(inline)}})
			v.fx.RawFaults(true) // 畸形 / 超大条目原样交给引擎（引擎自己的防御）
			v.seedRemote("good1.ics", v.ics("uid-g1", "Good One"))
			v.seedRemote("good2.ics", v.ics("uid-g2", "Good Two"))
			v.seedRemote("broken.ics", []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\n"))
			v.seedRemote("huge.ics", oversizeICS("uid-huge"))
			v.seedRemote("locked.ics", v.ics("uid-locked", "Locked One"))
			v.patch.mu.Lock()
			v.patch.classByID["uid-locked"] = synctypes.Classification{Class: "personal", LockReason: "UNPATCHABLE"}
			v.patch.mu.Unlock()
			bad := map[string][]byte{"broken.ics": nil, "huge.ics": nil}
			// TF 语料里的全部不可解析样本一并进来。
			for _, s := range davfixture.MustCorpus("calendar") {
				if !s.Parseable {
					v.fx.Seed("calendar", s.Item())
					bad[s.File] = s.Raw
				}
			}
			v.enableWritable()
			res := v.runOK()
			if res.Counts["quarantined"] != len(bad) || res.Counts["item_errors"] < len(bad) {
				t.Fatalf("counts %v, want %d quarantined", res.Counts, len(bad))
			}
			if st, why := v.linkState(); st != StateActive {
				t.Fatalf("坏条目不得拖住 initial_sync: %s/%s", st, why)
			}
			live := v.liveSummaries()
			if live["Good One"] != 1 || live["Good Two"] != 1 || live["Locked One"] != 1 {
				t.Fatalf("其余条目应照常同步: %v", live)
			}
			var lockedState string
			_ = v.pool.QueryRow(v.ctx, `SELECT item_state FROM workspace.dav_source_items WHERE source_id=$1 AND upstream_path='locked.ics'`, v.linkID).Scan(&lockedState)
			if lockedState != ItemReadonly {
				t.Fatalf("被锁条目应为只读: %q", lockedState)
			}
			// 问题清单：每个坏条目一条 failed 问题，原因码为稳定码。
			q := quarantineIssues(v.failedIssues())
			if q[itemCodeTooLarge] != 1 || q[itemCodeUnparseable] != len(bad)-1 || v.quarantineRows() != len(bad) {
				t.Fatalf("issues %v rows=%d", q, v.quarantineRows())
			}
			views, _ := v.e.SyncViews(v.ctx, v.owner, []int64{v.linkID})
			if views[v.linkID].Counts.Failed != len(bad) {
				t.Fatalf("counts.failed = %d, want %d", views[v.linkID].Counts.Failed, len(bad))
			}
			// 之后的运行：状态稳定、不重复记账、非 inline 时不再取回坏条目。
			fetches := len(v.calls("fetch"))
			res = v.runOK()
			if res.Counts["quarantined"] != 0 {
				t.Fatalf("重复记账: %v", res.Counts)
			}
			if !inline && len(v.calls("fetch")) != fetches {
				t.Fatalf("未变化的坏条目不应被重复取回: %d → %d", fetches, len(v.calls("fetch")))
			}
			if st, _ := v.linkState(); st != StateActive || v.quarantineRows() != len(bad) {
				t.Fatalf("state=%s rows=%d", st, v.quarantineRows())
			}
			// 上游字节原样（隔离不改写上游）。
			for k, raw := range bad {
				if raw == nil {
					continue
				}
				got, ok := v.remoteItems()[k]
				if !ok || !bytes.Equal(got.Raw, raw) {
					t.Fatalf("%s 上游字节被改动", k)
				}
			}
			// 删除安全：上游删掉坏条目 → 隔离记录清理；绝不删除本地其它条目；批量删除熔断不动作。
			for k := range bad {
				v.remoteDelete(k)
			}
			v.settle(3)
			if v.quarantineRows() != 0 || len(quarantineIssues(v.failedIssues())) != 0 {
				t.Fatalf("上游删除后隔离记录应清除: rows=%d", v.quarantineRows())
			}
			live = v.liveSummaries()
			if live["Good One"] != 1 || live["Good Two"] != 1 || live["Locked One"] != 1 {
				t.Fatalf("本地条目不得被误删: %v", live)
			}
			if st, _ := v.linkState(); st != StateActive {
				t.Fatalf("state=%s", st)
			}
			// 健康条目的编辑仍能回写。
			good, _ := v.findLocal("Good One")
			v.memberEdit(good.ID, "Good One v2")
			v.settle(2)
			if !v.remoteSummaries()["Good One v2"] {
				t.Fatalf("健康条目回写丢失: %v", v.remoteSummaries())
			}
		})
	}
}

// 问题清单上的动作：忽略 → 不再显示（下次运行也不回来）；重试 → 清记录并立刻全量再取（仍坏则重新出现）；
// 上游修好后 → 条目被正常导入、问题消失。
func TestQuarantinedItemActionsAndRepair(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("good.ics", v.ics("uid-good", "Good"))
	v.seedRemote("bad.ics", []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\n"))
	v.runOK()
	issues := v.failedIssues()
	if len(issues) != 1 || !strings.HasPrefix(issues[0].ID, "q") || issues[0].Reason != itemCodeUnparseable {
		t.Fatalf("issues %+v", issues)
	}
	id := issues[0].ID
	// 重试：记录被清除，下一轮重新观测并重新隔离。
	if err := v.e.IssueAction(v.ctx, v.owner, id, "retry"); err != nil {
		t.Fatal(err)
	}
	if v.quarantineRows() != 0 {
		t.Fatal("retry 应清除记录")
	}
	v.runOK()
	issues = v.failedIssues()
	if len(issues) != 1 {
		t.Fatalf("仍无法解析时应重新出现: %+v", issues)
	}
	// 忽略：不再显示，后续运行也不回来。
	if err := v.e.IssueAction(v.ctx, v.owner, issues[0].ID, "dismiss"); err != nil {
		t.Fatal(err)
	}
	v.settle(2)
	if got := v.failedIssues(); len(got) != 0 {
		t.Fatalf("忽略后不应再显示: %+v", got)
	}
	if err := v.e.IssueAction(v.ctx, v.owner, "q999999", "retry"); err == nil {
		t.Fatal("不存在的问题应报错")
	}
	// 其他邮箱不能操作。
	other := synctypes.Owner{TenantID: 1, MailboxID: 2}
	if err := v.e.IssueAction(v.ctx, other, issues[0].ID, "retry"); err == nil {
		t.Fatal("跨邮箱操作应被拒绝")
	}
	// 上游修好：导入为本地条目，隔离记录被取代。
	v.fx.MutateAsOtherClient("calendar", "bad.ics", func([]byte) []byte { return v.ics("uid-fixed", "Fixed Now") })
	v.settle(2)
	if v.liveSummaries()["Fixed Now"] != 1 || v.quarantineRows() != 0 {
		t.Fatalf("修复后应导入: live=%v rows=%d", v.liveSummaries(), v.quarantineRows())
	}
	if got := v.failedIssues(); len(got) != 0 {
		t.Fatalf("issues %+v", got)
	}
}

// 单条写入失败（本地落地出错）：条目被隔离（APPLY_FAILED），其余条目与链路不受影响；
// 首次出现会安排一次全量对账重试，之后不再反复重试；故障排除后「重试」即可导入。
func TestApplyFailureIsQuarantinedWithBoundedRetry(t *testing.T) {
	v := newEnv(t, envOpts{noWritable: true})
	if _, err := v.pool.Exec(v.ctx, `CREATE FUNCTION public.poison_item() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.summary = 'POISON' THEN RAISE EXCEPTION 'poisoned'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER poison_item BEFORE INSERT ON public.mailbox_events FOR EACH ROW EXECUTE FUNCTION public.poison_item()`); err != nil {
		t.Skipf("无法安装测试触发器: %v", err)
	}
	v.seedRemote("ok.ics", v.ics("uid-ok", "Fine"))
	v.seedRemote("poison.ics", v.ics("uid-poison", "POISON"))
	v.enableWritable()
	res := v.runOK()
	if res.Counts["quarantined"] != 1 {
		t.Fatalf("counts %v", res.Counts)
	}
	if st, _ := v.linkState(); st != StateActive || v.liveSummaries()["Fine"] != 1 || v.liveSummaries()["POISON"] != 0 {
		t.Fatalf("state=%s live=%v", st, v.liveSummaries())
	}
	if q := quarantineIssues(v.failedIssues()); q[itemCodeApplyFailed] != 1 {
		t.Fatalf("issues %v", q)
	}
	// 一次性的全量重试：第二轮仍失败 → 保持隔离，不再安排重试；第三轮起稳定。
	if res = v.runOK(); res.Counts["quarantined"] != 0 {
		t.Fatalf("第二轮 counts %v", res.Counts)
	}
	for range 3 {
		v.runOK()
	}
	var forced bool
	if err := v.pool.QueryRow(v.ctx, `SELECT coalesce((stats->>'force_full')::boolean,false) FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&forced); err != nil {
		t.Fatal(err)
	}
	if forced || v.quarantineRows() != 1 {
		t.Fatalf("不应无限重试: force_full=%v rows=%d", forced, v.quarantineRows())
	}
	// 故障排除 → 重试 → 导入。
	if _, err := v.pool.Exec(v.ctx, `DROP TRIGGER poison_item ON public.mailbox_events`); err != nil {
		t.Fatal(err)
	}
	issues := v.failedIssues()
	if len(issues) != 1 {
		t.Fatalf("issues %+v", issues)
	}
	if err := v.e.IssueAction(v.ctx, v.owner, issues[0].ID, "retry"); err != nil {
		t.Fatal(err)
	}
	v.settle(2)
	if v.liveSummaries()["POISON"] != 1 || v.quarantineRows() != 0 {
		t.Fatalf("重试后应导入: live=%v rows=%d", v.liveSummaries(), v.quarantineRows())
	}
}

// 列表级失败仍然 partial：不做删除推断（与隔离条目互不干扰）。
func TestListLevelFailureStillSuppressesDeleteInferenceWithQuarantine(t *testing.T) {
	v := newEnv(t, envOpts{noWritable: true})
	v.seedRemote("g1.ics", v.ics("uid-1", "One"))
	v.seedRemote("g2.ics", v.ics("uid-2", "Two"))
	v.seedRemote("bad.ics", []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\n"))
	v.fx.RawFaults(true)
	v.enableWritable()
	v.runOK()
	if v.quarantineRows() != 1 {
		t.Fatalf("rows=%d", v.quarantineRows())
	}
	v.fx.Fault().DropItems(2, davfixture.On("changes"), davfixture.Times(2))
	v.settle(3)
	if got := v.liveSummaries(); got["One"] != 1 || got["Two"] != 1 {
		t.Fatalf("列表被截断不得推断删除: %v", got)
	}
}
