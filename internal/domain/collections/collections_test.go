package collections

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const tasksSchema = `{
  "type": "object",
  "required": ["title", "status"],
  "properties": {
    "title":  {"type": "string", "maxLength": 200, "searchable": true},
    "status": {"type": "string", "enum": ["open", "done"]},
    "due":    {"type": "string", "format": "date-time"},
    "amount": {"type": "integer", "minimum": 0, "maximum": 1000000},
    "urgent": {"type": "boolean"},
    "tags":   {"type": "array", "items": {"type": "string"}, "maxItems": 5},
    "owner_email": {"type": "string", "format": "email"},
    "note":   {"type": "string"}
  }
}`

func mustCollection(t *testing.T, schema string, mutate func(*Declaration)) *Collection {
	t.Helper()
	d := Declaration{
		Name: "tasks", SchemaVersion: 1, Schema: json.RawMessage(schema),
		Indexes: []IndexDecl{
			{Name: "by_status_due", Fields: []string{"status", "due"}},
			{Name: "by_amount", Fields: []string{"amount"}},
		},
		Visibility: []Visibility{VisibilityOwner, VisibilityApp},
	}
	if mutate != nil {
		mutate(&d)
	}
	c, err := ParseDeclaration(d)
	if err != nil {
		t.Fatalf("ParseDeclaration: %v", err)
	}
	return c
}

func codeOf(err error) string {
	if e, ok := AsError(err); ok {
		return e.Code
	}
	return ""
}

func TestParseDeclarationDefaultsAndCanonical(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	if c.SoftDeleteDays != DefaultSoftDeleteDays || c.MaxRecords != DefaultMaxRecords || c.MaxBytes != DefaultMaxBytes {
		t.Fatalf("defaults not applied: %+v", c)
	}
	if got := strings.Join(c.IndexedFields, ","); got != "amount,due,status" {
		t.Fatalf("IndexedFields = %s", got)
	}
	if got := strings.Join(c.Searchable, ","); got != "title" {
		t.Fatalf("Searchable = %s", got)
	}
	// 被索引的文本字段未声明 maxLength 时补上默认上限。
	if ml := c.Schema.Root.Props["status"].MaxLength; ml == nil || *ml != MaxIndexedStringLength {
		t.Fatalf("indexed text field should get default maxLength, got %v", ml)
	}
	// 规范化往返稳定。
	again, err := ParseCanonical(c.MarshalCanonical())
	if err != nil {
		t.Fatalf("ParseCanonical: %v", err)
	}
	if string(again.MarshalCanonical()) != string(c.MarshalCanonical()) {
		t.Fatalf("canonical form is not stable")
	}
}

func TestParseDeclarationRejects(t *testing.T) {
	cases := map[string]func(*Declaration){
		"bad name":         func(d *Declaration) { d.Name = "Tasks" },
		"version zero":     func(d *Declaration) { d.SchemaVersion = 0 },
		"index undeclared": func(d *Declaration) { d.Indexes = []IndexDecl{{Name: "x", Fields: []string{"ghost"}}} },
		"index array":      func(d *Declaration) { d.Indexes = []IndexDecl{{Name: "x", Fields: []string{"tags"}}} },
		"index three fields": func(d *Declaration) {
			d.Indexes = []IndexDecl{{Name: "x", Fields: []string{"status", "due", "amount"}}}
		},
		"duplicate index": func(d *Declaration) {
			d.Indexes = []IndexDecl{{Name: "x", Fields: []string{"status"}}, {Name: "x", Fields: []string{"amount"}}}
		},
		"bad visibility":     func(d *Declaration) { d.Visibility = []Visibility{"everyone"} },
		"quota over ceiling": func(d *Declaration) { d.Quota = &Quota{MaxRecords: CeilingMaxRecords + 1} },
		"retention too long": func(d *Declaration) { days := 99999; d.Retention = &Retention{SoftDeleteDays: &days} },
		"indexed text 2k": func(d *Declaration) {
			d.Schema = json.RawMessage(strings.Replace(tasksSchema, `"status": {"type": "string", "enum": ["open", "done"]}`, `"status": {"type": "string", "maxLength": 2000}`, 1))
		},
		"searchable on date": func(d *Declaration) {
			d.Schema = json.RawMessage(strings.Replace(tasksSchema, `"due":    {"type": "string", "format": "date-time"}`, `"due": {"type": "string", "format": "date-time", "searchable": true}`, 1))
		},
		"unsupported keyword": func(d *Declaration) {
			d.Schema = json.RawMessage(`{"type":"object","properties":{"a":{"type":"string","oneOf":[]}}}`)
		},
		"nested array items": func(d *Declaration) {
			d.Schema = json.RawMessage(`{"type":"object","properties":{"a":{"type":"array","items":{"type":"array","items":{"type":"string"}}}}}`)
		},
		"$ref": func(d *Declaration) {
			d.Schema = json.RawMessage(`{"type":"object","properties":{"a":{"$ref":"#/x"}}}`)
		},
		"root not object": func(d *Declaration) { d.Schema = json.RawMessage(`{"type":"string"}`) },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			d := Declaration{
				Name: "tasks", SchemaVersion: 1, Schema: json.RawMessage(tasksSchema),
				Indexes: []IndexDecl{{Name: "by_status", Fields: []string{"status"}}},
			}
			mut(&d)
			if _, err := ParseDeclaration(d); err == nil {
				t.Fatalf("expected an error")
			}
		})
	}
}

func TestSlotCapacityLimits(t *testing.T) {
	props := []string{}
	idx := []IndexDecl{}
	for i := 1; i <= 5; i++ {
		name := "f" + string(rune('a'+i))
		props = append(props, `"`+name+`":{"type":"string"}`)
		idx = append(idx, IndexDecl{Name: "i" + name, Fields: []string{name}})
	}
	schema := `{"type":"object","properties":{` + strings.Join(props, ",") + `}}`
	_, err := ParseDeclaration(Declaration{Name: "wide", SchemaVersion: 1, Schema: json.RawMessage(schema), Indexes: idx})
	if err == nil || !strings.Contains(err.Error(), "exceed the limit") {
		t.Fatalf("expected slot capacity error, got %v", err)
	}
}

func TestAllocateSlotsPairsTextAndTimestamp(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	slots, added, err := AllocateSlots(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slots["status"] != "s_t1" || slots["due"] != "s_ts1" || slots["amount"] != "s_n1" {
		t.Fatalf("unexpected slots %v", slots)
	}
	if len(added) != 3 {
		t.Fatalf("added = %v", added)
	}
	// 再次分配保持稳定且无新增。
	again, added2, err := AllocateSlots(c, slots)
	if err != nil || len(added2) != 0 {
		t.Fatalf("realloc: %v %v", added2, err)
	}
	for k, v := range slots {
		if again[k] != v {
			t.Fatalf("slot of %s changed", k)
		}
	}
	// 新增字段取空闲槽位，旧字段不动。
	c2 := mustCollection(t, tasksSchema, func(d *Declaration) {
		d.SchemaVersion = 2
		d.Indexes = append(d.Indexes, IndexDecl{Name: "by_urgent", Fields: []string{"urgent"}})
	})
	next, added3, err := AllocateSlots(c2, slots)
	if err != nil {
		t.Fatal(err)
	}
	if next["urgent"] != "s_b1" || len(added3) != 1 || added3[0] != "urgent" {
		t.Fatalf("next=%v added=%v", next, added3)
	}
}

func TestValidateRecord(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	ok := `{"title":"买牛奶","status":"open","due":"2026-12-24T10:00:00+08:00","amount":12,"tags":["a","b"],"owner_email":"a@b.cn"}`
	if _, err := c.Schema.ValidateRecord(json.RawMessage(ok)); err != nil {
		t.Fatalf("valid record rejected: %v", err)
	}
	bad := map[string]string{
		"missing required": `{"title":"x"}`,
		"bad enum":         `{"title":"x","status":"later"}`,
		"extra property":   `{"title":"x","status":"open","zzz":1}`,
		"bad date-time":    `{"title":"x","status":"open","due":"tomorrow"}`,
		"amount range":     `{"title":"x","status":"open","amount":-1}`,
		"amount fraction":  `{"title":"x","status":"open","amount":1.5}`,
		"too many tags":    `{"title":"x","status":"open","tags":["1","2","3","4","5","6"]}`,
		"bad email":        `{"title":"x","status":"open","owner_email":"nope"}`,
		"not object":       `[]`,
		"null required":    `{"title":null,"status":"open"}`,
		"wrong type":       `{"title":5,"status":"open"}`,
	}
	for name, doc := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := c.Schema.ValidateRecord(json.RawMessage(doc))
			if codeOf(err) != CodeSchemaViolation {
				t.Fatalf("want %s, got %v", CodeSchemaViolation, err)
			}
			if strings.Contains(err.Error(), "tomorrow") || strings.Contains(err.Error(), "later") {
				t.Fatalf("error leaks record content: %v", err)
			}
		})
	}
	huge := `{"title":"x","status":"open","note":"` + strings.Repeat("a", MaxRecordBytes) + `"}`
	if _, err := c.Schema.ValidateRecord(json.RawMessage(huge)); codeOf(err) != CodeRecordTooLarge {
		t.Fatalf("want too large, got %v", err)
	}
}

func TestExtractSlots(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	slots, _, _ := AllocateSlots(c, nil)
	obj, err := c.Schema.ValidateRecord(json.RawMessage(`{"title":"t","status":"open","due":"2026-12-24T10:00:00+08:00","amount":12}`))
	if err != nil {
		t.Fatal(err)
	}
	vals, err := ExtractSlots(c, slots, obj)
	if err != nil {
		t.Fatal(err)
	}
	if vals["s_t1"] != "open" || vals["s_n1"] != "12" || vals["s_ts1"] == nil {
		t.Fatalf("slot values: %v", vals)
	}
	obj2, _ := c.Schema.ValidateRecord(json.RawMessage(`{"title":"t","status":"done"}`))
	vals2, _ := ExtractSlots(c, slots, obj2)
	if v, present := vals2["s_ts1"]; !present || v != nil {
		t.Fatalf("missing field must clear its slot, got %v present=%v", v, present)
	}
}

func TestCheckEvolution(t *testing.T) {
	base := mustCollection(t, tasksSchema, nil)
	// 增量：新增可选字段 + 版本提升 → 通过。
	addField := strings.Replace(tasksSchema, `"note":   {"type": "string"}`, `"note": {"type": "string"}, "extra": {"type": "number"}`, 1)
	next := mustCollection(t, addField, func(d *Declaration) { d.SchemaVersion = 2 })
	if err := CheckEvolution(base, next); err != nil {
		t.Fatalf("additive change rejected: %v", err)
	}
	// 修改了 schema 但没有提升版本。
	if err := CheckEvolution(base, mustCollection(t, addField, nil)); codeOf(err) != CodeBreakingChange {
		t.Fatalf("version bump must be required, got %v", err)
	}
	breaking := map[string]string{
		"remove field":    strings.Replace(tasksSchema, `"note":   {"type": "string"}`, `"zzz": {"type":"string"}`, 1),
		"type change":     strings.Replace(tasksSchema, `"amount": {"type": "integer", "minimum": 0, "maximum": 1000000}`, `"amount": {"type": "string"}`, 1),
		"new required":    strings.Replace(tasksSchema, `"required": ["title", "status"]`, `"required": ["title", "status", "note"]`, 1),
		"enum removed":    strings.Replace(tasksSchema, `["open", "done"]`, `["open"]`, 1),
		"tighten maximum": strings.Replace(tasksSchema, `"maximum": 1000000`, `"maximum": 10`, 1),
		"tighten length":  strings.Replace(tasksSchema, `"maxLength": 200`, `"maxLength": 20`, 1),
		"add pattern":     strings.Replace(tasksSchema, `"title":  {"type": "string", "maxLength": 200, "searchable": true}`, `"title": {"type":"string","maxLength":200,"pattern":"^a"}`, 1),
	}
	for name, schema := range breaking {
		t.Run(name, func(t *testing.T) {
			c := mustCollection(t, schema, func(d *Declaration) { d.SchemaVersion = 2; d.Indexes = nil })
			if err := CheckEvolution(base, c); codeOf(err) != CodeBreakingChange {
				t.Fatalf("want breaking change, got %v", err)
			}
		})
	}
	// 放宽：enum 增值 + 提升版本 → 通过。
	wide := mustCollection(t, strings.Replace(tasksSchema, `["open", "done"]`, `["open", "done", "later"]`, 1), func(d *Declaration) { d.SchemaVersion = 2 })
	if err := CheckEvolution(base, wide); err != nil {
		t.Fatalf("loosening rejected: %v", err)
	}
	// 移除可见性模式、给存量集合新增 unique 索引、版本回退，都视为破坏性。
	if err := CheckEvolution(base, mustCollection(t, tasksSchema, func(d *Declaration) { d.Visibility = []Visibility{VisibilityOwner} })); codeOf(err) != CodeBreakingChange {
		t.Fatalf("visibility removal: %v", err)
	}
	if err := CheckEvolution(base, mustCollection(t, tasksSchema, func(d *Declaration) {
		d.Indexes = append(d.Indexes, IndexDecl{Name: "uniq", Fields: []string{"owner_email"}, Unique: true})
	})); codeOf(err) != CodeBreakingChange {
		t.Fatalf("unique index added: %v", err)
	}
	newer := mustCollection(t, tasksSchema, func(d *Declaration) { d.SchemaVersion = 3 })
	if err := CheckEvolution(newer, base); codeOf(err) != CodeBreakingChange {
		t.Fatalf("version decrease: %v", err)
	}
	// 破坏性错误会一次列出多个违规点且不含记录内容。
	var e *Error
	if !errors.As(CheckEvolution(base, mustCollection(t, breaking["remove field"], func(d *Declaration) { d.SchemaVersion = 2; d.Indexes = nil })), &e) {
		t.Fatal("expected *Error")
	}
}

func TestPlanQueryRequiresIndexedFields(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	slots, _, _ := AllocateSlots(c, nil)
	r := NewResolver(c, slots, nil)

	// title / note 没有索引：过滤、排序、分组一律拒绝。
	for _, spec := range []QuerySpec{
		{Filter: []FilterSpec{{Field: "title", Op: OpEq, Value: json.RawMessage(`"x"`)}}},
		{Sort: []SortSpec{{Field: "note"}}},
		{Filter: []FilterSpec{{Field: "ghost", Op: OpEq, Value: json.RawMessage(`"x"`)}}},
	} {
		if _, err := r.PlanQuery(spec); codeOf(err) != CodeFieldNotIndexed {
			t.Fatalf("want %s, got %v", CodeFieldNotIndexed, err)
		}
	}
	if _, err := r.PlanAggregate(AggregateSpec{GroupBy: []string{"title"}, Aggregates: []AggregateItem{{Fn: AggCount}}}); codeOf(err) != CodeFieldNotIndexed {
		t.Fatalf("group_by on unindexed field: %v", err)
	}
	if _, err := r.PlanAggregate(AggregateSpec{Aggregates: []AggregateItem{{Fn: AggSum, Field: "note"}}}); codeOf(err) != CodeFieldNotIndexed {
		t.Fatalf("sum on unindexed field: %v", err)
	}

	q, err := r.PlanQuery(QuerySpec{
		Filter: []FilterSpec{
			{Field: "status", Op: OpIn, Values: []json.RawMessage{json.RawMessage(`"open"`), json.RawMessage(`"done"`)}},
			{Field: "due", Op: OpRange, Gte: json.RawMessage(`"2026-01-01T00:00:00Z"`), Lt: json.RawMessage(`"2027-01-01T00:00:00Z"`)},
			{Field: "status", Op: OpPrefix, Value: json.RawMessage(`"op"`)},
		},
		Sort:  []SortSpec{{Field: "due", Dir: "asc"}},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("PlanQuery: %v", err)
	}
	if len(q.Conds) != 3 || q.Sort[0].Ref.Column != "s_ts1" || q.IDDesc {
		t.Fatalf("plan: %+v", q)
	}

	invalid := []QuerySpec{
		{Filter: []FilterSpec{{Field: "amount", Op: OpPrefix, Value: json.RawMessage(`"1"`)}}},
		{Filter: []FilterSpec{{Field: "urgent", Op: OpRange, Gt: json.RawMessage(`true`)}}},
		{Filter: []FilterSpec{{Field: "amount", Op: OpEq, Value: json.RawMessage(`"abc"`)}}},
		{Filter: []FilterSpec{{Field: "due", Op: OpEq, Value: json.RawMessage(`"nope"`)}}},
		{Filter: []FilterSpec{{Field: "status", Op: "like", Value: json.RawMessage(`"x"`)}}},
		{Limit: MaxPageSize + 1},
		{Sort: []SortSpec{{Field: "status"}, {Field: "amount"}, {Field: "due"}}},
		{Sort: []SortSpec{{Field: FieldOwner}}},
	}
	for i, spec := range invalid {
		if _, err := r.PlanQuery(spec); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}

	// 回填中的字段暂不可查询。
	pending := NewResolver(c, slots, []string{"status"})
	if _, err := pending.PlanQuery(QuerySpec{Filter: []FilterSpec{{Field: "status", Op: OpEq, Value: json.RawMessage(`"x"`)}}}); codeOf(err) != CodeIndexBuilding {
		t.Fatalf("pending field: %v", err)
	}
}

func TestCursorBoundToQuery(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	slots, _, _ := AllocateSlots(c, nil)
	r := NewResolver(c, slots, nil)
	spec := QuerySpec{Filter: []FilterSpec{{Field: "status", Op: OpEq, Value: json.RawMessage(`"open"`)}}}
	q, err := r.PlanQuery(spec)
	if err != nil {
		t.Fatal(err)
	}
	cur := EncodeCursor(Cursor{Fingerprint: q.Fingerprint, Values: []string{"2026-01-01T00:00:00Z"}, ID: "00000000-0000-0000-0000-000000000001"})
	spec.Cursor = cur
	if _, err := r.PlanQuery(spec); err != nil {
		t.Fatalf("matching cursor rejected: %v", err)
	}
	// 换一个过滤条件复用游标 → 拒绝。
	spec.Filter = []FilterSpec{{Field: "status", Op: OpEq, Value: json.RawMessage(`"done"`)}}
	if _, err := r.PlanQuery(spec); codeOf(err) != CodeInvalidCursor {
		t.Fatalf("cursor reuse: %v", err)
	}
	for _, bad := range []string{"!!!", "e30", EncodeCursor(Cursor{ID: "not-a-uuid"})} {
		spec.Cursor = bad
		if _, err := r.PlanQuery(spec); codeOf(err) != CodeInvalidCursor {
			t.Fatalf("cursor %q: %v", bad, err)
		}
	}
}

func TestPlanAggregate(t *testing.T) {
	c := mustCollection(t, tasksSchema, nil)
	slots, _, _ := AllocateSlots(c, nil)
	r := NewResolver(c, slots, nil)
	p, err := r.PlanAggregate(AggregateSpec{
		GroupBy: []string{"status"},
		Aggregates: []AggregateItem{
			{Fn: AggCount},
			{Fn: AggSum, Field: "amount", As: "total"},
			{Fn: AggMax, Field: "due"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 3 || p.Items[2].As != "max_due" {
		t.Fatalf("items: %+v", p.Items)
	}
	for _, bad := range []AggregateSpec{
		{GroupBy: []string{"status", "amount", "due"}, Aggregates: []AggregateItem{{Fn: AggCount}}},
		{Aggregates: []AggregateItem{{Fn: AggSum, Field: "status"}}},
		{Aggregates: []AggregateItem{{Fn: "median", Field: "amount"}}},
		{Aggregates: []AggregateItem{{Fn: AggCount}, {Fn: AggCount}}},
		{},
	} {
		if _, err := r.PlanAggregate(bad); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
}
