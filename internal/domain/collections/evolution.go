package collections

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// CheckEvolution 校验 next 相对 prev 是否是纯增量演进（EX-12）。
// 破坏性变更会使存量记录或既有读写方失效，一律拒绝，错误码 CodeBreakingChange，
// 消息列出全部（最多 8 条）违规点。允许的变更：
//   - 新增可选字段；schema 之外的 title / description / searchable 调整
//   - 放宽约束（enum 增值、上界放大、下界缩小、移除 pattern、required 移除）
//   - additionalProperties 由 false 改 true
//   - 新增索引、删除索引、新增可见性模式、调整配额与保留期
//
// schema 内容有变化时必须提升 schema_version。
func CheckEvolution(prev, next *Collection) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if next.SchemaVersion < prev.SchemaVersion {
		add("schema_version decreased from %d to %d", prev.SchemaVersion, next.SchemaVersion)
	}
	schemaChanged := string(prev.Schema.Canonical()) != string(next.Schema.Canonical())
	if schemaChanged && next.SchemaVersion == prev.SchemaVersion {
		// 先看是否真有语义变化（仅 searchable / 文案变化不要求提升版本）。
		if !semanticallyEqual(prev.Schema.Root, next.Schema.Root) {
			add("the schema changed but schema_version is still %d; bump schema_version", prev.SchemaVersion)
		}
	}
	compareNode(prev.Schema.Root, next.Schema.Root, "", add)

	nextVis := map[Visibility]bool{}
	for _, v := range next.Visibility {
		nextVis[v] = true
	}
	for _, v := range prev.Visibility {
		if !nextVis[v] {
			add("visibility mode %q was removed", v)
		}
	}

	prevIdx := map[string]IndexDecl{}
	for _, ix := range prev.Indexes {
		prevIdx[ix.Name] = ix
	}
	for _, ix := range next.Indexes {
		if !ix.Unique {
			continue
		}
		old, existed := prevIdx[ix.Name]
		if existed && old.Unique && strings.Join(old.Fields, ",") == strings.Join(ix.Fields, ",") {
			continue
		}
		add("unique index %q cannot be added to an existing collection", ix.Name)
	}

	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	if len(problems) > 8 {
		problems = append(problems[:8], fmt.Sprintf("and %d more", len(problems)-8))
	}
	return NewError(CodeBreakingChange, "collection %s has breaking schema changes: %s", next.Name, strings.Join(problems, "; "))
}

func semanticallyEqual(a, b *Node) bool {
	return string(stripAnnotations(a)) == string(stripAnnotations(b))
}

func stripAnnotations(n *Node) []byte {
	m, _ := json.Marshal(cloneWithoutAnnotations(n).toMap())
	return m
}

func cloneWithoutAnnotations(n *Node) *Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Title, c.Description, c.Searchable = "", "", false
	c.Items = cloneWithoutAnnotations(n.Items)
	if n.Props != nil {
		c.Props = make(map[string]*Node, len(n.Props))
		for k, v := range n.Props {
			c.Props[k] = cloneWithoutAnnotations(v)
		}
	}
	return &c
}

func compareNode(prev, next *Node, path string, add func(string, ...any)) {
	label := path
	if label == "" {
		label = "(root)"
	}
	if prev.Kind != next.Kind {
		add("%s: type changed from %s to %s", label, prev.Kind, next.Kind)
		return
	}
	switch prev.Kind {
	case KindObject:
		for name, old := range prev.Props {
			cur, ok := next.Props[name]
			if !ok {
				add("%s: property was removed", joinPath(path, name))
				continue
			}
			compareNode(old, cur, joinPath(path, name), add)
		}
		prevReq := map[string]bool{}
		for _, r := range prev.Required {
			prevReq[r] = true
		}
		for _, r := range next.Required {
			if !prevReq[r] {
				add("%s: field became required", joinPath(path, r))
			}
		}
		if prev.Additional && !next.Additional {
			add("%s: additionalProperties changed from true to false", label)
		}
	case KindString:
		if prev.Format != next.Format {
			add("%s: format changed from %q to %q", label, prev.Format, next.Format)
		}
		if next.MinLength != nil && (prev.MinLength == nil || *next.MinLength > *prev.MinLength) {
			add("%s: minLength was tightened", label)
		}
		if next.MaxLength != nil && (prev.MaxLength == nil || *next.MaxLength < *prev.MaxLength) {
			add("%s: maxLength was tightened", label)
		}
		if next.Pattern != "" && next.Pattern != prev.Pattern {
			add("%s: pattern was added or changed", label)
		}
		compareEnum(prev, next, label, add)
	case KindNumber, KindInteger:
		if next.Minimum != nil && (prev.Minimum == nil || next.Minimum.Cmp(prev.Minimum) > 0) {
			add("%s: minimum was tightened", label)
		}
		if next.Maximum != nil && (prev.Maximum == nil || next.Maximum.Cmp(prev.Maximum) < 0) {
			add("%s: maximum was tightened", label)
		}
		compareEnum(prev, next, label, add)
	case KindArray:
		if next.MinItems != nil && (prev.MinItems == nil || *next.MinItems > *prev.MinItems) {
			add("%s: minItems was tightened", label)
		}
		if next.MaxItems != nil && (prev.MaxItems == nil || *next.MaxItems < *prev.MaxItems) {
			add("%s: maxItems was tightened", label)
		}
		compareNode(prev.Items, next.Items, path+"[]", add)
	case KindBoolean:
	}
}

func compareEnum(prev, next *Node, label string, add func(string, ...any)) {
	if len(next.Enum) == 0 {
		return
	}
	if len(prev.Enum) == 0 {
		add("%s: an enum constraint was added", label)
		return
	}
	have := map[string]bool{}
	for _, e := range next.Enum {
		have[e] = true
	}
	for _, e := range prev.Enum {
		if !have[e] {
			add("%s: enum value was removed", label)
			return
		}
	}
}
