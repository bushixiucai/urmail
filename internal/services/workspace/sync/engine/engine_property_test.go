package engine

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// TestConvergenceProperty 对随机操作序列（两端创建 / 编辑 / 删除与引擎运行的任意交错）验证：
//   - 收敛：安静之后本地存活集合与上游集合一致，且无重复；
//   - 安静期不再产生写入（无回环 / 无复活 / 无乒乓）；
//   - 双方都没有删除过的序列里，绝不出现删除（列表缺项不得推出删除，全量对账同理）。
//
// 夹具：SchedNone + NormalizeRewrite（服务器每次写入都规范化改写资源，专门考验回显抑制与摘要稳定性）。
func TestConvergenceProperty(t *testing.T) {
	n := 1000
	if testing.Short() {
		n = 60
	}
	if s := os.Getenv("URMAIL_PROP_SEQS"); s != "" {
		if x, err := strconv.Atoi(s); err == nil && x > 0 {
			n = x
		}
	}
	cursors := []davfixture.CursorKind{davfixture.SyncToken, davfixture.CTag, davfixture.None}
	opts := func(seed int64) envOpts {
		return envOpts{fixture: []davfixture.Option{
			davfixture.WithSeed(seed),
			davfixture.WithCursor(cursors[int(seed)%len(cursors)]),
			davfixture.WithScheduling(davfixture.SchedNone),
			davfixture.WithNormalizeRewrite(true),
		}}
	}
	v := newEnv(t, opts(0))
	skippedBlocked := 0
	for seq := range n {
		seed := int64(seq)
		if seq > 0 {
			v.reset(opts(seed))
		}
		if blocked := runSequence(t, v, seed); blocked {
			skippedBlocked++
		}
	}
	if skippedBlocked*20 > n {
		t.Fatalf("too many sequences ended in a blocked item (%d / %d)", skippedBlocked, n)
	}
	t.Logf("%d sequences converged (%d skipped because an item was legitimately blocked)", n, skippedBlocked)
}

func runSequence(t *testing.T, v *testEnv, seed int64) (blocked bool) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed*7919 + 13)) //nolint:gosec // 确定性测试序列
	var log []string
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("seed=%d cursor=%d: %s\nops: %s", seed, int(seed)%3, fmt.Sprintf(format, args...), strings.Join(log, " | "))
	}
	step := func(name string) { log = append(log, name) }
	title := 0
	next := func(prefix string) string { title++; return fmt.Sprintf("%s-%d-%d", prefix, seed, title) }
	deletes := false
	run := func() {
		if _, err := v.run(); err != nil && !isBenign(err) {
			fail("run: %v", err)
		}
	}
	liveIDs := func() []int64 {
		var ids []int64
		for _, r := range v.localRows() {
			if !r.Deleted {
				ids = append(ids, r.ID)
			}
		}
		return ids
	}
	remoteKeys := func() []string {
		items := v.fx.Items(string(v.kind))
		ks := make([]string, 0, len(items))
		for _, it := range items {
			ks = append(ks, it.Key)
		}
		sort.Strings(ks)
		return ks
	}

	ops := 5 + rng.Intn(8)
	for range ops {
		d := time.Duration(rng.Intn(20)) * time.Second
		v.clk.advance(d)
		v.fx.AdvanceClock(d)
		switch rng.Intn(9) {
		case 0, 1: // 远端新建
			s := next("R")
			key := fmt.Sprintf("r%d-%d.ics", seed, title)
			v.seedRemote(key, v.ics(fmt.Sprintf("uid-%d-%d", seed, title), s))
			step("remote+" + s)
		case 2: // 远端编辑
			if ks := remoteKeys(); len(ks) > 0 {
				k := ks[rng.Intn(len(ks))]
				s := next("RE")
				v.remoteEdit(k, s)
				step("remote~" + k + "=" + s)
			}
		case 3: // 远端删除
			if ks := remoteKeys(); len(ks) > 0 {
				k := ks[rng.Intn(len(ks))]
				v.remoteDelete(k)
				deletes = true
				step("remote-" + k)
			}
		case 4, 5: // 本地新建
			s := next("L")
			v.memberCreate(s)
			step("local+" + s)
		case 6: // 本地编辑
			if ids := liveIDs(); len(ids) > 0 {
				id := ids[rng.Intn(len(ids))]
				s := next("LE")
				v.memberEdit(id, s)
				step(fmt.Sprintf("local~%d=%s", id, s))
			}
		case 7: // 本地删除
			if ids := liveIDs(); len(ids) > 0 {
				id := ids[rng.Intn(len(ids))]
				v.memberDelete(id)
				deletes = true
				step(fmt.Sprintf("local-%d", id))
			}
		case 8: // 引擎运行
			run()
			step("run")
		}
	}

	// 收敛：运行到安静为止（列表型来源的删除需要两次完整观测，推送还要读回对账）。
	quiet := 0
	for i := 0; i < 12 && quiet < 2; i++ {
		before := v.activity()
		run()
		if v.activity() == before {
			quiet++
		} else {
			quiet = 0
		}
	}
	if st := v.blockedOrHeld(); st != "" {
		return true
	}
	if n := v.outboxCount(""); n != 0 {
		fail("outbox not drained: %d (link state %s) %s items=%s", n, firstOf(v.linkState()), v.dumpOutbox(), v.itemStates())
	}
	local, remote := v.liveSummaries(), v.remoteSummaries()
	for s, c := range local {
		if c != 1 {
			fail("duplicate local rows for %q (%d)", s, c)
		}
		if !remote[s] {
			fail("local-only live item %q (remote has %v)", s, remote)
		}
	}
	for s := range remote {
		if local[s] != 1 {
			fail("remote-only item %q (local has %v)", s, local)
		}
	}
	if len(v.remoteItems()) != len(remote) {
		fail("duplicate upstream resources: %d items for %d titles", len(v.remoteItems()), len(remote))
	}
	if !deletes {
		for _, r := range v.localRows() {
			if r.Deleted {
				fail("a deletion appeared in a sequence without any delete (row %d %q)", r.ID, r.Summary)
			}
		}
		if len(v.calls("delete")) != 0 {
			fail("upstream delete issued in a sequence without any delete")
		}
	}
	// 安静期：再多运行也不得产生任何写入。
	versions := v.localVersions()
	upserts, dels := len(v.calls("upsert")), len(v.calls("delete"))
	for range 2 {
		run()
	}
	if got := v.localVersions(); got != versions {
		fail("quiet runs changed local data: %s -> %s", versions, got)
	}
	if len(v.calls("upsert")) != upserts || len(v.calls("delete")) != dels {
		fail("quiet runs produced upstream writes")
	}
	return false
}

func firstOf(a, _ string) string { return a }

func isBenign(err error) bool { return errors.Is(err, ErrBusy) }

// activity 是一个单调计数：本地行版本之和 + 上游写调用数 + 出站项数 + 映射状态摘要。
func (v *testEnv) activity() string {
	return v.localVersions() + "|" + strconv.Itoa(len(v.calls("upsert"))) + "|" + strconv.Itoa(len(v.calls("delete"))) + "|" + strconv.Itoa(v.outboxCount("")) + "|" + v.itemStates()
}

func (v *testEnv) localVersions() string {
	var b strings.Builder
	for _, r := range v.localRows() {
		fmt.Fprintf(&b, "%d:%d:%v,", r.ID, r.Version, r.Deleted)
	}
	return b.String()
}

func (v *testEnv) itemStates() string {
	rows, err := v.pool.Query(v.ctx, `SELECT item_state, count(*) FROM workspace.dav_source_items WHERE source_id=$1 GROUP BY 1 ORDER BY 1`, v.linkID)
	if err != nil {
		v.t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			v.t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s=%d,", s, n)
	}
	return b.String()
}

// blockedOrHeld 返回非空表示存在被合法封锁 / 保留的条目（乒乓、无法补丁等），此类序列不做收敛断言。
func (v *testEnv) blockedOrHeld() string {
	var n int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.dav_source_items WHERE source_id=$1 AND item_state IN ('blocked','held_sched','readonly_item','held_delete')`, v.linkID).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	if n > 0 {
		return "items"
	}
	return ""
}

func (v *testEnv) dumpOutbox() string {
	rows, err := v.pool.Query(v.ctx, `SELECT local_id,op_hint,status,attempts,hold_reason,last_error_code FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id int64
		var op, st, hr, le string
		var at int
		_ = rows.Scan(&id, &op, &st, &at, &hr, &le)
		fmt.Fprintf(&b, "[%d %s %s a=%d hold=%s err=%s]", id, op, st, at, hr, le)
	}
	return b.String()
}
