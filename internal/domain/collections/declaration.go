package collections

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// 声明级上限与默认值。
const (
	// MaxCollectionsPerApp 是单个应用可声明的集合数上限。
	MaxCollectionsPerApp = 16
	// MaxIndexesPerCollection 是单个集合的 indexes[] 条数上限。
	MaxIndexesPerCollection = 8
	// MaxIndexFields 是单个索引的字段数上限（与固定的配对复合索引一致）。
	MaxIndexFields = 2
	// MaxSearchableFields 是单个集合 searchable 字段数上限。
	MaxSearchableFields = 4
	// MaxSchemaVersion 是 schema_version 的上限。
	MaxSchemaVersion = 100000
	// DefaultSoftDeleteDays 是 retention.soft_delete_days 的默认值。
	DefaultSoftDeleteDays = 30
	// MaxSoftDeleteDays 是软删除保留天数上限。
	MaxSoftDeleteDays = 3650
	// DefaultMaxRecords / DefaultMaxBytes 是未声明 quota 时的默认值。
	DefaultMaxRecords int64 = 100_000
	DefaultMaxBytes   int64 = 100 << 20
	// CeilingMaxRecords / CeilingMaxBytes 是平台对声明配额的硬上限（管理员覆盖不受此限）。
	CeilingMaxRecords int64 = 10_000_000
	CeilingMaxBytes   int64 = 10 << 30
)

// 固定槽位数量（与迁移 0224 的槽位列一一对应）。
const (
	SlotsText      = 4
	SlotsNumeric   = 4
	SlotsTimestamp = 4
	SlotsBoolean   = 2
)

// Visibility 是记录可见性模式。
type Visibility string

// 记录可见性模式（设计 §5.4）。
const (
	VisibilityOwner  Visibility = "owner"
	VisibilityApp    Visibility = "app"
	VisibilityScoped Visibility = "scoped"
)

// Valid 判断是否为已知可见性。
func (v Visibility) Valid() bool {
	return v == VisibilityOwner || v == VisibilityApp || v == VisibilityScoped
}

// ScopeKind 是 scoped 记录的范围类型。
type ScopeKind string

// scoped 可见性支持的范围类型。
const (
	ScopeDomain     ScopeKind = "domain"
	ScopeDepartment ScopeKind = "department"
	ScopeGroup      ScopeKind = "group"
)

// Valid 判断是否为已知范围类型。
func (k ScopeKind) Valid() bool {
	return k == ScopeDomain || k == ScopeDepartment || k == ScopeGroup
}

// IndexDecl 是清单 collections[].indexes[] 的一项。
type IndexDecl struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields"`
	Unique bool     `json:"unique,omitempty"`
}

// Retention 是清单 collections[].retention。
type Retention struct {
	SoftDeleteDays *int `json:"soft_delete_days,omitempty"`
}

// Quota 是清单 collections[].quota。
type Quota struct {
	MaxRecords int64 `json:"max_records,omitempty"`
	MaxBytes   int64 `json:"max_bytes,omitempty"`
}

// Declaration 是清单中 collections[] 的一项（原始声明，未规范化）。
type Declaration struct {
	Name          string          `json:"name"`
	SchemaVersion int             `json:"schema_version"`
	Schema        json.RawMessage `json:"schema"`
	Indexes       []IndexDecl     `json:"indexes,omitempty"`
	Visibility    []Visibility    `json:"visibility,omitempty"`
	Retention     *Retention      `json:"retention,omitempty"`
	Quota         *Quota          `json:"quota,omitempty"`
}

// SlotType 是槽位列类型。
type SlotType string

// 槽位类型。
const (
	SlotText      SlotType = "text"
	SlotNumeric   SlotType = "numeric"
	SlotTimestamp SlotType = "timestamptz"
	SlotBoolean   SlotType = "boolean"
)

var slotPrefix = map[SlotType]string{SlotText: "s_t", SlotNumeric: "s_n", SlotTimestamp: "s_ts", SlotBoolean: "s_b"}

var slotCapacity = map[SlotType]int{SlotText: SlotsText, SlotNumeric: SlotsNumeric, SlotTimestamp: SlotsTimestamp, SlotBoolean: SlotsBoolean}

var slotColumnPattern = regexp.MustCompile(`^s_(t|n|ts|b)([1-4])$`)

// SlotTypeOf 返回槽位列对应的类型；非法列名返回 false。
func SlotTypeOf(column string) (SlotType, bool) {
	m := slotColumnPattern.FindStringSubmatch(column)
	if m == nil {
		return "", false
	}
	var t SlotType
	switch m[1] {
	case "t":
		t = SlotText
	case "n":
		t = SlotNumeric
	case "ts":
		t = SlotTimestamp
	case "b":
		t = SlotBoolean
	}
	idx := int(m[2][0] - '0')
	if idx > slotCapacity[t] {
		return "", false
	}
	return t, true
}

// SlotColumn 拼出槽位列名（index 从 1 开始）。
func SlotColumn(t SlotType, index int) string {
	return fmt.Sprintf("%s%d", slotPrefix[t], index)
}

// SlotTypeForNode 返回字段（schema 顶层标量字段）应使用的槽位类型；不可索引返回 false。
func SlotTypeForNode(n *Node) (SlotType, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind {
	case KindString:
		if n.Format == FormatDate || n.Format == FormatDateTime {
			return SlotTimestamp, true
		}
		return SlotText, true
	case KindNumber, KindInteger:
		return SlotNumeric, true
	case KindBoolean:
		return SlotBoolean, true
	}
	return "", false
}

// Collection 是校验、规范化后的集合声明（不可变）。
type Collection struct {
	Name           string
	SchemaVersion  int
	Schema         *Schema
	Indexes        []IndexDecl
	Visibility     []Visibility
	SoftDeleteDays int
	MaxRecords     int64
	MaxBytes       int64
	// IndexedFields 是 indexes[] 涉及的全部字段（去重、字典序）。
	IndexedFields []string
	// Searchable 是被标记为统一搜索的字符串字段（字典序）。
	Searchable []string
}

// Canonical 是写入 collection_defs.declaration 的规范化声明。
type Canonical struct {
	Name           string          `json:"name"`
	SchemaVersion  int             `json:"schema_version"`
	Schema         json.RawMessage `json:"schema"`
	Indexes        []IndexDecl     `json:"indexes"`
	Visibility     []Visibility    `json:"visibility"`
	SoftDeleteDays int             `json:"soft_delete_days"`
	MaxRecords     int64           `json:"max_records"`
	MaxBytes       int64           `json:"max_bytes"`
}

// MarshalCanonical 序列化规范化声明。
func (c *Collection) MarshalCanonical() json.RawMessage {
	idx := c.Indexes
	if idx == nil {
		idx = []IndexDecl{}
	}
	out, _ := json.Marshal(Canonical{
		Name: c.Name, SchemaVersion: c.SchemaVersion, Schema: c.Schema.Canonical(), Indexes: idx,
		Visibility: c.Visibility, SoftDeleteDays: c.SoftDeleteDays, MaxRecords: c.MaxRecords, MaxBytes: c.MaxBytes,
	})
	return out
}

// ParseCanonical 从 collection_defs.declaration 还原集合声明（存量数据已通过校验，仍复用同一入口）。
func ParseCanonical(raw json.RawMessage) (*Collection, error) {
	var c Canonical
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&c); err != nil {
		return nil, NewError(CodeUnavailable, "stored collection declaration is unreadable")
	}
	soft := c.SoftDeleteDays
	return ParseDeclaration(Declaration{
		Name: c.Name, SchemaVersion: c.SchemaVersion, Schema: c.Schema, Indexes: c.Indexes,
		Visibility: c.Visibility, Retention: &Retention{SoftDeleteDays: &soft},
		Quota: &Quota{MaxRecords: c.MaxRecords, MaxBytes: c.MaxBytes},
	})
}

var collectionNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
var indexNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// ParseDeclaration 校验并规范化单个集合声明：schema 子集、索引字段声明、槽位容量、配额与保留期。
func ParseDeclaration(d Declaration) (*Collection, error) {
	if !collectionNamePattern.MatchString(d.Name) {
		return nil, invalid("collection name %q must match %s", d.Name, collectionNamePattern.String())
	}
	if d.SchemaVersion < 1 || d.SchemaVersion > MaxSchemaVersion {
		return nil, invalid("collection %s: schema_version must be between 1 and %d", d.Name, MaxSchemaVersion)
	}
	schema, err := ParseSchema(d.Schema)
	if err != nil {
		return nil, fmt.Errorf("collection %s: %w", d.Name, err)
	}
	c := &Collection{Name: d.Name, SchemaVersion: d.SchemaVersion, Schema: schema}

	// visibility：缺省仅 owner（最保守）。
	vis := d.Visibility
	if len(vis) == 0 {
		vis = []Visibility{VisibilityOwner}
	}
	seenVis := map[Visibility]bool{}
	for _, v := range vis {
		if !v.Valid() {
			return nil, invalid("collection %s: unknown visibility %q (owner, app or scoped)", d.Name, v)
		}
		if seenVis[v] {
			return nil, invalid("collection %s: duplicate visibility %q", d.Name, v)
		}
		seenVis[v] = true
		c.Visibility = append(c.Visibility, v)
	}
	sort.Slice(c.Visibility, func(i, j int) bool { return c.Visibility[i] < c.Visibility[j] })

	// retention。
	c.SoftDeleteDays = DefaultSoftDeleteDays
	if d.Retention != nil && d.Retention.SoftDeleteDays != nil {
		days := *d.Retention.SoftDeleteDays
		if days < 0 || days > MaxSoftDeleteDays {
			return nil, invalid("collection %s: retention.soft_delete_days must be between 0 and %d", d.Name, MaxSoftDeleteDays)
		}
		c.SoftDeleteDays = days
	}

	// quota。
	c.MaxRecords, c.MaxBytes = DefaultMaxRecords, DefaultMaxBytes
	if d.Quota != nil {
		if d.Quota.MaxRecords != 0 {
			if d.Quota.MaxRecords < 1 || d.Quota.MaxRecords > CeilingMaxRecords {
				return nil, invalid("collection %s: quota.max_records must be between 1 and %d", d.Name, CeilingMaxRecords)
			}
			c.MaxRecords = d.Quota.MaxRecords
		}
		if d.Quota.MaxBytes != 0 {
			if d.Quota.MaxBytes < 1 || d.Quota.MaxBytes > CeilingMaxBytes {
				return nil, invalid("collection %s: quota.max_bytes must be between 1 and %d", d.Name, CeilingMaxBytes)
			}
			c.MaxBytes = d.Quota.MaxBytes
		}
	}

	// indexes：字段必须在 schema 顶层声明，且是可索引的标量。
	if len(d.Indexes) > MaxIndexesPerCollection {
		return nil, invalid("collection %s: at most %d indexes are allowed", d.Name, MaxIndexesPerCollection)
	}
	seenIdx := map[string]bool{}
	indexed := map[string]bool{}
	need := map[SlotType]int{}
	for _, ix := range d.Indexes {
		if !indexNamePattern.MatchString(ix.Name) {
			return nil, invalid("collection %s: index name %q must match %s", d.Name, ix.Name, indexNamePattern.String())
		}
		if seenIdx[ix.Name] {
			return nil, invalid("collection %s: duplicate index name %q", d.Name, ix.Name)
		}
		seenIdx[ix.Name] = true
		if len(ix.Fields) < 1 || len(ix.Fields) > MaxIndexFields {
			return nil, invalid("collection %s: index %s must list 1 to %d fields", d.Name, ix.Name, MaxIndexFields)
		}
		seenField := map[string]bool{}
		for _, f := range ix.Fields {
			if seenField[f] {
				return nil, invalid("collection %s: index %s repeats field %q", d.Name, ix.Name, f)
			}
			seenField[f] = true
			node := schema.Root.Props[f]
			if node == nil {
				return nil, invalid("collection %s: indexed field %q is not declared in the schema", d.Name, f)
			}
			st, ok := SlotTypeForNode(node)
			if !ok {
				return nil, invalid("collection %s: field %q has type %s and cannot be indexed (only top-level string, number, integer, boolean and date fields can)", d.Name, f, node.Kind)
			}
			if !indexed[f] {
				indexed[f] = true
				need[st]++
			}
		}
		c.Indexes = append(c.Indexes, IndexDecl{Name: ix.Name, Fields: append([]string(nil), ix.Fields...), Unique: ix.Unique})
	}
	for st, n := range need {
		if n > slotCapacity[st] {
			return nil, invalid("collection %s: %d indexed %s fields exceed the limit of %d (limits: %d text, %d numeric, %d timestamp, %d boolean)",
				d.Name, n, st, slotCapacity[st], SlotsText, SlotsNumeric, SlotsTimestamp, SlotsBoolean)
		}
	}
	for f := range indexed {
		c.IndexedFields = append(c.IndexedFields, f)
	}
	sort.Strings(c.IndexedFields)

	// 被索引的文本字段强制限长（btree 条目体积上限）。
	changed := false
	for _, f := range c.IndexedFields {
		node := schema.Root.Props[f]
		if st, _ := SlotTypeForNode(node); st != SlotText {
			continue
		}
		if node.MaxLength != nil && *node.MaxLength > MaxIndexedStringLength {
			return nil, invalid("collection %s: indexed field %q must have maxLength <= %d", d.Name, f, MaxIndexedStringLength)
		}
		if node.MaxLength == nil {
			limit := MaxIndexedStringLength
			node.MaxLength = &limit
			changed = true
		}
	}
	// searchable：仅顶层字符串字段，不含 date / date-time。
	for name, node := range schema.Root.Props {
		if !node.Searchable {
			continue
		}
		if node.Kind != KindString || node.Format == FormatDate || node.Format == FormatDateTime {
			return nil, invalid("collection %s: searchable is only supported on top-level text string fields (%q)", d.Name, name)
		}
		c.Searchable = append(c.Searchable, name)
	}
	sort.Strings(c.Searchable)
	if len(c.Searchable) > MaxSearchableFields {
		return nil, invalid("collection %s: at most %d searchable fields are allowed", d.Name, MaxSearchableFields)
	}
	if changed {
		canon, err := json.Marshal(schema.Root.toMap())
		if err != nil {
			return nil, invalid("collection %s: schema cannot be serialized", d.Name)
		}
		schema.canonical = canon
	}
	return c, nil
}

func invalid(format string, args ...any) error {
	return NewError(CodeInvalidRequest, format, args...)
}

// ParseDeclarations 校验清单的 collections[]：数量、集合名唯一、逐项规范化。
func ParseDeclarations(list []Declaration) ([]*Collection, error) {
	if len(list) > MaxCollectionsPerApp {
		return nil, invalid("collections: at most %d collections are allowed per app", MaxCollectionsPerApp)
	}
	seen := map[string]bool{}
	out := make([]*Collection, 0, len(list))
	for _, d := range list {
		if seen[d.Name] {
			return nil, invalid("collections: duplicate collection name %q", d.Name)
		}
		seen[d.Name] = true
		c, err := ParseDeclaration(d)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
