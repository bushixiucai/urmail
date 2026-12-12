// Package dsl 实现声明式视图 DSL v1（设计 §5.6）的服务端部分：文档校验器、受限表达式求值器与版本协商。
//
// DSL 是平台中立的 JSON 视图描述，**不含 HTML、JS 或任意表达式**；核心渲染器（Web / PWA）读取同一份文档。
// 规范的单一事实源是 sdk/dsl/dsl.schema.json 加上 sdk/dsl/fixtures 夹具；本包与 sdk/dsl/index.ts
// 是两个手写实现，必须对同一批夹具给出相同的 Issue.Code（见 conformance_test.go）。
package dsl

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// CurrentDSL 是核心渲染器支持的 DSL 主版本（文档字段 `dsl`）。
// contracts.CurrentDSL（"1.0.0"）是对应的 SemVer，用于 compatibility.dsl 范围协商。
const CurrentDSL = 1

// Issue 是校验发现的一个问题。Path 是 JSON Pointer（如 /root/children/0/label），Code 是稳定的机器码。
type Issue struct{ Path, Code, Message string }

func (i Issue) String() string { return fmt.Sprintf("%s [%s] %s", i.Path, i.Code, i.Message) }

// 问题码。
const (
	CodeInvalidJSON        = "DSL_INVALID_JSON"
	CodeTooLarge           = "DSL_TOO_LARGE"
	CodeTooDeep            = "DSL_TOO_DEEP"
	CodeTooManyNodes       = "DSL_TOO_MANY_NODES"
	CodeTooManyExprs       = "DSL_TOO_MANY_EXPRS"
	CodeStringTooLong      = "DSL_STRING_TOO_LONG"
	CodeInvalidVersion     = "DSL_INVALID_VERSION"
	CodeUnsupportedVersion = "DSL_UNSUPPORTED_VERSION"
	CodeUnknownNode        = "DSL_UNKNOWN_NODE"
	CodeUnknownAction      = "DSL_UNKNOWN_ACTION"
	CodeMissingProp        = "DSL_MISSING_PROP"
	CodeInvalidProp        = "DSL_INVALID_PROP"
	CodeTooMany            = "DSL_TOO_MANY"
	CodeDuplicateID        = "DSL_DUPLICATE_ID"
	CodeForbiddenKey       = "DSL_FORBIDDEN_KEY"
	CodeForbiddenProp      = "DSL_FORBIDDEN_PROP"
	CodeInvalidExpr        = "DSL_INVALID_EXPR"
	CodeExprScope          = "DSL_EXPR_SCOPE"
	CodeUnknownSource      = "DSL_UNKNOWN_SOURCE"
	CodeUnknownState       = "DSL_UNKNOWN_STATE"
	CodeUnknownForm        = "DSL_UNKNOWN_FORM"
	CodeUnknownCollection  = "DSL_UNKNOWN_COLLECTION"
	CodeUnknownField       = "DSL_UNKNOWN_FIELD"
	CodeFieldNotIndexed    = "DSL_FIELD_NOT_INDEXED"
	CodeUnknownProvider    = "DSL_UNKNOWN_PROVIDER"
	CodeUnknownProviderOp  = "DSL_UNKNOWN_PROVIDER_OP"
	CodeUnknownInvoke      = "DSL_UNKNOWN_INVOKE"
	CodeUnknownSlot        = "DSL_UNKNOWN_SLOT"
	CodeUnknownResource    = "DSL_UNKNOWN_RESOURCE"
	CodeUnsafeURL          = "DSL_UNSAFE_URL"
	CodeLinkUnmarked       = "DSL_LINK_EXTERNAL_UNMARKED"
	CodeRemoteImage        = "DSL_REMOTE_IMAGE"
	CodeMarkdownUnsafe     = "DSL_MARKDOWN_UNSANITIZED"
)

// 文档默认上限与硬上限（调用方可在 ValidateOptions 中调低，但不能超过硬上限）。
const (
	DefaultMaxBytes     = 256 * 1024
	DefaultMaxNodes     = 500
	DefaultMaxDepth     = 16
	DefaultMaxExprs     = 1000
	DefaultMaxStringLen = 20_000

	CeilingMaxBytes     = 1 << 20
	CeilingMaxNodes     = 2000
	CeilingMaxDepth     = 32
	CeilingMaxExprs     = 4000
	CeilingMaxStringLen = 100_000

	// MaxJSONDepth 是原始 JSON 的括号嵌套上限，在解码前以线性扫描检查。
	MaxJSONDepth = 128
)

// FieldInfo 描述集合的一个字段。
type FieldInfo struct {
	// Type 是 schema 类型：string / number / integer / boolean / array。
	Type string
	// Indexed 为 true 表示字段在 indexes[] 中声明，可用于过滤、排序、分组与聚合。
	Indexed bool
}

// CollectionInfo 描述一个已声明的集合。系统字段（_created_at / _updated_at / _visibility / _owner）总是可用。
type CollectionInfo struct {
	Fields map[string]FieldInfo
}

// ProviderInfo 描述一个已声明、可被视图调用的 Provider 契约。
type ProviderInfo struct {
	// Ops 是允许的操作名；为空表示不限制操作名（仍须是合法标识符）。
	Ops []string
}

// ValidateOptions 是校验上下文。引用类校验默认严格：集合、Provider、插槽、导出与资源集合为 nil 等价于「一个也没有」，
// 视图引用任何未声明的对象都会被拒绝。仅做结构校验（如控制台草稿预览）时设置 SkipRefChecks。
type ValidateOptions struct {
	// KnownCollections 是应用已声明的集合（名称 → 字段）。
	KnownCollections map[string]CollectionInfo
	// Providers 是应用已声明的可调用 Provider 契约（契约 ID 如 "cap:crm.lookup@1" → 允许的操作）。
	Providers map[string]ProviderInfo
	// AllowedSlots 是文档 `slot` 允许的挂载位置。
	AllowedSlots []string
	// KnownExports 与 KnownUIActions 是 invoke 动作可调用的应用导出与 on_ui_action 名称。
	KnownExports   map[string]bool
	KnownUIActions map[string]bool
	// ApprovedResources 是 image 节点允许引用的已批准内置资源 ID。
	ApprovedResources map[string]bool
	// SkipRefChecks 为 true 时跳过上面所有「引用是否已声明」的校验（结构、表达式、内容安全仍然执行）。
	SkipRefChecks bool

	// 规模上限；0 取默认值，超过硬上限按硬上限处理。
	MaxBytes     int
	MaxNodes     int
	MaxDepth     int
	MaxExprs     int
	MaxStringLen int
}

func clampLimit(v, def, ceiling int) int {
	if v <= 0 {
		return def
	}
	if v > ceiling {
		return ceiling
	}
	return v
}

// IsDegradable 报告 issues 是否只包含 DSL_UNKNOWN_NODE（文档仅因含有当前渲染器未知的节点类型而不合规）。
// 渲染器据此可把整份文档按「降级」处理：未知节点渲染为「当前版本不支持此视图」卡片，其余内容照常显示。
// 安装 / 导入路径仍应拒绝任何 issue。
func IsDegradable(issues []Issue) bool {
	if len(issues) == 0 {
		return false
	}
	for _, i := range issues {
		if i.Code != CodeUnknownNode {
			return false
		}
	}
	return true
}

// SupportsDSL 判断核心渲染器版本（contracts.CurrentDSL）是否满足 compatibility.dsl 范围表达式。
// 空串表示应用没有 DSL 要求，视为支持；范围不合法视为不支持。
func SupportsDSL(rangeExpr string) bool {
	if isBlank(rangeExpr) {
		return true
	}
	if contracts.CurrentDSL == "" {
		return false
	}
	ok, err := contracts.MatchRange(contracts.CurrentDSL, rangeExpr)
	return err == nil && ok
}

func isBlank(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			return false
		}
	}
	return true
}

// ValidateDocument 校验一份视图文档，返回全部发现的问题（顺序稳定：先按文档遍历顺序）；空切片表示合法。
//
// 校验永远不会 panic，也不会因对抗性输入（巨大体积、深层嵌套、海量节点、原型污染键）而消耗不受控的资源：
// 先做体积与括号深度的线性预检，再解码，再按节点 / 表达式 / 字符串上限遍历。
func ValidateDocument(doc json.RawMessage, opts ValidateOptions) []Issue {
	maxBytes := clampLimit(opts.MaxBytes, DefaultMaxBytes, CeilingMaxBytes)
	if len(doc) > maxBytes {
		return []Issue{{"", CodeTooLarge, fmt.Sprintf("document is %d bytes, limit is %d", len(doc), maxBytes)}}
	}
	if d := jsonDepth(doc); d > MaxJSONDepth {
		return []Issue{{"", CodeTooDeep, fmt.Sprintf("JSON nesting exceeds %d levels", MaxJSONDepth)}}
	}
	var root any
	if err := json.Unmarshal(doc, &root); err != nil {
		return []Issue{{"", CodeInvalidJSON, "document is not valid JSON"}}
	}
	v := &validator{
		opts:         opts,
		maxNodes:     clampLimit(opts.MaxNodes, DefaultMaxNodes, CeilingMaxNodes),
		maxDepth:     clampLimit(opts.MaxDepth, DefaultMaxDepth, CeilingMaxDepth),
		maxExprs:     clampLimit(opts.MaxExprs, DefaultMaxExprs, CeilingMaxExprs),
		maxStringLen: clampLimit(opts.MaxStringLen, DefaultMaxStringLen, CeilingMaxStringLen),
		ids:          map[string]bool{},
	}
	v.document(root)
	return v.issues
}

// jsonDepth 以线性扫描估计 JSON 括号嵌套深度（正确跳过字符串与转义）。
func jsonDepth(b []byte) int {
	depth, maxDepth := 0, 0
	inStr, esc := false, false
	for _, c := range b {
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				maxDepth = depth
			}
		case '}', ']':
			depth--
		}
	}
	return maxDepth
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
