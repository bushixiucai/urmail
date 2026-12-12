package collections

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 查询上限。
const (
	MaxFilters      = 16
	MaxInValues     = 100
	DefaultPageSize = 50
	MaxPageSize     = 200
	MaxSortKeys     = 2
	MaxGroupBy      = 2
	MaxAggregates   = 8
	MaxGroups       = 1000
	MaxFilterString = 512
)

// 系统字段名（以下划线开头，与用户字段名规则天然不冲突）。
const (
	FieldCreatedAt  = "_created_at"
	FieldUpdatedAt  = "_updated_at"
	FieldVisibility = "_visibility"
	FieldOwner      = "_owner"
)

// 过滤算子。
const (
	OpEq       = "eq"
	OpIn       = "in"
	OpRange    = "range"
	OpPrefix   = "prefix"
	OpContains = "contains"
)

// FieldRef 是解析后的查询字段。
type FieldRef struct {
	Name   string
	Column string
	Type   SlotType
	// System 为 true 表示系统字段（_created_at 等），总是可用。
	System bool
	Node   *Node
}

// Resolver 把字段名解析为列，同时强制「只允许已声明的被索引字段」。
type Resolver struct {
	c       *Collection
	slots   SlotMap
	pending map[string]bool
}

// NewResolver 构造解析器；pending 为回填中、暂不可查询的字段。
func NewResolver(c *Collection, slots SlotMap, pending []string) *Resolver {
	p := make(map[string]bool, len(pending))
	for _, f := range pending {
		p[f] = true
	}
	return &Resolver{c: c, slots: slots, pending: p}
}

// Field 解析字段名。未在 indexes[] 声明（含 schema 里根本不存在）的字段返回 CodeFieldNotIndexed。
func (r *Resolver) Field(name string) (FieldRef, error) {
	switch name {
	case FieldCreatedAt:
		return FieldRef{Name: name, Column: "created_at", Type: SlotTimestamp, System: true, Node: &Node{Kind: KindString, Format: FormatDateTime}}, nil
	case FieldUpdatedAt:
		return FieldRef{Name: name, Column: "updated_at", Type: SlotTimestamp, System: true, Node: &Node{Kind: KindString, Format: FormatDateTime}}, nil
	case FieldVisibility:
		return FieldRef{Name: name, Column: "visibility", Type: SlotText, System: true, Node: &Node{Kind: KindString}}, nil
	case FieldOwner:
		return FieldRef{Name: name, Column: "owner_mailbox_id", Type: SlotNumeric, System: true, Node: &Node{Kind: KindInteger}}, nil
	}
	col, ok := r.slots[name]
	if !ok {
		return FieldRef{}, NewError(CodeFieldNotIndexed, "field %q is not declared in indexes[] of collection %s", name, r.c.Name)
	}
	if r.pending[name] {
		return FieldRef{}, NewError(CodeIndexBuilding, "field %q of collection %s is still being indexed; retry later", name, r.c.Name)
	}
	node := r.c.Schema.Root.Props[name]
	st, _ := SlotTypeOf(col)
	return FieldRef{Name: name, Column: col, Type: st, Node: node}, nil
}

// FilterSpec 是请求里的一个过滤条件。
type FilterSpec struct {
	Field  string            `json:"field"`
	Op     string            `json:"op"`
	Value  json.RawMessage   `json:"value,omitempty"`
	Values []json.RawMessage `json:"values,omitempty"`
	Gt     json.RawMessage   `json:"gt,omitempty"`
	Gte    json.RawMessage   `json:"gte,omitempty"`
	Lt     json.RawMessage   `json:"lt,omitempty"`
	Lte    json.RawMessage   `json:"lte,omitempty"`
}

// SortSpec 是请求里的排序键。
type SortSpec struct {
	Field string `json:"field"`
	Dir   string `json:"dir,omitempty"`
}

// QuerySpec 是 query 请求。
type QuerySpec struct {
	Filter []FilterSpec `json:"filter,omitempty"`
	Sort   []SortSpec   `json:"sort,omitempty"`
	Limit  int          `json:"limit,omitempty"`
	Cursor string       `json:"cursor,omitempty"`
}

// Bound 是 range 的一端。
type Bound struct {
	Op  string // gt gte lt lte
	Val any
}

// Cond 是解析、类型化后的过滤条件。
type Cond struct {
	Ref    FieldRef
	Op     string
	Args   []any
	Bounds []Bound
}

// SortKey 是解析后的排序键。
type SortKey struct {
	Ref  FieldRef
	Desc bool
}

// Query 是解析后的 query 请求。
type Query struct {
	Conds       []Cond
	Sort        []SortKey
	IDDesc      bool // 末位 id 并列键的方向，跟随最后一个排序键
	Limit       int
	Cursor      *Cursor
	Fingerprint string
}

// PlanFilters 把过滤条件解析为类型化条件，并校验算子 / 字段类型 / 数量。
func (r *Resolver) PlanFilters(specs []FilterSpec) ([]Cond, error) {
	if len(specs) > MaxFilters {
		return nil, NewError(CodeInvalidQuery, "at most %d filters are allowed", MaxFilters)
	}
	conds := make([]Cond, 0, len(specs))
	for _, f := range specs {
		ref, err := r.Field(f.Field)
		if err != nil {
			return nil, err
		}
		cond, err := planCond(ref, f)
		if err != nil {
			return nil, err
		}
		conds = append(conds, cond)
	}
	return conds, nil
}

func planCond(ref FieldRef, f FilterSpec) (Cond, error) {
	cond := Cond{Ref: ref, Op: f.Op}
	switch f.Op {
	case OpEq:
		if len(f.Value) == 0 {
			return cond, NewError(CodeInvalidQuery, "filter on %q: eq requires value", ref.Name)
		}
		v, err := coerce(ref, f.Value)
		if err != nil {
			return cond, err
		}
		cond.Args = []any{v}
	case OpIn:
		if len(f.Values) == 0 || len(f.Values) > MaxInValues {
			return cond, NewError(CodeInvalidQuery, "filter on %q: in requires 1 to %d values", ref.Name, MaxInValues)
		}
		if ref.Type == SlotBoolean {
			return cond, NewError(CodeInvalidQuery, "filter on %q: in is not supported for boolean fields", ref.Name)
		}
		for _, raw := range f.Values {
			v, err := coerce(ref, raw)
			if err != nil {
				return cond, err
			}
			cond.Args = append(cond.Args, v)
		}
	case OpRange:
		if ref.Type == SlotBoolean {
			return cond, NewError(CodeInvalidQuery, "filter on %q: range is not supported for boolean fields", ref.Name)
		}
		for _, b := range []struct {
			op  string
			raw json.RawMessage
		}{{"gt", f.Gt}, {"gte", f.Gte}, {"lt", f.Lt}, {"lte", f.Lte}} {
			if len(b.raw) == 0 {
				continue
			}
			v, err := coerce(ref, b.raw)
			if err != nil {
				return cond, err
			}
			cond.Bounds = append(cond.Bounds, Bound{Op: b.op, Val: v})
		}
		if len(cond.Bounds) == 0 {
			return cond, NewError(CodeInvalidQuery, "filter on %q: range requires at least one of gt, gte, lt, lte", ref.Name)
		}
		var lower, upper int
		for _, b := range cond.Bounds {
			if b.Op == "gt" || b.Op == "gte" {
				lower++
			} else {
				upper++
			}
		}
		if lower > 1 || upper > 1 {
			return cond, NewError(CodeInvalidQuery, "filter on %q: range accepts one lower and one upper bound", ref.Name)
		}
	case OpPrefix, OpContains:
		if ref.Type != SlotText {
			return cond, NewError(CodeInvalidQuery, "filter on %q: %s is only supported for text fields", ref.Name, f.Op)
		}
		v, err := coerce(ref, f.Value)
		if err != nil {
			return cond, err
		}
		if s, _ := v.(string); s == "" {
			return cond, NewError(CodeInvalidQuery, "filter on %q: %s requires a non-empty value", ref.Name, f.Op)
		}
		cond.Args = []any{v}
	default:
		return cond, NewError(CodeInvalidQuery, "filter on %q: unsupported op %q (eq, in, range, prefix, contains)", ref.Name, f.Op)
	}
	return cond, nil
}

// coerce 把 JSON 值按字段类型转换为 SQL 参数；失败返回 CodeInvalidQuery。
func coerce(ref FieldRef, raw json.RawMessage) (any, error) {
	bad := func() (any, error) {
		return nil, NewError(CodeInvalidQuery, "filter on %q: value does not match the field type", ref.Name)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || v == nil {
		return bad()
	}
	switch ref.Type {
	case SlotText:
		s, ok := v.(string)
		if !ok || !utf8.ValidString(s) || strings.ContainsRune(s, 0) || len(s) > MaxFilterString*4 {
			return bad()
		}
		return s, nil
	case SlotNumeric:
		n, ok := v.(json.Number)
		if !ok || len(n.String()) > 40 {
			return bad()
		}
		if _, ok := new(big.Rat).SetString(n.String()); !ok {
			return bad()
		}
		if ref.System && ref.Name == FieldOwner {
			i, err := strconv.ParseInt(n.String(), 10, 64)
			if err != nil || i <= 0 {
				return bad()
			}
			return i, nil
		}
		return n.String(), nil
	case SlotTimestamp:
		s, ok := v.(string)
		if !ok {
			return bad()
		}
		var t time.Time
		var err error
		if ref.Node != nil && ref.Node.Format == FormatDate {
			t, err = ParseDate(s)
		} else {
			t, err = ParseDateTime(s)
		}
		if err != nil {
			return bad()
		}
		return t.UTC(), nil
	case SlotBoolean:
		b, ok := v.(bool)
		if !ok {
			return bad()
		}
		return b, nil
	}
	return bad()
}

// PlanQuery 解析完整 query 请求。
func (r *Resolver) PlanQuery(spec QuerySpec) (*Query, error) {
	conds, err := r.PlanFilters(spec.Filter)
	if err != nil {
		return nil, err
	}
	q := &Query{Conds: conds}
	switch {
	case spec.Limit < 0:
		return nil, NewError(CodeInvalidQuery, "limit must not be negative")
	case spec.Limit == 0:
		q.Limit = DefaultPageSize
	case spec.Limit > MaxPageSize:
		return nil, NewError(CodeInvalidQuery, "limit must be at most %d", MaxPageSize)
	default:
		q.Limit = spec.Limit
	}
	if len(spec.Sort) > MaxSortKeys {
		return nil, NewError(CodeInvalidQuery, "at most %d sort keys are allowed", MaxSortKeys)
	}
	seen := map[string]bool{}
	for _, s := range spec.Sort {
		if seen[s.Field] {
			return nil, NewError(CodeInvalidQuery, "duplicate sort field %q", s.Field)
		}
		seen[s.Field] = true
		ref, err := r.Field(s.Field)
		if err != nil {
			return nil, err
		}
		if ref.System && ref.Name != FieldCreatedAt && ref.Name != FieldUpdatedAt {
			return nil, NewError(CodeInvalidQuery, "field %q cannot be used for sorting", s.Field)
		}
		var desc bool
		switch strings.ToLower(s.Dir) {
		case "", "asc":
		case "desc":
			desc = true
		default:
			return nil, NewError(CodeInvalidQuery, "sort dir must be asc or desc")
		}
		q.Sort = append(q.Sort, SortKey{Ref: ref, Desc: desc})
	}
	if len(q.Sort) == 0 {
		ref, _ := r.Field(FieldUpdatedAt)
		q.Sort = []SortKey{{Ref: ref, Desc: true}}
	}
	q.IDDesc = q.Sort[len(q.Sort)-1].Desc
	q.Fingerprint = fingerprint(r.c.Name, conds, q.Sort)
	if spec.Cursor != "" {
		cur, err := DecodeCursor(spec.Cursor)
		if err != nil {
			return nil, err
		}
		if cur.Fingerprint != q.Fingerprint || len(cur.Values) != len(q.Sort) {
			return nil, NewError(CodeInvalidCursor, "cursor does not belong to this query")
		}
		q.Cursor = cur
	}
	return q, nil
}

func fingerprint(collection string, conds []Cond, sort []SortKey) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "c=%s;", collection)
	for _, c := range conds {
		_, _ = fmt.Fprintf(h, "f=%s|%s|%v|", c.Ref.Name, c.Op, c.Args)
		for _, b := range c.Bounds {
			_, _ = fmt.Fprintf(h, "%s=%v|", b.Op, b.Val)
		}
		h.Write([]byte{';'})
	}
	for _, s := range sort {
		_, _ = fmt.Fprintf(h, "s=%s|%t;", s.Ref.Name, s.Desc)
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// Cursor 是 keyset 分页游标：记录上一页最后一行的排序键值与 id，并绑定查询指纹。
// 游标只携带位置，不扩大可见范围——可见性始终由 RLS 与显式谓词决定，因此无需签名。
type Cursor struct {
	Fingerprint string   `json:"q"`
	Values      []string `json:"v"`
	ID          string   `json:"i"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// EncodeCursor 编码游标。
func EncodeCursor(c Cursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor 解码并做形状校验。
func DecodeCursor(s string) (*Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) > 4096 {
		return nil, NewError(CodeInvalidCursor, "cursor is malformed")
	}
	var c Cursor
	if err := json.Unmarshal(raw, &c); err != nil || !uuidPattern.MatchString(c.ID) || len(c.Values) > MaxSortKeys {
		return nil, NewError(CodeInvalidCursor, "cursor is malformed")
	}
	return &c, nil
}

// FormatCursorValue 把排序键的值格式化为游标文本。
func FormatCursorValue(_ FieldRef, v any) string {
	switch x := v.(type) {
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case bool:
		return strconv.FormatBool(x)
	case string:
		return x
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

// ParseCursorValue 把游标文本还原为 SQL 参数。
func ParseCursorValue(ref FieldRef, s string) (any, error) {
	bad := NewError(CodeInvalidCursor, "cursor is malformed")
	switch ref.Type {
	case SlotText:
		return s, nil
	case SlotNumeric:
		if _, ok := new(big.Rat).SetString(s); !ok || len(s) > 40 {
			return nil, bad
		}
		return s, nil
	case SlotTimestamp:
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil, bad
		}
		return t.UTC(), nil
	case SlotBoolean:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return nil, bad
		}
		return b, nil
	}
	return nil, bad
}

// 聚合函数。
const (
	AggCount = "count"
	AggSum   = "sum"
	AggMin   = "min"
	AggMax   = "max"
	AggAvg   = "avg"
)

// AggregateItem 是请求里的一个聚合项。
type AggregateItem struct {
	Fn    string `json:"fn"`
	Field string `json:"field,omitempty"`
	As    string `json:"as,omitempty"`
}

// AggregateSpec 是 aggregate 请求。
type AggregateSpec struct {
	Filter     []FilterSpec    `json:"filter,omitempty"`
	GroupBy    []string        `json:"group_by,omitempty"`
	Aggregates []AggregateItem `json:"aggregates"`
}

// AggItem 是解析后的聚合项。
type AggItem struct {
	Fn  string
	Ref *FieldRef
	As  string
}

// AggregatePlan 是解析后的 aggregate 请求。
type AggregatePlan struct {
	Conds  []Cond
	Groups []FieldRef
	Items  []AggItem
}

var aliasPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// PlanAggregate 解析聚合请求：分组字段 ≤ 2 且必须是被索引字段，聚合函数与字段类型需匹配。
func (r *Resolver) PlanAggregate(spec AggregateSpec) (*AggregatePlan, error) {
	conds, err := r.PlanFilters(spec.Filter)
	if err != nil {
		return nil, err
	}
	p := &AggregatePlan{Conds: conds}
	if len(spec.GroupBy) > MaxGroupBy {
		return nil, NewError(CodeInvalidQuery, "at most %d group_by fields are allowed", MaxGroupBy)
	}
	seen := map[string]bool{}
	for _, g := range spec.GroupBy {
		if seen[g] {
			return nil, NewError(CodeInvalidQuery, "duplicate group_by field %q", g)
		}
		seen[g] = true
		ref, err := r.Field(g)
		if err != nil {
			return nil, err
		}
		p.Groups = append(p.Groups, ref)
	}
	if len(spec.Aggregates) == 0 || len(spec.Aggregates) > MaxAggregates {
		return nil, NewError(CodeInvalidQuery, "aggregates must list 1 to %d items", MaxAggregates)
	}
	aliases := map[string]bool{}
	for _, g := range p.Groups {
		aliases[g.Name] = true
	}
	for _, a := range spec.Aggregates {
		item := AggItem{Fn: a.Fn}
		switch a.Fn {
		case AggCount:
			if a.Field != "" {
				ref, err := r.Field(a.Field)
				if err != nil {
					return nil, err
				}
				item.Ref = &ref
			}
		case AggSum, AggAvg, AggMin, AggMax:
			if a.Field == "" {
				return nil, NewError(CodeInvalidQuery, "aggregate %s requires a field", a.Fn)
			}
			ref, err := r.Field(a.Field)
			if err != nil {
				return nil, err
			}
			switch {
			case (a.Fn == AggSum || a.Fn == AggAvg) && ref.Type != SlotNumeric:
				return nil, NewError(CodeInvalidQuery, "aggregate %s requires a numeric field", a.Fn)
			case (a.Fn == AggMin || a.Fn == AggMax) && ref.Type == SlotBoolean:
				return nil, NewError(CodeInvalidQuery, "aggregate %s does not support boolean fields", a.Fn)
			}
			item.Ref = &ref
		default:
			return nil, NewError(CodeInvalidQuery, "unsupported aggregate fn %q (count, sum, min, max, avg)", a.Fn)
		}
		item.As = a.As
		if item.As == "" {
			item.As = a.Fn
			if a.Field != "" {
				item.As += "_" + strings.TrimPrefix(a.Field, "_")
			}
		}
		if !aliasPattern.MatchString(item.As) || aliases[item.As] {
			return nil, NewError(CodeInvalidQuery, "aggregate alias %q is invalid or duplicated", item.As)
		}
		aliases[item.As] = true
		p.Items = append(p.Items, item)
	}
	return p, nil
}
