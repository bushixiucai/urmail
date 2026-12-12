package collections

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// JSON Schema 2020-12 子集（设计 §5.4）。
//
// 支持：type = object / string / number / integer / boolean / array（元素只能是标量）；
// string 的 enum / format（date、date-time、email）/ minLength / maxLength / pattern；
// number、integer 的 enum / minimum / maximum；array 的 items / minItems / maxItems；
// object 的 properties / required / additionalProperties（布尔，默认 false）。
// 注解关键字 title / description 被接受并忽略；`searchable: true` 把字符串字段标记为统一搜索可见。
// 其它关键字（$ref、oneOf、patternProperties 等）一律拒绝，避免出现「看起来生效、其实被忽略」的约束。

// 声明与记录的体积 / 数量上限。
const (
	// MaxSchemaBytes 是单个集合 schema 序列化后的体积上限。
	MaxSchemaBytes = 64 * 1024
	// MaxSchemaDepth 是对象嵌套深度上限（根为 0）。
	MaxSchemaDepth = 3
	// MaxSchemaProperties 是单个对象的属性数上限。
	MaxSchemaProperties = 64
	// MaxSchemaNodes 是整个 schema 的节点数上限。
	MaxSchemaNodes = 512
	// MaxEnumValues 是 enum 取值数上限。
	MaxEnumValues = 64
	// MaxIndexedStringLength 是被索引字符串字段的最大长度：btree 条目有体积上限，
	// 且复合索引还要容纳其它键列，因此被索引文本字段强制限长。
	MaxIndexedStringLength = 512
	// MaxArrayItems 是数组元素数上限（未声明 maxItems 时的默认值）。
	MaxArrayItems = 256
	// MaxPatternLength 是 pattern 的长度上限。
	MaxPatternLength = 256
	// MaxRecordBytes 是单条记录 data 序列化后的体积上限。
	MaxRecordBytes = 256 * 1024
)

// Kind 是 schema 节点的类型。
type Kind string

// 支持的 schema 类型。
const (
	KindObject  Kind = "object"
	KindString  Kind = "string"
	KindNumber  Kind = "number"
	KindInteger Kind = "integer"
	KindBoolean Kind = "boolean"
	KindArray   Kind = "array"
)

// 支持的 format。
const (
	FormatDate     = "date"
	FormatDateTime = "date-time"
	FormatEmail    = "email"
)

// Node 是解析后的 schema 节点（不可变，解析后只读使用）。
type Node struct {
	Kind        Kind
	Format      string
	Enum        []string // 字符串枚举（Kind=string）或数字枚举的规范文本（Kind=number/integer）
	MinLength   *int
	MaxLength   *int
	Pattern     string
	pattern     *regexp.Regexp
	Minimum     *big.Rat
	Maximum     *big.Rat
	MinItems    *int
	MaxItems    *int
	Items       *Node
	Props       map[string]*Node
	Required    []string
	Additional  bool // additionalProperties
	Searchable  bool
	Title       string
	Description string
}

// Schema 是解析后的集合 schema（根节点必为 object）。
type Schema struct {
	Root *Node
	// canonical 是规范化后的 JSON（键有序），用于存储与对比。
	canonical json.RawMessage
}

// Canonical 返回规范化 JSON。
func (s *Schema) Canonical() json.RawMessage {
	if s == nil {
		return nil
	}
	return s.canonical
}

// ParseSchema 解析并校验 schema 子集；任何不支持的关键字、非法取值或超限都会被拒绝。
func ParseSchema(raw json.RawMessage) (*Schema, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, schemaErr("", "schema is required")
	}
	if len(raw) > MaxSchemaBytes {
		return nil, schemaErr("", "schema exceeds %d bytes", MaxSchemaBytes)
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, schemaErr("", "schema is not valid JSON")
	}
	if dec.More() {
		return nil, schemaErr("", "schema has trailing data")
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, schemaErr("", "schema must be a JSON object")
	}
	if v, has := m["$schema"]; has {
		s, _ := v.(string)
		if s != "https://json-schema.org/draft/2020-12/schema" {
			return nil, schemaErr("$schema", "only the 2020-12 dialect is supported")
		}
		delete(m, "$schema")
	}
	if v, has := m["$id"]; has {
		if _, isStr := v.(string); !isStr {
			return nil, schemaErr("$id", "must be a string")
		}
		delete(m, "$id")
	}
	p := &schemaParser{}
	root, err := p.parse(m, "", 0)
	if err != nil {
		return nil, err
	}
	if root.Kind != KindObject {
		return nil, schemaErr("", "the root schema must have type \"object\"")
	}
	canon, err := json.Marshal(root.toMap())
	if err != nil {
		return nil, schemaErr("", "schema cannot be serialized")
	}
	return &Schema{Root: root, canonical: canon}, nil
}

func schemaErr(path, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if path != "" {
		msg = path + ": " + msg
	}
	return NewError(CodeInvalidRequest, "invalid collection schema: %s", msg)
}

type schemaParser struct {
	nodes int
}

var allowedKeywords = map[Kind]map[string]bool{
	KindObject:  {"type": true, "title": true, "description": true, "properties": true, "required": true, "additionalProperties": true},
	KindString:  {"type": true, "title": true, "description": true, "enum": true, "format": true, "minLength": true, "maxLength": true, "pattern": true, "searchable": true},
	KindNumber:  {"type": true, "title": true, "description": true, "enum": true, "minimum": true, "maximum": true},
	KindInteger: {"type": true, "title": true, "description": true, "enum": true, "minimum": true, "maximum": true},
	KindBoolean: {"type": true, "title": true, "description": true},
	KindArray:   {"type": true, "title": true, "description": true, "items": true, "minItems": true, "maxItems": true},
}

func (p *schemaParser) parse(m map[string]any, path string, depth int) (*Node, error) {
	p.nodes++
	if p.nodes > MaxSchemaNodes {
		return nil, schemaErr(path, "schema has more than %d nodes", MaxSchemaNodes)
	}
	typeVal, ok := m["type"].(string)
	if !ok {
		return nil, schemaErr(path, "type is required and must be a string")
	}
	kind := Kind(typeVal)
	allowed, known := allowedKeywords[kind]
	if !known {
		return nil, schemaErr(path, "unsupported type %q", typeVal)
	}
	for k := range m {
		if !allowed[k] {
			return nil, schemaErr(path, "unsupported keyword %q for type %s", k, kind)
		}
	}
	n := &Node{Kind: kind}
	var err error
	if n.Title, err = optString(m, "title", path); err != nil {
		return nil, err
	}
	if n.Description, err = optString(m, "description", path); err != nil {
		return nil, err
	}
	switch kind {
	case KindString:
		err = p.parseString(n, m, path)
	case KindNumber, KindInteger:
		err = p.parseNumber(n, m, path)
	case KindArray:
		err = p.parseArray(n, m, path, depth)
	case KindObject:
		err = p.parseObject(n, m, path, depth)
	case KindBoolean:
	}
	if err != nil {
		return nil, err
	}
	return n, nil
}

func optString(m map[string]any, key, path string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", schemaErr(path, "%s must be a string", key)
	}
	if len(s) > 1024 {
		return "", schemaErr(path, "%s is too long", key)
	}
	return s, nil
}

func optInt(m map[string]any, key, path string, lo, hi int, dst **int) error {
	v, ok := m[key]
	if !ok {
		*dst = nil
		return nil
	}
	num, ok := v.(json.Number)
	if !ok {
		return schemaErr(path, "%s must be an integer", key)
	}
	r, ok := new(big.Rat).SetString(num.String())
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return schemaErr(path, "%s must be an integer", key)
	}
	i := int(r.Num().Int64())
	if i < lo || i > hi {
		return schemaErr(path, "%s must be between %d and %d", key, lo, hi)
	}
	*dst = &i
	return nil
}

func (p *schemaParser) parseString(n *Node, m map[string]any, path string) error {
	var err error
	if n.Format, err = optString(m, "format", path); err != nil {
		return err
	}
	switch n.Format {
	case "", FormatDate, FormatDateTime, FormatEmail:
	default:
		return schemaErr(path, "unsupported format %q (supported: date, date-time, email)", n.Format)
	}
	if err = optInt(m, "minLength", path, 0, 1<<20, &n.MinLength); err != nil {
		return err
	}
	if err = optInt(m, "maxLength", path, 1, 1<<20, &n.MaxLength); err != nil {
		return err
	}
	if n.MinLength != nil && n.MaxLength != nil && *n.MinLength > *n.MaxLength {
		return schemaErr(path, "minLength is greater than maxLength")
	}
	if pat, err := optString(m, "pattern", path); err != nil {
		return err
	} else if pat != "" {
		if len(pat) > MaxPatternLength {
			return schemaErr(path, "pattern is longer than %d characters", MaxPatternLength)
		}
		re, cerr := regexp.Compile(pat)
		if cerr != nil {
			return schemaErr(path, "pattern is not a valid RE2 expression")
		}
		n.Pattern, n.pattern = pat, re
	}
	if v, ok := m["searchable"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return schemaErr(path, "searchable must be a boolean")
		}
		n.Searchable = b
	}
	if v, ok := m["enum"]; ok {
		list, isList := v.([]any)
		if !isList || len(list) == 0 || len(list) > MaxEnumValues {
			return schemaErr(path, "enum must be a non-empty array of at most %d strings", MaxEnumValues)
		}
		seen := make(map[string]bool, len(list))
		for _, item := range list {
			s, isStr := item.(string)
			if !isStr || s == "" || len(s) > 128 || !utf8.ValidString(s) {
				return schemaErr(path, "enum values must be non-empty strings of at most 128 bytes")
			}
			if seen[s] {
				return schemaErr(path, "enum contains duplicate values")
			}
			seen[s] = true
			n.Enum = append(n.Enum, s)
		}
	}
	return nil
}

func (p *schemaParser) parseNumber(n *Node, m map[string]any, path string) error {
	for _, key := range []string{"minimum", "maximum"} {
		v, ok := m[key]
		if !ok {
			continue
		}
		num, isNum := v.(json.Number)
		if !isNum {
			return schemaErr(path, "%s must be a number", key)
		}
		r, ok := new(big.Rat).SetString(num.String())
		if !ok {
			return schemaErr(path, "%s must be a number", key)
		}
		if key == "minimum" {
			n.Minimum = r
		} else {
			n.Maximum = r
		}
	}
	if n.Minimum != nil && n.Maximum != nil && n.Minimum.Cmp(n.Maximum) > 0 {
		return schemaErr(path, "minimum is greater than maximum")
	}
	if v, ok := m["enum"]; ok {
		list, isList := v.([]any)
		if !isList || len(list) == 0 || len(list) > MaxEnumValues {
			return schemaErr(path, "enum must be a non-empty array of at most %d numbers", MaxEnumValues)
		}
		seen := make(map[string]bool, len(list))
		for _, item := range list {
			num, isNum := item.(json.Number)
			if !isNum {
				return schemaErr(path, "enum values must be numbers")
			}
			r, ok := new(big.Rat).SetString(num.String())
			if !ok || (n.Kind == KindInteger && !r.IsInt()) {
				return schemaErr(path, "enum values must match the schema type")
			}
			canon := r.RatString()
			if seen[canon] {
				return schemaErr(path, "enum contains duplicate values")
			}
			seen[canon] = true
			n.Enum = append(n.Enum, canon)
		}
	}
	return nil
}

func (p *schemaParser) parseArray(n *Node, m map[string]any, path string, depth int) error {
	var err error
	if err = optInt(m, "minItems", path, 0, MaxArrayItems, &n.MinItems); err != nil {
		return err
	}
	if err = optInt(m, "maxItems", path, 1, MaxArrayItems, &n.MaxItems); err != nil {
		return err
	}
	if n.MinItems != nil && n.MaxItems != nil && *n.MinItems > *n.MaxItems {
		return schemaErr(path, "minItems is greater than maxItems")
	}
	itemsRaw, ok := m["items"].(map[string]any)
	if !ok {
		return schemaErr(path, "items is required and must be a schema object")
	}
	items, err := p.parse(itemsRaw, path+"[]", depth)
	if err != nil {
		return err
	}
	switch items.Kind {
	case KindString, KindNumber, KindInteger, KindBoolean:
	default:
		return schemaErr(path, "array items must be scalar (string, number, integer or boolean)")
	}
	if items.Searchable {
		return schemaErr(path, "searchable is not supported on array items")
	}
	n.Items = items
	return nil
}

func (p *schemaParser) parseObject(n *Node, m map[string]any, path string, depth int) error {
	if depth > MaxSchemaDepth {
		return schemaErr(path, "objects may be nested at most %d levels", MaxSchemaDepth)
	}
	props, _ := m["properties"].(map[string]any)
	if _, has := m["properties"]; has && props == nil {
		return schemaErr(path, "properties must be an object")
	}
	if len(props) > MaxSchemaProperties {
		return schemaErr(path, "an object may declare at most %d properties", MaxSchemaProperties)
	}
	n.Props = make(map[string]*Node, len(props))
	for name, raw := range props {
		if !FieldNamePattern.MatchString(name) {
			return schemaErr(path, "property name %q must match %s", name, FieldNamePattern.String())
		}
		sub, ok := raw.(map[string]any)
		if !ok {
			return schemaErr(path+"."+name, "property schema must be an object")
		}
		child, err := p.parse(sub, path+"."+name, depth+1)
		if err != nil {
			return err
		}
		if child.Kind == KindObject && depth+1 > MaxSchemaDepth {
			return schemaErr(path+"."+name, "objects may be nested at most %d levels", MaxSchemaDepth)
		}
		n.Props[name] = child
	}
	if v, ok := m["required"]; ok {
		list, isList := v.([]any)
		if !isList {
			return schemaErr(path, "required must be an array of property names")
		}
		seen := map[string]bool{}
		for _, item := range list {
			s, isStr := item.(string)
			if !isStr || n.Props[s] == nil {
				return schemaErr(path, "required must list declared property names")
			}
			if !seen[s] {
				seen[s] = true
				n.Required = append(n.Required, s)
			}
		}
		sort.Strings(n.Required)
	}
	if v, ok := m["additionalProperties"]; ok {
		b, isBool := v.(bool)
		if !isBool {
			return schemaErr(path, "additionalProperties must be a boolean")
		}
		n.Additional = b
	}
	return nil
}

// FieldNamePattern 是字段名规则：小写字母开头，仅含小写字母 / 数字 / 下划线，便于稳定映射到事件与查询。
var FieldNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// toMap 把节点还原为规范化的 map（encoding/json 序列化 map 时键有序，输出确定）。
func (n *Node) toMap() map[string]any {
	out := map[string]any{"type": string(n.Kind)}
	if n.Title != "" {
		out["title"] = n.Title
	}
	if n.Description != "" {
		out["description"] = n.Description
	}
	switch n.Kind {
	case KindString:
		if n.Format != "" {
			out["format"] = n.Format
		}
		if n.MinLength != nil {
			out["minLength"] = *n.MinLength
		}
		if n.MaxLength != nil {
			out["maxLength"] = *n.MaxLength
		}
		if n.Pattern != "" {
			out["pattern"] = n.Pattern
		}
		if len(n.Enum) > 0 {
			out["enum"] = n.Enum
		}
		if n.Searchable {
			out["searchable"] = true
		}
	case KindNumber, KindInteger:
		if n.Minimum != nil {
			out["minimum"] = json.Number(ratText(n.Minimum))
		}
		if n.Maximum != nil {
			out["maximum"] = json.Number(ratText(n.Maximum))
		}
		if len(n.Enum) > 0 {
			nums := make([]json.Number, len(n.Enum))
			for i, e := range n.Enum {
				r, _ := new(big.Rat).SetString(e)
				nums[i] = json.Number(ratText(r))
			}
			out["enum"] = nums
		}
	case KindArray:
		out["items"] = n.Items.toMap()
		if n.MinItems != nil {
			out["minItems"] = *n.MinItems
		}
		if n.MaxItems != nil {
			out["maxItems"] = *n.MaxItems
		}
	case KindObject:
		props := make(map[string]any, len(n.Props))
		for name, c := range n.Props {
			props[name] = c.toMap()
		}
		out["properties"] = props
		if len(n.Required) > 0 {
			out["required"] = n.Required
		}
		out["additionalProperties"] = n.Additional
	case KindBoolean:
	}
	return out
}

// ratText 把有理数写成十进制文本（整数无小数点；小数最多 12 位后裁尾零）。
func ratText(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	s := r.FloatString(12)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// Violation 描述一条记录与 schema 的不符之处：只含字段路径与规则名，绝不回显字段值。
type Violation struct {
	Path string
	Rule string
}

// Error 实现 error。
func (v *Violation) Error() string {
	if v.Path == "" {
		return "record violates the collection schema: " + v.Rule
	}
	return "record violates the collection schema at " + v.Path + ": " + v.Rule
}

// ValidateRecordLenient 只解码（UseNumber）不校验，用于对存量记录回填槽位：
// 存量数据是在旧 schema 下写入并已校验过的，回填不应因新 schema 的收紧而失败。
func (s *Schema) ValidateRecordLenient(raw json.RawMessage) (map[string]any, error) {
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, NewError(CodeSchemaViolation, "record is not valid JSON")
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, NewError(CodeSchemaViolation, "record must be a JSON object")
	}
	return obj, nil
}

// ValidateRecord 校验一条记录的 data（必须是 JSON 对象），返回 *Error（CodeSchemaViolation / CodeRecordTooLarge）。
// 通过时返回按 UseNumber 解码后的对象，供槽位提取复用。
func (s *Schema) ValidateRecord(raw json.RawMessage) (map[string]any, error) {
	if len(raw) > MaxRecordBytes {
		return nil, NewError(CodeRecordTooLarge, "record exceeds %d bytes", MaxRecordBytes)
	}
	if err := checkJSONText(raw); err != nil {
		return nil, err
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, NewError(CodeSchemaViolation, "record is not valid JSON")
	}
	if dec.More() {
		return nil, NewError(CodeSchemaViolation, "record has trailing data")
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, NewError(CodeSchemaViolation, "record must be a JSON object")
	}
	if v := validateNode(s.Root, obj, ""); v != nil {
		return nil, NewError(CodeSchemaViolation, "%s", v.Error())
	}
	return obj, nil
}

func validateNode(n *Node, value any, path string) *Violation {
	switch n.Kind {
	case KindObject:
		obj, ok := value.(map[string]any)
		if !ok {
			return &Violation{path, "type"}
		}
		for name, v := range obj {
			child := n.Props[name]
			if child == nil {
				if !n.Additional {
					return &Violation{joinPath(path, name), "additionalProperties"}
				}
				continue
			}
			if v == nil {
				// 显式 null 等价于缺省，但 required 字段不能为 null。
				continue
			}
			if viol := validateNode(child, v, joinPath(path, name)); viol != nil {
				return viol
			}
		}
		for _, req := range n.Required {
			if v, present := obj[req]; !present || v == nil {
				return &Violation{joinPath(path, req), "required"}
			}
		}
		return nil
	case KindString:
		s, ok := value.(string)
		if !ok {
			return &Violation{path, "type"}
		}
		return validateString(n, s, path)
	case KindNumber, KindInteger:
		num, ok := value.(json.Number)
		if !ok {
			return &Violation{path, "type"}
		}
		return validateNumber(n, num, path)
	case KindBoolean:
		if _, ok := value.(bool); !ok {
			return &Violation{path, "type"}
		}
		return nil
	case KindArray:
		list, ok := value.([]any)
		if !ok {
			return &Violation{path, "type"}
		}
		maxItems := MaxArrayItems
		if n.MaxItems != nil {
			maxItems = *n.MaxItems
		}
		if len(list) > maxItems {
			return &Violation{path, "maxItems"}
		}
		if n.MinItems != nil && len(list) < *n.MinItems {
			return &Violation{path, "minItems"}
		}
		for i, item := range list {
			if item == nil {
				return &Violation{fmt.Sprintf("%s[%d]", path, i), "type"}
			}
			if viol := validateNode(n.Items, item, fmt.Sprintf("%s[%d]", path, i)); viol != nil {
				return viol
			}
		}
		return nil
	}
	return &Violation{path, "type"}
}

func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func validateString(n *Node, s, path string) *Violation {
	if !utf8.ValidString(s) {
		return &Violation{path, "encoding"}
	}
	length := utf8.RuneCountInString(s)
	if n.MinLength != nil && length < *n.MinLength {
		return &Violation{path, "minLength"}
	}
	if n.MaxLength != nil && length > *n.MaxLength {
		return &Violation{path, "maxLength"}
	}
	if len(n.Enum) > 0 {
		found := false
		for _, e := range n.Enum {
			if e == s {
				found = true
				break
			}
		}
		if !found {
			return &Violation{path, "enum"}
		}
	}
	if n.pattern != nil && !n.pattern.MatchString(s) {
		return &Violation{path, "pattern"}
	}
	switch n.Format {
	case FormatDate:
		if _, err := ParseDate(s); err != nil {
			return &Violation{path, "format"}
		}
	case FormatDateTime:
		if _, err := ParseDateTime(s); err != nil {
			return &Violation{path, "format"}
		}
	case FormatEmail:
		if !validEmail(s) {
			return &Violation{path, "format"}
		}
	}
	return nil
}

func validateNumber(n *Node, num json.Number, path string) *Violation {
	r, ok := new(big.Rat).SetString(num.String())
	if !ok {
		return &Violation{path, "type"}
	}
	// 数值槽位是 PostgreSQL numeric：限制数量级与长度，避免超长数字撑爆索引。
	if len(num.String()) > 40 {
		return &Violation{path, "range"}
	}
	if n.Kind == KindInteger && !r.IsInt() {
		return &Violation{path, "type"}
	}
	if n.Minimum != nil && r.Cmp(n.Minimum) < 0 {
		return &Violation{path, "minimum"}
	}
	if n.Maximum != nil && r.Cmp(n.Maximum) > 0 {
		return &Violation{path, "maximum"}
	}
	if len(n.Enum) > 0 {
		canon := r.RatString()
		found := false
		for _, e := range n.Enum {
			if e == canon {
				found = true
				break
			}
		}
		if !found {
			return &Violation{path, "enum"}
		}
	}
	return nil
}

// ParseDate 解析 format=date（YYYY-MM-DD），返回当日 UTC 零点。
func ParseDate(s string) (time.Time, error) {
	if len(s) != len("2006-01-02") {
		return time.Time{}, errors.New("invalid date")
	}
	return time.Parse("2006-01-02", s)
}

// ParseDateTime 解析 format=date-time（RFC 3339），返回 UTC 时间。
func ParseDateTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func validEmail(s string) bool {
	if s == "" || len(s) > 254 || strings.ContainsAny(s, " \t\r\n<>") {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s && strings.Contains(s, "@")
}

// checkJSONText 拒绝 PostgreSQL jsonb 无法存储、或会让「校验所见」与「存储所得」不一致的文本：
// 非法 UTF-8（Go 解码器会静默替换为 U+FFFD，而 jsonb 会报错）、\u0000 转义、孤立的 UTF-16 代理项转义。
// 这些输入若放行，会在写库时以数据库错误暴露为 503，并可被用来绕过基于解码后值的校验。
func checkJSONText(raw []byte) error {
	if !utf8.Valid(raw) {
		return NewError(CodeSchemaViolation, "record must be valid UTF-8")
	}
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		switch c {
		case '"':
			inString = false
		case '\\':
			i++
			if i >= len(raw) {
				return nil // 非法 JSON，交给解码器报错
			}
			if raw[i] != 'u' {
				continue
			}
			r, ok := hex4(raw, i+1)
			if !ok {
				return nil
			}
			i += 4
			switch {
			case r == 0:
				return NewError(CodeSchemaViolation, "record must not contain NUL characters")
			case r >= 0xDC00 && r <= 0xDFFF:
				return NewError(CodeSchemaViolation, "record contains an unpaired UTF-16 surrogate")
			case r >= 0xD800 && r <= 0xDBFF:
				lo, ok := rune(0), false
				if i+6 < len(raw) && raw[i+1] == '\\' && raw[i+2] == 'u' {
					lo, ok = hex4(raw, i+3)
				}
				if !ok || lo < 0xDC00 || lo > 0xDFFF {
					return NewError(CodeSchemaViolation, "record contains an unpaired UTF-16 surrogate")
				}
				i += 6
			}
		}
	}
	return nil
}

func hex4(b []byte, at int) (rune, bool) {
	if at+4 > len(b) {
		return 0, false
	}
	var r rune
	for _, c := range b[at : at+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}
