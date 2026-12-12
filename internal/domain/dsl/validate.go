package dsl

import (
	"fmt"
	"math"
	"strings"
)

// 容器与列表的数量上限（DSL v1 固定值，TS 侧同值）。
const (
	maxIssues          = 200
	maxChildren        = 50
	maxTabs            = 12
	maxColumns         = 20
	maxFormFields      = 50
	maxOptions         = 100
	maxMenuItems       = 20
	maxActionsPerList  = 8
	maxActionDepth     = 4
	maxStateKeys       = 32
	maxSources         = 16
	maxStaticItems     = 200
	maxParams          = 16
	maxFilters         = 16
	maxInValues        = 100
	maxSortKeys        = 2
	maxGroupBy         = 2
	maxAggregates      = 8
	maxSeries          = 4
	maxBoardColumns    = 12
	maxDetailFields    = 30
	maxCardActions     = 4
	maxLimit           = 200
	maxIdentLen        = 64
	maxTitleLen        = 200
	maxCollectionLen   = 64
	maxContractLen     = 128
	maxFieldPathLen    = 64
	maxStateValueDepth = 8
)

// 节点与动作的白名单类型（DSL v1）。
var nodeTypes = map[string]bool{
	"stack": true, "grid": true, "tabs": true, "split": true, "card": true, "section": true,
	"list": true, "table": true, "detail": true, "stat": true, "chart": true, "board": true, "timeline": true,
	"form": true,
	"text": true, "markdown": true, "badge": true, "link": true, "divider": true, "empty": true, "alert": true, "image": true,
	"button": true, "menu": true,
}

// NodeTypes 返回 DSL v1 全部节点类型（排序后），供 schema 一致性测试与文档使用。
func NodeTypes() []string { return sortedKeys(nodeTypes) }

// ActionTypes 返回 DSL v1 全部动作类型。
func ActionTypes() []string {
	return []string{"navigate", "open_dialog", "submit_form", "invoke", "notify", "set_state", "open_composer"}
}

// 文档中禁止出现的属性名（小写比较）：DSL 不含 HTML / JS / 任意样式。
var forbiddenProps = map[string]bool{
	"html": true, "innerhtml": true, "outerhtml": true, "dangerouslysetinnerhtml": true,
	"script": true, "js": true, "javascript": true, "eval": true, "function": true, "code": true,
	"onclick": true, "onload": true, "onerror": true, "onchange": true, "onsubmit": true,
	"style": true, "css": true, "class": true, "classname": true, "srcdoc": true, "iframe": true,
}

// open_composer 上禁止的「自动发送」类属性。
var forbiddenComposerProps = map[string]bool{"send": true, "auto_send": true, "send_now": true, "autosend": true}

var (
	enumGap       = []string{"none", "sm", "md", "lg"}
	enumAlign     = []string{"start", "center", "end", "stretch"}
	enumTone      = []string{"neutral", "info", "success", "warning", "danger"}
	enumFormat    = []string{"text", "number", "date", "datetime", "badge", "boolean"}
	enumColAlign  = []string{"start", "center", "end"}
	enumFieldType = []string{"text", "textarea", "number", "select", "multiselect", "date", "datetime", "checkbox", "member", "contact", "mail_ref", "markdown"}
	enumResource  = []string{"tasks", "notes", "calendar", "contacts", "directory"}
	enumFilterOp  = []string{"eq", "in", "range", "prefix", "contains"}
	enumAggFn     = []string{"count", "sum", "min", "max", "avg"}
)

type scope struct {
	row  bool // row 根可用
	data bool // data 根可用
}

type sourceInfo struct {
	kind       string
	collection string
}

type formInfo struct {
	fields map[string]bool
}

type validator struct {
	opts         ValidateOptions
	issues       []Issue
	maxNodes     int
	maxDepth     int
	maxExprs     int
	maxStringLen int

	nodes, exprs int
	over         bool
	ids          map[string]bool
	state        map[string]bool
	sources      map[string]sourceInfo
	forms        map[string]formInfo
}

func (v *validator) add(path, code, format string, args ...any) {
	if len(v.issues) >= maxIssues {
		return
	}
	v.issues = append(v.issues, Issue{Path: path, Code: code, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) refChecks() bool { return !v.opts.SkipRefChecks }

func esc(seg string) string {
	if !strings.ContainsAny(seg, "~/") {
		return seg
	}
	return strings.ReplaceAll(strings.ReplaceAll(seg, "~", "~0"), "/", "~1")
}

func idx(path string, i int) string { return fmt.Sprintf("%s/%d", path, i) }

// ---- 文档 ----

func (v *validator) document(rootVal any) {
	m, ok := rootVal.(map[string]any)
	if !ok {
		v.add("", CodeInvalidProp, "document must be a JSON object")
		return
	}
	v.scanKeys(rootVal, "")

	// 版本。
	ver, present := m["dsl"]
	f, isNum := ver.(float64)
	switch {
	case !present:
		v.add("/dsl", CodeInvalidVersion, "dsl is required")
		return
	case !isNum || f != math.Trunc(f) || f < 1:
		v.add("/dsl", CodeInvalidVersion, "dsl must be a positive integer")
		return
	case f > CurrentDSL:
		v.add("/dsl", CodeUnsupportedVersion, "dsl %d is newer than the supported version %d", int(f), CurrentDSL)
		return
	}

	if t, ok := m["title"]; ok {
		v.literalString("/title", t, maxTitleLen)
	}
	if s, ok := m["slot"]; ok {
		if str, ok := s.(string); !ok || !validDotted(str, 96) {
			v.add("/slot", CodeInvalidProp, "slot must be a slot name such as mail.reading.sidebar")
		} else if v.refChecks() && !containsString(v.opts.AllowedSlots, str) {
			v.add("/slot", CodeUnknownSlot, "slot %q is not available to this application", str)
		}
	}

	v.declareState(m["state"], m["state"] != nil)
	v.declareSources(m["data"])

	rootNode, ok := m["root"]
	if !ok {
		v.add("/root", CodeMissingProp, "root is required")
		return
	}
	v.collectForms(rootNode, 0)
	v.node("/root", rootNode, 1, scope{data: true})
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// scanKeys 在整份文档（含静态数据与状态初值）中查找原型污染键。
func (v *validator) scanKeys(val any, path string) {
	switch x := val.(type) {
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if IsForbiddenKey(k) {
				v.add(path+"/"+esc(k), CodeForbiddenKey, "key %q is not allowed", k)
			}
			v.scanKeys(x[k], path+"/"+esc(k))
		}
	case []any:
		for i, e := range x {
			v.scanKeys(e, idx(path, i))
		}
	}
}

func (v *validator) declareState(val any, present bool) {
	if !present {
		v.state = map[string]bool{}
		return
	}
	m, ok := val.(map[string]any)
	if !ok {
		v.add("/state", CodeInvalidProp, "state must be an object")
		v.state = map[string]bool{}
		return
	}
	if len(m) > maxStateKeys {
		v.add("/state", CodeTooMany, "state declares %d keys, limit is %d", len(m), maxStateKeys)
	}
	v.state = map[string]bool{}
	for _, k := range sortedKeys(m) {
		if !validIdent(k) {
			v.add("/state/"+esc(k), CodeInvalidProp, "state key %q is not a valid identifier", k)
			continue
		}
		v.state[k] = true
		v.checkPlainValue("/state/"+esc(k), m[k], 0)
	}
}

// checkPlainValue 检查静态 JSON 值：字符串长度与（状态初值的）深度。
func (v *validator) checkPlainValue(path string, val any, depth int) {
	switch x := val.(type) {
	case string:
		if len(x) > v.maxStringLen {
			v.add(path, CodeStringTooLong, "string exceeds %d bytes", v.maxStringLen)
		}
	case []any:
		if depth >= maxStateValueDepth {
			v.add(path, CodeTooDeep, "value nesting exceeds %d", maxStateValueDepth)
			return
		}
		for i, e := range x {
			v.checkPlainValue(idx(path, i), e, depth+1)
		}
	case map[string]any:
		if depth >= maxStateValueDepth {
			v.add(path, CodeTooDeep, "value nesting exceeds %d", maxStateValueDepth)
			return
		}
		for _, k := range sortedKeys(x) {
			v.checkPlainValue(path+"/"+esc(k), x[k], depth+1)
		}
	}
}

// collectForms 预扫 root 子树，登记所有 form 节点的 id 与字段名，供 submit_form 引用检查。
func (v *validator) collectForms(val any, depth int) {
	if depth > CeilingMaxDepth*3 {
		return
	}
	switch x := val.(type) {
	case map[string]any:
		if t, _ := x["type"].(string); t == "form" {
			if id, ok := x["id"].(string); ok && validIdent(id) {
				fi := formInfo{fields: map[string]bool{}}
				if fs, ok := x["fields"].([]any); ok {
					for _, f := range fs {
						if fm, ok := f.(map[string]any); ok {
							if name, ok := fm["name"].(string); ok {
								fi.fields[name] = true
							}
						}
					}
				}
				if v.forms == nil {
					v.forms = map[string]formInfo{}
				}
				v.forms[id] = fi
			}
		}
		for _, k := range sortedKeys(x) {
			v.collectForms(x[k], depth+1)
		}
	case []any:
		for _, e := range x {
			v.collectForms(e, depth+1)
		}
	}
}

// ---- 基础类型辅助 ----

func validIdent(s string) bool {
	if s == "" || len(s) > maxIdentLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && ((c >= '0' && c <= '9') || c == '-'))
		if !ok {
			return false
		}
	}
	return !IsForbiddenKey(s)
}

// validDotted 校验形如 mail.reading.sidebar / cap:crm.lookup@1 的名称（小写字母、数字、._:@-）。
func validDotted(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '@' || c == '-'
		if !ok {
			return false
		}
	}
	return s[0] != '.' && s[len(s)-1] != '.' && !strings.Contains(s, "..")
}

func (v *validator) literalString(path string, val any, maxLen int) (string, bool) {
	s, ok := val.(string)
	if !ok {
		v.add(path, CodeInvalidProp, "expected a string")
		return "", false
	}
	if maxLen <= 0 || maxLen > v.maxStringLen {
		maxLen = v.maxStringLen
	}
	if len(s) > maxLen {
		v.add(path, CodeStringTooLong, "string exceeds %d bytes", maxLen)
		return s, false
	}
	return s, true
}

func (v *validator) enumValue(path string, val any, set []string) (string, bool) {
	s, ok := val.(string)
	if !ok || !containsString(set, s) {
		v.add(path, CodeInvalidProp, "must be one of: %s", strings.Join(set, ", "))
		return "", false
	}
	return s, true
}

func (v *validator) optEnum(path string, m map[string]any, key string, set []string) string {
	val, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.enumValue(path+"/"+key, val, set)
	return s
}

func (v *validator) reqEnum(path string, m map[string]any, key string, set []string) string {
	val, ok := m[key]
	if !ok {
		v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		return ""
	}
	s, _ := v.enumValue(path+"/"+key, val, set)
	return s
}

func (v *validator) optBool(path string, m map[string]any, key string) {
	if val, ok := m[key]; ok {
		if _, isBool := val.(bool); !isBool {
			v.add(path+"/"+key, CodeInvalidProp, "%s must be a boolean", key)
		}
	}
}

func (v *validator) optInt(path string, m map[string]any, key string, minVal, maxVal int) {
	val, ok := m[key]
	if !ok {
		return
	}
	f, isNum := val.(float64)
	if !isNum || f != math.Trunc(f) || f < float64(minVal) || f > float64(maxVal) {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be an integer in %d..%d", key, minVal, maxVal)
	}
}

// object 取出对象属性；缺失或类型不对时报告。
func (v *validator) object(path string, m map[string]any, key string, required bool) map[string]any {
	val, ok := m[key]
	if !ok {
		if required {
			v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		}
		return nil
	}
	o, isObj := val.(map[string]any)
	if !isObj {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be an object", key)
		return nil
	}
	v.checkForbiddenProps(path+"/"+key, o)
	return o
}

// array 取出数组属性并检查元素个数。
func (v *validator) array(path string, m map[string]any, key string, required bool, minLen, maxLen int) []any {
	val, ok := m[key]
	if !ok {
		if required {
			v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		}
		return nil
	}
	a, isArr := val.([]any)
	if !isArr {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be an array", key)
		return nil
	}
	if len(a) < minLen {
		v.add(path+"/"+key, CodeInvalidProp, "%s needs at least %d item(s)", key, minLen)
	}
	if len(a) > maxLen {
		v.add(path+"/"+key, CodeTooMany, "%s has %d items, limit is %d", key, len(a), maxLen)
		return a[:maxLen]
	}
	return a
}

func (v *validator) checkForbiddenProps(path string, m map[string]any) {
	for _, k := range sortedKeys(m) {
		if forbiddenProps[asciiMap(k, false)] {
			v.add(path+"/"+esc(k), CodeForbiddenProp, "property %q is not allowed: the DSL carries no HTML, script or styling", k)
		}
	}
}

// ---- 表达式与 Dyn ----

type lit uint8

const (
	litString lit = iota
	litBool
	litNumber
	litScalar
)

// dyn 校验一个「字面量或 {"$expr": "..."}」值。
func (v *validator) dyn(path string, val any, kind lit, sc scope) {
	if m, ok := val.(map[string]any); ok {
		e, has := m["$expr"]
		s, isStr := e.(string)
		if !has || len(m) != 1 || !isStr {
			v.add(path, CodeInvalidProp, `expected a literal or {"$expr": "<expression>"}`)
			return
		}
		v.expr(path+"/$expr", s, sc)
		return
	}
	switch kind {
	case litString:
		v.literalString(path, val, 0)
	case litBool:
		if _, ok := val.(bool); !ok {
			v.add(path, CodeInvalidProp, "expected a boolean or an expression")
		}
	case litNumber:
		if _, ok := val.(float64); !ok {
			v.add(path, CodeInvalidProp, "expected a number or an expression")
		}
	default:
		switch x := val.(type) {
		case nil, bool, float64:
		case string:
			v.literalString(path, x, 0)
		default:
			v.add(path, CodeInvalidProp, "expected a scalar literal or an expression")
		}
	}
}

func (v *validator) reqDyn(path string, m map[string]any, key string, kind lit, sc scope) {
	val, ok := m[key]
	if !ok {
		v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		return
	}
	v.dyn(path+"/"+key, val, kind, sc)
}

func (v *validator) optDyn(path string, m map[string]any, key string, kind lit, sc scope) {
	if val, ok := m[key]; ok {
		v.dyn(path+"/"+key, val, kind, sc)
	}
}

func (v *validator) expr(path, src string, sc scope) {
	v.exprs++
	if v.exprs > v.maxExprs {
		if v.exprs == v.maxExprs+1 {
			v.add(path, CodeTooManyExprs, "document exceeds %d expressions", v.maxExprs)
		}
		return
	}
	n, err := parseExpr(src)
	if err != nil {
		v.add(path, CodeInvalidExpr, "%s: %s", err.Code, err.Message)
		return
	}
	var refs []exprRef
	collectRefs(n, &refs)
	for _, r := range refs {
		switch r.root {
		case RootRow:
			if !sc.row {
				v.add(path, CodeExprScope, "`row` is only available inside list, table, board, timeline, detail and chart templates")
			}
		case RootData:
			if !sc.data {
				v.add(path, CodeExprScope, "`data` is not available in data source declarations")
			} else if r.first != "" && v.sources != nil {
				if _, ok := v.sources[r.first]; !ok {
					v.add(path, CodeUnknownSource, "data source %q is not declared", r.first)
				}
			}
		case RootState:
			if r.first != "" && !v.state[r.first] {
				v.add(path, CodeUnknownState, "state key %q is not declared", r.first)
			}
		}
	}
}

// ---- 数据源 ----

func (v *validator) declareSources(val any) {
	v.sources = map[string]sourceInfo{}
	if val == nil {
		return
	}
	m, ok := val.(map[string]any)
	if !ok {
		v.add("/data", CodeInvalidProp, "data must be an object")
		return
	}
	if len(m) > maxSources {
		v.add("/data", CodeTooMany, "data declares %d sources, limit is %d", len(m), maxSources)
	}
	// 先登记名字，再逐个校验（校验不依赖其它数据源，登记顺序无关）。
	names := sortedKeys(m)
	for _, name := range names {
		if !validIdent(name) {
			v.add("/data/"+esc(name), CodeInvalidProp, "data source name %q is not a valid identifier", name)
			continue
		}
		src, isObj := m[name].(map[string]any)
		if !isObj {
			v.add("/data/"+name, CodeInvalidProp, "data source must be an object")
			continue
		}
		info := v.source("/data/"+name, src)
		v.sources[name] = info
	}
}

func (v *validator) source(path string, m map[string]any) sourceInfo {
	v.checkForbiddenProps(path, m)
	sc := scope{}
	kind := v.reqEnum(path, m, "kind", []string{"collection", "provider", "workspace", "static"})
	info := sourceInfo{kind: kind}
	switch kind {
	case "collection":
		info.collection = v.collectionSource(path, m, sc)
	case "provider":
		v.providerSource(path, m, sc)
	case "workspace":
		v.reqEnum(path, m, "resource", enumResource)
		v.paramMap(path, m, "query", sc)
		v.optInt(path, m, "limit", 1, maxLimit)
	case "static":
		_, hasItems := m["items"]
		_, hasValue := m["value"]
		if !hasItems && !hasValue {
			v.add(path, CodeMissingProp, "static source needs items or value")
		}
		if hasItems {
			items := v.array(path, m, "items", false, 0, maxStaticItems)
			for i, it := range items {
				if _, ok := it.(map[string]any); !ok {
					v.add(idx(path+"/items", i), CodeInvalidProp, "static items must be objects")
				} else {
					v.checkPlainValue(idx(path+"/items", i), it, 0)
				}
			}
		}
		if hasValue {
			v.checkPlainValue(path+"/value", m["value"], 0)
		}
	}
	return info
}

func (v *validator) collectionInfo(path, name string) (CollectionInfo, bool) {
	if !v.refChecks() {
		return CollectionInfo{}, false
	}
	ci, ok := v.opts.KnownCollections[name]
	if !ok {
		v.add(path, CodeUnknownCollection, "collection %q is not declared by this application", name)
		return CollectionInfo{}, false
	}
	return ci, true
}

// queryField 校验过滤 / 排序 / 分组 / 聚合使用的字段：只允许系统字段与已声明索引的字段。
func (v *validator) queryField(path string, ci CollectionInfo, known bool, field string) (FieldInfo, bool) {
	if !validFieldName(field) {
		v.add(path, CodeInvalidProp, "field name %q is not valid", field)
		return FieldInfo{}, false
	}
	switch field {
	case "_created_at", "_updated_at":
		return FieldInfo{Type: "string", Indexed: true}, true
	case "_visibility":
		return FieldInfo{Type: "string", Indexed: true}, true
	case "_owner":
		return FieldInfo{Type: "integer", Indexed: true}, true
	}
	if !known {
		return FieldInfo{}, false
	}
	fi, ok := ci.Fields[field]
	if !ok {
		v.add(path, CodeUnknownField, "field %q does not exist in the collection", field)
		return FieldInfo{}, false
	}
	if !fi.Indexed {
		v.add(path, CodeFieldNotIndexed, "field %q is not declared in indexes[]; only indexed fields can be queried", field)
		return fi, false
	}
	return fi, true
}

func validFieldName(s string) bool {
	if s == "" || len(s) > maxFieldPathLen || IsForbiddenKey(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func (v *validator) collectionName(path string, m map[string]any, key string) (string, bool) {
	val, ok := m[key]
	if !ok {
		v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		return "", false
	}
	s, isStr := val.(string)
	if !isStr || !validIdent(s) || len(s) > maxCollectionLen {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be a collection name", key)
		return "", false
	}
	return s, true
}

func (v *validator) collectionSource(path string, m map[string]any, sc scope) string {
	name, ok := v.collectionName(path, m, "collection")
	var ci CollectionInfo
	known := false
	if ok {
		ci, known = v.collectionInfo(path+"/collection", name)
	}
	filters := v.array(path, m, "filter", false, 0, maxFilters)
	for i, f := range filters {
		fp := idx(path+"/filter", i)
		fm, isObj := f.(map[string]any)
		if !isObj {
			v.add(fp, CodeInvalidProp, "filter must be an object")
			continue
		}
		v.checkForbiddenProps(fp, fm)
		if field, ok := v.fieldProp(fp, fm, "field"); ok {
			v.queryField(fp+"/field", ci, known, field)
		}
		op := v.reqEnum(fp, fm, "op", enumFilterOp)
		switch op {
		case "eq", "prefix", "contains":
			v.reqDyn(fp, fm, "value", litScalar, sc)
		case "in":
			vals := v.array(fp, fm, "values", true, 1, maxInValues)
			for j, e := range vals {
				v.dyn(idx(fp+"/values", j), e, litScalar, sc)
			}
		case "range":
			bounds := 0
			for _, b := range []string{"gt", "gte", "lt", "lte"} {
				if _, has := fm[b]; has {
					bounds++
					v.dyn(fp+"/"+b, fm[b], litScalar, sc)
				}
			}
			if bounds == 0 {
				v.add(fp, CodeMissingProp, "range needs at least one of gt, gte, lt, lte")
			}
		}
	}
	sorts := v.array(path, m, "sort", false, 0, maxSortKeys)
	for i, s := range sorts {
		sp := idx(path+"/sort", i)
		sm, isObj := s.(map[string]any)
		if !isObj {
			v.add(sp, CodeInvalidProp, "sort key must be an object")
			continue
		}
		if field, ok := v.fieldProp(sp, sm, "field"); ok {
			v.queryField(sp+"/field", ci, known, field)
		}
		v.optEnum(sp, sm, "dir", []string{"asc", "desc"})
	}
	v.optInt(path, m, "limit", 1, maxLimit)
	if agg := v.object(path, m, "aggregate", false); agg != nil {
		v.aggregate(path+"/aggregate", agg, ci, known)
	}
	return name
}

func (v *validator) fieldProp(path string, m map[string]any, key string) (string, bool) {
	val, ok := m[key]
	if !ok {
		v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		return "", false
	}
	s, isStr := val.(string)
	if !isStr || !validFieldName(s) {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be a field name", key)
		return "", false
	}
	return s, true
}

func (v *validator) aggregate(path string, m map[string]any, ci CollectionInfo, known bool) {
	groups := v.array(path, m, "group_by", false, 0, maxGroupBy)
	aliases := map[string]bool{}
	for i, g := range groups {
		gp := idx(path+"/group_by", i)
		s, isStr := g.(string)
		if !isStr || !validFieldName(s) {
			v.add(gp, CodeInvalidProp, "group_by entries must be field names")
			continue
		}
		v.queryField(gp, ci, known, s)
		aliases[s] = true
	}
	items := v.array(path, m, "aggregates", true, 1, maxAggregates)
	for i, a := range items {
		ap := idx(path+"/aggregates", i)
		am, isObj := a.(map[string]any)
		if !isObj {
			v.add(ap, CodeInvalidProp, "aggregate must be an object")
			continue
		}
		fn := v.reqEnum(ap, am, "fn", enumAggFn)
		field, hasField := am["field"]
		if fn != "" && fn != "count" && !hasField {
			v.add(ap+"/field", CodeMissingProp, "%s requires a field", fn)
		}
		if hasField {
			s, isStr := field.(string)
			if !isStr || !validFieldName(s) {
				v.add(ap+"/field", CodeInvalidProp, "field must be a field name")
			} else if fi, ok := v.queryField(ap+"/field", ci, known, s); ok && known {
				switch {
				case (fn == "sum" || fn == "avg") && fi.Type != "number" && fi.Type != "integer":
					v.add(ap+"/field", CodeInvalidProp, "%s requires a numeric field", fn)
				case (fn == "min" || fn == "max") && (fi.Type == "boolean" || fi.Type == "array"):
					v.add(ap+"/field", CodeInvalidProp, "%s does not support %s fields", fn, fi.Type)
				}
			}
		}
		if as, ok := am["as"]; ok {
			s, isStr := as.(string)
			switch {
			case !isStr || !validIdent(s) || len(s) > 40:
				v.add(ap+"/as", CodeInvalidProp, "as must be an identifier of at most 40 characters")
			case aliases[s]:
				v.add(ap+"/as", CodeDuplicateID, "alias %q is duplicated", s)
			default:
				aliases[s] = true
			}
		}
	}
}

func (v *validator) providerSource(path string, m map[string]any, sc scope) {
	v.providerTarget(path, m, "contract", "op")
	v.paramMap(path, m, "params", sc)
	v.optInt(path, m, "limit", 1, maxLimit)
}

// providerTarget 校验 contract + op 引用。
func (v *validator) providerTarget(path string, m map[string]any, contractKey, opKey string) {
	var contract, op string
	var okC, okO bool
	if val, ok := m[contractKey]; !ok {
		v.add(path+"/"+contractKey, CodeMissingProp, "%s is required", contractKey)
	} else if s, isStr := val.(string); !isStr || !validDotted(s, maxContractLen) {
		v.add(path+"/"+contractKey, CodeInvalidProp, "%s must be a provider contract id such as cap:crm.lookup@1", contractKey)
	} else {
		contract, okC = s, true
	}
	if val, ok := m[opKey]; !ok {
		v.add(path+"/"+opKey, CodeMissingProp, "%s is required", opKey)
	} else if s, isStr := val.(string); !isStr || !validDotted(s, maxIdentLen) {
		v.add(path+"/"+opKey, CodeInvalidProp, "%s must be an operation name", opKey)
	} else {
		op, okO = s, true
	}
	if !okC || !v.refChecks() {
		return
	}
	info, known := v.opts.Providers[contract]
	if !known {
		v.add(path+"/"+contractKey, CodeUnknownProvider, "provider contract %q is not declared by this application", contract)
		return
	}
	if okO && len(info.Ops) > 0 && !containsString(info.Ops, op) {
		v.add(path+"/"+opKey, CodeUnknownProviderOp, "operation %q is not declared for %s", op, contract)
	}
}

// paramMap 校验 key → Dyn 的参数表。
func (v *validator) paramMap(path string, m map[string]any, key string, sc scope) {
	p := v.object(path, m, key, false)
	if p == nil {
		return
	}
	if len(p) > maxParams {
		v.add(path+"/"+key, CodeTooMany, "%s has %d entries, limit is %d", key, len(p), maxParams)
		return
	}
	for _, k := range sortedKeys(p) {
		if !validIdent(k) {
			v.add(path+"/"+key+"/"+esc(k), CodeInvalidProp, "parameter name %q is not a valid identifier", k)
			continue
		}
		v.dyn(path+"/"+key+"/"+k, p[k], litScalar, sc)
	}
}
