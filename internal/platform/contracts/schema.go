package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// 本文件实现契约描述符使用的 JSON Schema 最小子集校验器。
//
// 描述符的 declaration_schema 用于校验应用在 providers.ext[契约 ID] 中声明的内容，
// 事件的 schema 用于约束 events_published 的载荷描述。核心不引入第三方 JSON Schema 库，
// 仅支持下列关键字，遇到未知关键字一律忽略（与「契约 2.x 内只增不删」一致），
// 因此**不能**依赖本校验器拒绝未支持的关键字：
//
//	type（object/array/string/number/integer/boolean/null，可为数组）、
//	properties、required、additionalProperties（仅 bool）、items（单个 schema）、
//	enum、const、minLength/maxLength、pattern、minimum/maximum、minItems/maxItems。
//
// 校验有深度与节点数上限，避免恶意嵌套造成资源耗尽。

const (
	maxSchemaDepth    = 16
	maxSchemaBytes    = 64 << 10
	maxSchemaPatternN = 256
)

// ErrSchemaViolation 表示实例不满足 schema。
var ErrSchemaViolation = errors.New("contracts: schema violation")

// ValidateSchemaDocument 检查 schema 本身是否是合法的 JSON 对象并且体积受限。
func ValidateSchemaDocument(schema json.RawMessage) error {
	trimmed := bytes.TrimSpace(schema)
	if len(trimmed) == 0 {
		return errors.New("schema is empty")
	}
	if len(trimmed) > maxSchemaBytes {
		return fmt.Errorf("schema exceeds %d bytes", maxSchemaBytes)
	}
	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err != nil || doc == nil {
		return errors.New("schema must be a JSON object")
	}
	return checkSchemaNode(doc, 0)
}

func checkSchemaNode(node map[string]any, depth int) error {
	if depth > maxSchemaDepth {
		return fmt.Errorf("schema nesting exceeds %d levels", maxSchemaDepth)
	}
	if pat, ok := node["pattern"].(string); ok {
		if len(pat) > maxSchemaPatternN {
			return fmt.Errorf("schema pattern exceeds %d bytes", maxSchemaPatternN)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return fmt.Errorf("schema pattern %q: %w", pat, err)
		}
	}
	if props, ok := node["properties"].(map[string]any); ok {
		for name, raw := range props {
			child, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("schema property %q must be an object", name)
			}
			if err := checkSchemaNode(child, depth+1); err != nil {
				return err
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		if err := checkSchemaNode(items, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// ValidateAgainstSchema 用最小子集校验 instance（JSON 文本）是否满足 schema。
func ValidateAgainstSchema(schema, instance json.RawMessage) error {
	if err := ValidateSchemaDocument(schema); err != nil {
		return err
	}
	var root map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(schema), &root); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(instance)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return fmt.Errorf("%w: instance is not valid JSON: %w", ErrSchemaViolation, err)
	}
	return validateValue(root, value, "$", 0)
}

func violation(path, format string, args ...any) error {
	return fmt.Errorf("%w: %s %s", ErrSchemaViolation, path, fmt.Sprintf(format, args...))
}

func validateValue(schema map[string]any, value any, path string, depth int) error {
	if depth > maxSchemaDepth {
		return violation(path, "nesting exceeds %d levels", maxSchemaDepth)
	}
	if want, ok := schema["const"]; ok && !jsonEqual(want, value) {
		return violation(path, "must equal the declared constant")
	}
	if list, ok := schema["enum"].([]any); ok {
		matched := false
		for _, candidate := range list {
			if jsonEqual(candidate, value) {
				matched = true
				break
			}
		}
		if !matched {
			return violation(path, "is not one of the allowed values")
		}
	}
	if err := checkType(schema["type"], value, path); err != nil {
		return err
	}
	switch v := value.(type) {
	case string:
		return validateString(schema, v, path)
	case json.Number:
		return validateNumber(schema, v, path)
	case []any:
		return validateArray(schema, v, path, depth)
	case map[string]any:
		return validateObject(schema, v, path, depth)
	}
	return nil
}

func checkType(raw any, value any, path string) error {
	if raw == nil {
		return nil
	}
	var types []string
	switch t := raw.(type) {
	case string:
		types = []string{t}
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok {
				types = append(types, s)
			}
		}
	}
	if len(types) == 0 {
		return nil
	}
	for _, t := range types {
		if matchesType(t, value) {
			return nil
		}
	}
	return violation(path, "must be of type %s", strings.Join(types, "|"))
}

func matchesType(t string, value any) bool {
	switch t {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "integer":
		n, ok := value.(json.Number)
		if !ok {
			return false
		}
		f, err := n.Float64()
		return err == nil && f == math.Trunc(f) && !math.IsInf(f, 0)
	default:
		// 未知类型名按「无法判定」处理为通过，保持只增不删的前向兼容。
		return true
	}
}

func validateString(schema map[string]any, s, path string) error {
	n := len([]rune(s))
	if minLen, ok := numberKeyword(schema, "minLength"); ok && float64(n) < minLen {
		return violation(path, "is shorter than minLength %v", minLen)
	}
	if maxLen, ok := numberKeyword(schema, "maxLength"); ok && float64(n) > maxLen {
		return violation(path, "is longer than maxLength %v", maxLen)
	}
	if pat, ok := schema["pattern"].(string); ok {
		re, err := regexp.Compile(pat)
		if err != nil {
			return violation(path, "has an invalid schema pattern")
		}
		if !re.MatchString(s) {
			return violation(path, "does not match pattern")
		}
	}
	return nil
}

func validateNumber(schema map[string]any, n json.Number, path string) error {
	f, err := n.Float64()
	if err != nil {
		return violation(path, "is not a finite number")
	}
	if minVal, ok := numberKeyword(schema, "minimum"); ok && f < minVal {
		return violation(path, "is below minimum %v", minVal)
	}
	if maxVal, ok := numberKeyword(schema, "maximum"); ok && f > maxVal {
		return violation(path, "is above maximum %v", maxVal)
	}
	return nil
}

func validateArray(schema map[string]any, items []any, path string, depth int) error {
	if minItems, ok := numberKeyword(schema, "minItems"); ok && float64(len(items)) < minItems {
		return violation(path, "has fewer than %v items", minItems)
	}
	if maxItems, ok := numberKeyword(schema, "maxItems"); ok && float64(len(items)) > maxItems {
		return violation(path, "has more than %v items", maxItems)
	}
	if itemSchema, ok := schema["items"].(map[string]any); ok {
		for i, item := range items {
			if err := validateValue(itemSchema, item, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateObject(schema map[string]any, obj map[string]any, path string, depth int) error {
	if required, ok := schema["required"].([]any); ok {
		for _, raw := range required {
			name, ok := raw.(string)
			if !ok {
				continue
			}
			if _, present := obj[name]; !present {
				return violation(path, "is missing required property %q", name)
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	names := make([]string, 0, len(obj))
	for name := range obj {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw, declared := props[name]
		if !declared {
			if allowed, ok := schema["additionalProperties"].(bool); ok && !allowed {
				return violation(path, "has unexpected property %q", name)
			}
			continue
		}
		child, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if err := validateValue(child, obj[name], path+"."+name, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func numberKeyword(schema map[string]any, key string) (float64, bool) {
	switch v := schema[key].(type) {
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(normalizeJSON(a))
	bb, errB := json.Marshal(normalizeJSON(b))
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

// normalizeJSON 将 json.Number 与 float64 统一，使 schema（float64）与实例（json.Number）可比较。
func normalizeJSON(v any) any {
	switch t := v.(type) {
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizeJSON(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = normalizeJSON(item)
		}
		return out
	default:
		return v
	}
}
