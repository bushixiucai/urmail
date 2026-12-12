package collections_test

import (
	"encoding/json"
	"fmt"
	"sort"
	"testing"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
)

var baseDue = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// seed 写入 30 条 app 可见记录：status 轮转、amount = i*10、code = cNN，偶数 i 才有 due。
func seed(h *harness) {
	h.mustDeclare(appA, 1, nil)
	statuses := []string{"open", "done", "later"}
	for i := 0; i < 30; i++ {
		doc := map[string]any{"title": fmt.Sprintf("任务-%02d", i), "status": statuses[i%3], "amount": i * 10, "code": fmt.Sprintf("c%02d", i)}
		if i%2 == 0 {
			doc["due"] = baseDue.Add(time.Duration(i) * time.Hour).Format(time.RFC3339)
		}
		raw, _ := json.Marshal(doc)
		h.mustInsert(appA, h.m1, fmt.Sprintf("seed-%d", i), string(raw), dc.VisibilityApp, nil)
	}
}

func codes(t *testing.T, recs []collections.Record) []string {
	t.Helper()
	out := make([]string, len(recs))
	for i, r := range recs {
		var d map[string]any
		if err := json.Unmarshal(r.Data, &d); err != nil {
			t.Fatal(err)
		}
		out[i], _ = d["code"].(string)
	}
	return out
}

func pageAll(t *testing.T, h *harness, spec dc.QuerySpec) []collections.Record {
	t.Helper()
	var all []collections.Record
	for pages := 0; pages < 100; pages++ {
		res, err := h.svc.Query(h.ctx, h.caller(appA, h.m2), "tasks", spec)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		all = append(all, res.Records...)
		if res.NextCursor == "" {
			return all
		}
		spec.Cursor = res.NextCursor
	}
	t.Fatal("pagination did not terminate")
	return nil
}

func TestQueryFilters(t *testing.T) {
	h := newHarness(t)
	seed(h)
	c := h.caller(appA, h.m2)
	count := func(f ...dc.FilterSpec) int64 {
		t.Helper()
		n, err := h.svc.Count(h.ctx, c, "tasks", f)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	if n := count(dc.FilterSpec{Field: "status", Op: dc.OpEq, Value: raw(`"open"`)}); n != 10 {
		t.Fatalf("eq: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "status", Op: dc.OpIn, Values: []json.RawMessage{raw(`"open"`), raw(`"done"`)}}); n != 20 {
		t.Fatalf("in: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "amount", Op: dc.OpRange, Gte: raw(`100`), Lt: raw(`200`)}); n != 10 {
		t.Fatalf("range: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "amount", Op: dc.OpIn, Values: []json.RawMessage{raw(`10`), raw(`20.0`), raw(`999`)}}); n != 2 {
		t.Fatalf("numeric in: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "code", Op: dc.OpPrefix, Value: raw(`"c1"`)}); n != 10 {
		t.Fatalf("prefix: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "code", Op: dc.OpContains, Value: raw(`"5"`)}); n != 3 {
		t.Fatalf("contains: %d", n)
	}
	// LIKE 通配符按字面匹配。
	if n := count(dc.FilterSpec{Field: "code", Op: dc.OpPrefix, Value: raw(`"c%"`)}); n != 0 {
		t.Fatalf("wildcard prefix: %d", n)
	}
	if n := count(dc.FilterSpec{Field: "due", Op: dc.OpRange, Gte: raw(`"2026-01-01T10:00:00Z"`), Lte: raw(`"2026-01-01T20:00:00Z"`)}); n != 6 {
		t.Fatalf("time range: %d", n)
	}
	// 组合过滤 + 系统字段。
	if n := count(dc.FilterSpec{Field: "status", Op: dc.OpEq, Value: raw(`"done"`)}, dc.FilterSpec{Field: "amount", Op: dc.OpRange, Gt: raw(`100`)}, dc.FilterSpec{Field: dc.FieldVisibility, Op: dc.OpEq, Value: raw(`"app"`)}); n != 6 {
		t.Fatalf("combined: %d", n)
	}
	if n := count(dc.FilterSpec{Field: dc.FieldOwner, Op: dc.OpEq, Value: raw(fmt.Sprint(h.m1))}); n != 30 {
		t.Fatalf("owner filter: %d", n)
	}
	if n := count(dc.FilterSpec{Field: dc.FieldCreatedAt, Op: dc.OpRange, Gt: raw(`"2999-01-01T00:00:00Z"`)}); n != 0 {
		t.Fatalf("created_at range: %d", n)
	}
	// 数据库侧的类型错误被领域层提前拒绝。
	_, err := h.svc.Count(h.ctx, c, "tasks", []dc.FilterSpec{{Field: "amount", Op: dc.OpEq, Value: raw(`"x"`)}})
	expectCode(t, err, dc.CodeInvalidQuery)
}

func TestQuerySortAndCursorPagination(t *testing.T) {
	h := newHarness(t)
	seed(h)

	// amount 降序，每页 7 条。
	got := codes(t, pageAll(t, h, dc.QuerySpec{Sort: []dc.SortSpec{{Field: "amount", Dir: "desc"}}, Limit: 7}))
	if len(got) != 30 || got[0] != "c29" || got[29] != "c00" {
		t.Fatalf("amount desc: %v", got)
	}
	// due 升序：只含有 due 的 15 条，且严格按时间。
	got = codes(t, pageAll(t, h, dc.QuerySpec{Sort: []dc.SortSpec{{Field: "due", Dir: "asc"}}, Limit: 4}))
	if len(got) != 15 || got[0] != "c00" || got[14] != "c28" {
		t.Fatalf("due asc: %v", got)
	}
	// 双排序键且方向不同：status 升序、amount 降序。
	recs := pageAll(t, h, dc.QuerySpec{Sort: []dc.SortSpec{{Field: "status", Dir: "asc"}, {Field: "amount", Dir: "desc"}}, Limit: 6})
	if len(recs) != 30 {
		t.Fatalf("two keys: %d records", len(recs))
	}
	type row struct {
		status string
		amount float64
	}
	rows := make([]row, 0, len(recs))
	seen := map[string]bool{}
	for _, r := range recs {
		if seen[r.ID] {
			t.Fatalf("duplicate record across pages: %s", r.ID)
		}
		seen[r.ID] = true
		var d map[string]any
		_ = json.Unmarshal(r.Data, &d)
		rows = append(rows, row{d["status"].(string), d["amount"].(float64)})
	}
	if !sort.SliceIsSorted(rows, func(i, j int) bool {
		if rows[i].status != rows[j].status {
			return rows[i].status < rows[j].status
		}
		return rows[i].amount > rows[j].amount
	}) {
		t.Fatalf("not sorted: %v", rows)
	}
	// 默认排序：更新时间倒序；翻页完整且无重复。
	all := pageAll(t, h, dc.QuerySpec{Limit: 11})
	if len(all) != 30 {
		t.Fatalf("default sort: %d", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].UpdatedAt.After(all[i-1].UpdatedAt) {
			t.Fatalf("default order is not updated_at desc at %d", i)
		}
	}
	// 恰好一页的结果没有下一页游标。
	res, err := h.svc.Query(h.ctx, h.caller(appA, h.m2), "tasks", dc.QuerySpec{Limit: 30})
	if err != nil || res.NextCursor != "" || len(res.Records) != 30 {
		t.Fatalf("exact page: %v %d %q", err, len(res.Records), res.NextCursor)
	}
	// 游标不能换查询复用，也不能被篡改。
	first, err := h.svc.Query(h.ctx, h.caller(appA, h.m2), "tasks", dc.QuerySpec{Limit: 5})
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first page: %v", err)
	}
	_, err = h.svc.Query(h.ctx, h.caller(appA, h.m2), "tasks", dc.QuerySpec{Limit: 5, Cursor: first.NextCursor, Sort: []dc.SortSpec{{Field: "amount"}}})
	expectCode(t, err, dc.CodeInvalidCursor)
	_, err = h.svc.Query(h.ctx, h.caller(appA, h.m2), "tasks", dc.QuerySpec{Limit: 5, Cursor: first.NextCursor[:len(first.NextCursor)-4]})
	expectCode(t, err, dc.CodeInvalidCursor)
	// 过滤 + 排序 + 翻页组合。
	got = codes(t, pageAll(t, h, dc.QuerySpec{
		Filter: []dc.FilterSpec{{Field: "status", Op: dc.OpEq, Value: json.RawMessage(`"later"`)}},
		Sort:   []dc.SortSpec{{Field: "amount"}}, Limit: 3,
	}))
	if len(got) != 10 || got[0] != "c02" || got[9] != "c29" {
		t.Fatalf("filtered pagination: %v", got)
	}
}

func TestAggregate(t *testing.T) {
	h := newHarness(t)
	seed(h)
	c := h.caller(appA, h.m2)
	res, err := h.svc.Aggregate(h.ctx, c, "tasks", dc.AggregateSpec{
		GroupBy: []string{"status"},
		Aggregates: []dc.AggregateItem{
			{Fn: dc.AggCount},
			{Fn: dc.AggSum, Field: "amount", As: "total"},
			{Fn: dc.AggMin, Field: "amount", As: "lo"},
			{Fn: dc.AggMax, Field: "amount", As: "hi"},
			{Fn: dc.AggAvg, Field: "amount", As: "mean"},
			{Fn: dc.AggMax, Field: "due", As: "last_due"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("groups: %+v", res.Groups)
	}
	want := map[string]struct {
		total int64
		lo    int64
		hi    int64
	}{"open": {1350, 0, 270}, "done": {1450, 10, 280}, "later": {1550, 20, 290}}
	for _, g := range res.Groups {
		w := want[g["status"].(string)]
		num := func(k string) float64 {
			f, _ := g[k].(json.Number).Float64()
			return f
		}
		if g["count"] != int64(10) || int64(num("total")) != w.total || int64(num("lo")) != w.lo || int64(num("hi")) != w.hi || num("mean") != float64(w.total)/10 {
			t.Fatalf("group %v: %+v want %+v", g["status"], g, w)
		}
		if g["last_due"] == nil {
			t.Fatalf("last_due missing: %+v", g)
		}
	}
	// 无分组 + 过滤。
	res, err = h.svc.Aggregate(h.ctx, c, "tasks", dc.AggregateSpec{
		Filter:     []dc.FilterSpec{{Field: "amount", Op: dc.OpRange, Lt: json.RawMessage(`50`)}},
		Aggregates: []dc.AggregateItem{{Fn: dc.AggCount}, {Fn: dc.AggSum, Field: "amount"}},
	})
	if err != nil || len(res.Groups) != 1 || res.Groups[0]["count"] != int64(5) {
		t.Fatalf("filtered aggregate: %v %+v", err, res)
	}
	// 两个分组字段（status × due 有无）。
	res, err = h.svc.Aggregate(h.ctx, c, "tasks", dc.AggregateSpec{GroupBy: []string{"status", "code"}, Filter: []dc.FilterSpec{{Field: "amount", Op: dc.OpRange, Lt: json.RawMessage(`30`)}}, Aggregates: []dc.AggregateItem{{Fn: dc.AggCount}}})
	if err != nil || len(res.Groups) != 3 {
		t.Fatalf("two group fields: %v %+v", err, res)
	}
	// 超过两个分组字段被拒绝。
	_, err = h.svc.Aggregate(h.ctx, c, "tasks", dc.AggregateSpec{GroupBy: []string{"status", "code", "amount"}, Aggregates: []dc.AggregateItem{{Fn: dc.AggCount}}})
	expectCode(t, err, dc.CodeInvalidQuery)
}
