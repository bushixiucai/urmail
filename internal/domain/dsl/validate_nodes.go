package dsl

import "strings"

var (
	rowScope = scope{row: true, data: true}
	// nodeScope 是普通节点的表达式作用域（无 row）。
	nodeScope = scope{data: true}
)

// node 校验一个节点及其子树。
func (v *validator) node(path string, val any, depth int, sc scope) {
	if v.over {
		return
	}
	if depth > v.maxDepth {
		v.add(path, CodeTooDeep, "node nesting exceeds %d levels", v.maxDepth)
		return
	}
	v.nodes++
	if v.nodes > v.maxNodes {
		v.add(path, CodeTooManyNodes, "document exceeds %d nodes and actions", v.maxNodes)
		v.over = true
		return
	}
	m, ok := val.(map[string]any)
	if !ok {
		v.add(path, CodeInvalidProp, "node must be an object")
		return
	}
	v.checkForbiddenProps(path, m)
	tv, has := m["type"]
	if !has {
		v.add(path+"/type", CodeMissingProp, "type is required")
		return
	}
	t, isStr := tv.(string)
	if !isStr {
		v.add(path+"/type", CodeInvalidProp, "type must be a string")
		return
	}
	if !nodeTypes[t] {
		// 未知节点类型：渲染器应降级为「当前版本不支持此视图」卡片；子树不再检查。
		v.add(path+"/type", CodeUnknownNode, "node type %q is not supported by DSL v%d", t, CurrentDSL)
		return
	}
	v.claimID(path, m)
	v.optDyn(path, m, "visible", litBool, sc)

	switch t {
	case "stack":
		v.optEnum(path, m, "direction", []string{"vertical", "horizontal"})
		v.optEnum(path, m, "gap", enumGap)
		v.optEnum(path, m, "align", enumAlign)
		v.children(path, m, "children", depth, sc)
	case "grid":
		v.optInt(path, m, "columns", 1, 6)
		v.optEnum(path, m, "gap", enumGap)
		v.children(path, m, "children", depth, sc)
	case "tabs":
		v.tabs(path, m, depth, sc)
	case "split":
		v.optEnum(path, m, "ratio", []string{"1:1", "1:2", "2:1", "1:3", "3:1"})
		v.reqNode(path, m, "start", depth, sc)
		v.reqNode(path, m, "end", depth, sc)
	case "card":
		v.optDyn(path, m, "title", litString, sc)
		v.optDyn(path, m, "subtitle", litString, sc)
		v.children(path, m, "children", depth, sc)
		v.buttonList(path, m, "actions", depth, sc)
	case "section":
		v.reqDyn(path, m, "title", litString, sc)
		v.optBool(path, m, "collapsible")
		v.children(path, m, "children", depth, sc)
	case "list":
		v.list(path, m, depth, sc)
	case "table":
		v.table(path, m, depth, sc)
	case "detail":
		v.detail(path, m, depth, sc)
	case "stat":
		v.reqDyn(path, m, "label", litString, sc)
		v.reqDyn(path, m, "value", litScalar, sc)
		v.optEnum(path, m, "format", enumFormat)
		v.optDyn(path, m, "delta", litScalar, sc)
		v.optEnum(path, m, "tone", enumTone)
	case "chart":
		v.chart(path, m)
	case "board":
		v.board(path, m, depth, sc)
	case "timeline":
		v.timeline(path, m, depth, sc)
	case "form":
		v.form(path, m, depth, sc)
	case "text":
		v.reqDyn(path, m, "value", litString, sc)
		v.optEnum(path, m, "variant", []string{"body", "muted", "title", "caption"})
	case "markdown":
		v.reqDyn(path, m, "value", litString, sc)
		if b, ok := m["sanitized"].(bool); !ok || !b {
			v.add(path+"/sanitized", CodeMarkdownUnsafe, "markdown must declare \"sanitized\": true (the core sanitizes it; remote images are never loaded automatically)")
		}
	case "badge":
		v.reqDyn(path, m, "text", litString, sc)
		v.optEnum(path, m, "tone", enumTone)
	case "link":
		v.link(path, m, sc)
	case "divider":
	case "empty":
		v.optDyn(path, m, "title", litString, sc)
		v.optDyn(path, m, "description", litString, sc)
		if a, ok := m["action"]; ok {
			v.buttonNode(path+"/action", a, depth, sc)
		}
	case "alert":
		v.optEnum(path, m, "tone", enumTone)
		v.optDyn(path, m, "title", litString, sc)
		v.reqDyn(path, m, "text", litString, sc)
	case "image":
		v.image(path, m, sc)
	case "button":
		v.button(path, m, depth, sc)
	case "menu":
		v.menu(path, m, depth, sc)
	}
}

func (v *validator) claimID(path string, m map[string]any) {
	val, ok := m["id"]
	if !ok {
		return
	}
	s, isStr := val.(string)
	if !isStr || !validIdent(s) {
		v.add(path+"/id", CodeInvalidProp, "id must be an identifier (letters, digits, _ and -)")
		return
	}
	if v.ids[s] {
		v.add(path+"/id", CodeDuplicateID, "id %q is used more than once", s)
		return
	}
	v.ids[s] = true
}

func (v *validator) children(path string, m map[string]any, key string, depth int, sc scope) {
	for i, c := range v.array(path, m, key, true, 0, maxChildren) {
		v.node(idx(path+"/"+key, i), c, depth+1, sc)
	}
}

func (v *validator) reqNode(path string, m map[string]any, key string, depth int, sc scope) {
	val, ok := m[key]
	if !ok {
		v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		return
	}
	v.node(path+"/"+key, val, depth+1, sc)
}

// buttonNode 只允许 button / menu（用于 card.actions、empty.action、detail.actions）。
func (v *validator) buttonNode(path string, val any, depth int, sc scope) {
	if m, ok := val.(map[string]any); ok {
		if t, _ := m["type"].(string); t != "" && t != "button" && t != "menu" && nodeTypes[t] {
			v.add(path+"/type", CodeInvalidProp, "only button or menu is allowed here")
			return
		}
	}
	v.node(path, val, depth+1, sc)
}

func (v *validator) buttonList(path string, m map[string]any, key string, depth int, sc scope) {
	for i, a := range v.array(path, m, key, false, 0, maxCardActions) {
		v.buttonNode(idx(path+"/"+key, i), a, depth, sc)
	}
}

// sourceRef 校验 `source` 属性：必须是文档 data 中已声明的数据源名。
func (v *validator) sourceRef(path string, m map[string]any) (sourceInfo, bool) {
	val, ok := m["source"]
	if !ok {
		v.add(path+"/source", CodeMissingProp, "source is required")
		return sourceInfo{}, false
	}
	s, isStr := val.(string)
	if !isStr || !validIdent(s) {
		v.add(path+"/source", CodeInvalidProp, "source must be a data source name")
		return sourceInfo{}, false
	}
	info, declared := v.sources[s]
	if !declared {
		v.add(path+"/source", CodeUnknownSource, "data source %q is not declared in data", s)
		return sourceInfo{}, false
	}
	return info, true
}

func (v *validator) stateKeyProp(path string, m map[string]any, key string) {
	val, ok := m[key]
	if !ok {
		return
	}
	s, isStr := val.(string)
	if !isStr || !validIdent(s) {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be a state key", key)
		return
	}
	if !v.state[s] {
		v.add(path+"/"+key, CodeUnknownState, "state key %q is not declared", s)
	}
}

func (v *validator) tabs(path string, m map[string]any, depth int, sc scope) {
	v.stateKeyProp(path, m, "state_key")
	seen := map[string]bool{}
	for i, t := range v.array(path, m, "items", true, 1, maxTabs) {
		tp := idx(path+"/items", i)
		tm, ok := t.(map[string]any)
		if !ok {
			v.add(tp, CodeInvalidProp, "tab must be an object")
			continue
		}
		v.checkForbiddenProps(tp, tm)
		if id, ok := tm["id"].(string); !ok || !validIdent(id) {
			v.add(tp+"/id", CodeInvalidProp, "tab id must be an identifier")
		} else if seen[id] {
			v.add(tp+"/id", CodeDuplicateID, "tab id %q is used more than once", id)
		} else {
			seen[id] = true
		}
		v.reqDyn(tp, tm, "label", litString, sc)
		v.reqNode(tp, tm, "content", depth, sc)
	}
}

func (v *validator) emptyNode(path string, m map[string]any, depth int, sc scope) {
	if e, ok := m["empty"]; ok {
		v.node(path+"/empty", e, depth+1, sc)
	}
}

func (v *validator) badgeSpec(path string, m map[string]any, key string, sc scope) {
	if b := v.object(path, m, key, false); b != nil {
		v.reqDyn(path+"/"+key, b, "text", litString, sc)
		v.optEnum(path+"/"+key, b, "tone", enumTone)
	}
}

func (v *validator) list(path string, m map[string]any, depth int, sc scope) {
	v.sourceRef(path, m)
	v.optInt(path, m, "page_size", 1, 100)
	if it := v.object(path, m, "item", true); it != nil {
		ip := path + "/item"
		v.reqDyn(ip, it, "title", litString, rowScope)
		v.optDyn(ip, it, "subtitle", litString, rowScope)
		v.optDyn(ip, it, "meta", litScalar, rowScope)
		v.badgeSpec(ip, it, "badge", rowScope)
		v.actions(ip, it, "on_click", false, rowScope, depth, 0)
	}
	v.emptyNode(path, m, depth, sc)
}

func (v *validator) table(path string, m map[string]any, depth int, sc scope) {
	v.sourceRef(path, m)
	v.optInt(path, m, "page_size", 1, 100)
	for i, c := range v.array(path, m, "columns", true, 1, maxColumns) {
		cp := idx(path+"/columns", i)
		cm, ok := c.(map[string]any)
		if !ok {
			v.add(cp, CodeInvalidProp, "column must be an object")
			continue
		}
		v.checkForbiddenProps(cp, cm)
		v.reqDyn(cp, cm, "label", litString, nodeScope)
		v.reqDyn(cp, cm, "value", litScalar, rowScope)
		v.optEnum(cp, cm, "format", enumFormat)
		v.optEnum(cp, cm, "align", enumColAlign)
	}
	v.actions(path, m, "on_row_click", false, rowScope, depth, 0)
	v.emptyNode(path, m, depth, sc)
}

func (v *validator) detail(path string, m map[string]any, depth int, _ scope) {
	v.sourceRef(path, m)
	v.optDyn(path, m, "title", litString, rowScope)
	for i, f := range v.array(path, m, "fields", true, 1, maxDetailFields) {
		fp := idx(path+"/fields", i)
		fm, ok := f.(map[string]any)
		if !ok {
			v.add(fp, CodeInvalidProp, "field must be an object")
			continue
		}
		v.checkForbiddenProps(fp, fm)
		v.reqDyn(fp, fm, "label", litString, nodeScope)
		v.reqDyn(fp, fm, "value", litScalar, rowScope)
		v.optEnum(fp, fm, "format", enumFormat)
	}
	v.buttonList(path, m, "actions", depth, rowScope)
}

func (v *validator) chart(path string, m map[string]any) {
	variant := v.reqEnum(path, m, "variant", []string{"bar", "line", "pie"})
	v.sourceRef(path, m)
	v.reqDyn(path, m, "category", litScalar, rowScope)
	series := v.array(path, m, "series", true, 1, maxSeries)
	if variant == "pie" && len(series) > 1 {
		v.add(path+"/series", CodeTooMany, "a pie chart takes exactly one series")
	}
	for i, s := range series {
		sp := idx(path+"/series", i)
		sm, ok := s.(map[string]any)
		if !ok {
			v.add(sp, CodeInvalidProp, "series must be an object")
			continue
		}
		v.checkForbiddenProps(sp, sm)
		v.reqDyn(sp, sm, "label", litString, nodeScope)
		v.reqDyn(sp, sm, "value", litNumber, rowScope)
	}
}

func (v *validator) board(path string, m map[string]any, depth int, _ scope) {
	info, ok := v.sourceRef(path, m)
	if field, fok := v.fieldProp(path, m, "group_by"); fok && ok && v.refChecks() && info.kind == "collection" {
		if ci, known := v.opts.KnownCollections[info.collection]; known {
			if _, exists := ci.Fields[field]; !exists && !strings.HasPrefix(field, "_") {
				v.add(path+"/group_by", CodeUnknownField, "field %q does not exist in the collection", field)
			}
		}
	}
	for i, c := range v.array(path, m, "columns", true, 1, maxBoardColumns) {
		cp := idx(path+"/columns", i)
		cm, isObj := c.(map[string]any)
		if !isObj {
			v.add(cp, CodeInvalidProp, "column must be an object")
			continue
		}
		v.checkForbiddenProps(cp, cm)
		if val, has := cm["value"]; !has {
			v.add(cp+"/value", CodeMissingProp, "value is required")
		} else if _, isMap := val.(map[string]any); isMap {
			v.add(cp+"/value", CodeInvalidProp, "board column value must be a literal")
		} else {
			v.dyn(cp+"/value", val, litScalar, nodeScope)
		}
		v.reqDyn(cp, cm, "label", litString, nodeScope)
	}
	if card := v.object(path, m, "card", true); card != nil {
		cp := path + "/card"
		v.reqDyn(cp, card, "title", litString, rowScope)
		v.optDyn(cp, card, "subtitle", litString, rowScope)
		v.badgeSpec(cp, card, "badge", rowScope)
	}
	v.actions(path, m, "on_move", false, rowScope, depth, 0)
}

func (v *validator) timeline(path string, m map[string]any, depth int, sc scope) {
	v.sourceRef(path, m)
	if it := v.object(path, m, "item", true); it != nil {
		ip := path + "/item"
		v.reqDyn(ip, it, "time", litScalar, rowScope)
		v.reqDyn(ip, it, "title", litString, rowScope)
		v.optDyn(ip, it, "body", litString, rowScope)
		v.badgeSpec(ip, it, "badge", rowScope)
	}
	v.emptyNode(path, m, depth, sc)
}

func (v *validator) form(path string, m map[string]any, depth int, sc scope) {
	if id, ok := m["id"].(string); !ok || !validIdent(id) {
		v.add(path+"/id", CodeMissingProp, "a form needs an id so that submit_form can reference it")
	}
	names := map[string]bool{}
	for i, f := range v.array(path, m, "fields", true, 1, maxFormFields) {
		fp := idx(path+"/fields", i)
		fm, ok := f.(map[string]any)
		if !ok {
			v.add(fp, CodeInvalidProp, "field must be an object")
			continue
		}
		v.checkForbiddenProps(fp, fm)
		if name, ok := fm["name"].(string); !ok || !validIdent(name) || strings.Contains(name, "-") {
			v.add(fp+"/name", CodeInvalidProp, "name must be an identifier (letters, digits and _)")
		} else if names[name] {
			v.add(fp+"/name", CodeDuplicateID, "field name %q is used more than once", name)
		} else {
			names[name] = true
		}
		ft := v.reqEnum(fp, fm, "type", enumFieldType)
		v.reqDyn(fp, fm, "label", litString, sc)
		v.optBool(fp, fm, "required")
		v.optBool(fp, fm, "readonly")
		v.optDyn(fp, fm, "placeholder", litString, sc)
		v.optDyn(fp, fm, "default", litScalar, sc)
		for _, k := range []string{"min", "max"} {
			if val, has := fm[k]; has {
				if _, isNum := val.(float64); !isNum {
					v.add(fp+"/"+k, CodeInvalidProp, "%s must be a number", k)
				}
			}
		}
		if ft == "select" || ft == "multiselect" {
			opts := v.array(fp, fm, "options", true, 1, maxOptions)
			for j, o := range opts {
				op := idx(fp+"/options", j)
				om, isObj := o.(map[string]any)
				if !isObj {
					v.add(op, CodeInvalidProp, "option must be an object")
					continue
				}
				v.checkForbiddenProps(op, om)
				if val, has := om["value"]; !has {
					v.add(op+"/value", CodeMissingProp, "value is required")
				} else if _, isMap := val.(map[string]any); isMap {
					v.add(op+"/value", CodeInvalidProp, "option value must be a literal")
				} else {
					v.dyn(op+"/value", val, litScalar, sc)
				}
				v.reqDyn(op, om, "label", litString, sc)
			}
		}
	}
	v.optDyn(path, m, "submit_label", litString, sc)
	v.actions(path, m, "on_submit", false, sc, depth, 0)
}

// URL 分类：route = 站内路径；external = 需要链接确认的外链；bad = 不安全。
func classifyURL(u string) string {
	if u == "" || len(u) > 2048 {
		return "bad"
	}
	for i := 0; i < len(u); i++ {
		if u[i] <= 0x20 || u[i] == 0x7f || u[i] == '\\' {
			return "bad"
		}
	}
	lower := asciiMap(u, false)
	switch {
	case strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"):
		return "route"
	case strings.HasPrefix(lower, "https://") && len(u) > len("https://"),
		strings.HasPrefix(lower, "http://") && len(u) > len("http://"),
		strings.HasPrefix(lower, "mailto:") && len(u) > len("mailto:"):
		return "external"
	}
	return "bad"
}

func (v *validator) link(path string, m map[string]any, sc scope) {
	v.reqDyn(path, m, "label", litString, sc)
	v.optBool(path, m, "external")
	marked, _ := m["external"].(bool)
	val, ok := m["url"]
	if !ok {
		v.add(path+"/url", CodeMissingProp, "url is required")
		return
	}
	v.dyn(path+"/url", val, litString, sc)
	switch x := val.(type) {
	case string:
		switch classifyURL(x) {
		case "bad":
			v.add(path+"/url", CodeUnsafeURL, "url must be an in-app route (/…), https://, http:// or mailto:")
		case "external":
			if !marked {
				v.add(path+"/external", CodeLinkUnmarked, "external links must declare \"external\": true so that the core shows the link confirmation")
			}
		}
	case map[string]any:
		if !marked {
			v.add(path+"/external", CodeLinkUnmarked, "a link whose url is an expression must declare \"external\": true (it is always confirmed before opening)")
		}
	}
}

func (v *validator) image(path string, m map[string]any, sc scope) {
	v.reqDyn(path, m, "alt", litString, sc)
	v.optEnum(path, m, "fit", []string{"contain", "cover"})
	val, ok := m["src"]
	if !ok {
		v.add(path+"/src", CodeMissingProp, "src is required")
		return
	}
	src, isObj := val.(map[string]any)
	if !isObj {
		v.add(path+"/src", CodeRemoteImage, "image src must be a collection attachment or an approved resource reference, never a URL")
		return
	}
	sp := path + "/src"
	v.checkForbiddenProps(sp, src)
	for _, k := range []string{"url", "href", "uri", "link"} {
		if _, has := src[k]; has {
			v.add(sp+"/"+k, CodeRemoteImage, "remote image URLs are not allowed")
		}
	}
	switch v.reqEnum(sp, src, "kind", []string{"attachment", "resource"}) {
	case "attachment":
		name, okName := v.collectionName(sp, src, "collection")
		var ci CollectionInfo
		known := false
		if okName {
			ci, known = v.collectionInfo(sp+"/collection", name)
		}
		field, okField := v.fieldProp(sp, src, "field")
		if okField && known {
			if fi, exists := ci.Fields[field]; !exists {
				v.add(sp+"/field", CodeUnknownField, "field %q does not exist in the collection", field)
			} else if fi.Type != "string" {
				v.add(sp+"/field", CodeInvalidProp, "an attachment reference must be a string field")
			}
		}
		v.reqDyn(sp, src, "record", litString, sc)
	case "resource":
		id, okID := src["id"].(string)
		switch {
		case !okID || !validDotted(id, maxIdentLen):
			v.add(sp+"/id", CodeInvalidProp, "id must be an approved resource id")
		case v.refChecks() && !v.opts.ApprovedResources[id]:
			v.add(sp+"/id", CodeUnknownResource, "resource %q is not approved for this application", id)
		}
	}
}

func (v *validator) button(path string, m map[string]any, depth int, sc scope) {
	v.reqDyn(path, m, "label", litString, sc)
	v.optEnum(path, m, "tone", []string{"default", "primary", "danger"})
	v.optDyn(path, m, "disabled", litBool, sc)
	if c := v.object(path, m, "confirm", false); c != nil {
		v.optDyn(path+"/confirm", c, "title", litString, sc)
		v.reqDyn(path+"/confirm", c, "text", litString, sc)
	}
	v.actions(path, m, "on_click", true, sc, depth, 0)
}

func (v *validator) menu(path string, m map[string]any, depth int, sc scope) {
	v.reqDyn(path, m, "label", litString, sc)
	for i, it := range v.array(path, m, "items", true, 1, maxMenuItems) {
		ip := idx(path+"/items", i)
		im, ok := it.(map[string]any)
		if !ok {
			v.add(ip, CodeInvalidProp, "menu item must be an object")
			continue
		}
		v.checkForbiddenProps(ip, im)
		v.reqDyn(ip, im, "label", litString, sc)
		v.optBool(ip, im, "danger")
		v.optDyn(ip, im, "disabled", litBool, sc)
		v.actions(ip, im, "on_click", true, sc, depth, 0)
	}
}
