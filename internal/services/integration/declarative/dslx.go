package declarative

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// document 是已批准清单中一份 DSL 文档的只读视图。文档在安装 / 批准时已经通过 dsl.ValidateDocument，
// 这里只做「按已批准内容取数」，不重复校验结构。
type document struct {
	root map[string]any
}

func parseDoc(raw json.RawMessage) (*document, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return nil, newErr(http.StatusInternalServerError, CodeInternal)
	}
	return &document{root: root}, nil
}

// source 返回命名数据源声明。
func (d *document) source(name string) (map[string]any, bool) {
	data, _ := d.root["data"].(map[string]any)
	src, ok := data[name].(map[string]any)
	return src, ok
}

// declaredState 返回文档声明的 state 初值（拷贝）。
func (d *document) declaredState() map[string]any {
	out := map[string]any{}
	if st, ok := d.root["state"].(map[string]any); ok {
		for k, v := range st {
			out[k] = v
		}
	}
	return out
}

// mergeState 把客户端提供的 state 覆盖到声明的初值上：只接受已声明的键，值必须是标量或标量数组且有大小上限。
func (d *document) mergeState(client map[string]any) (map[string]any, error) {
	state := d.declaredState()
	if len(client) > maxStateKeys {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	declared, _ := d.root["state"].(map[string]any)
	for k, v := range client {
		if _, ok := declared[k]; !ok {
			return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		if !plainValue(v, true) {
			return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		state[k] = v
	}
	return state, nil
}

// plainValue 判断值是否是允许由客户端提供的纯值：nil / bool / 数字 / 有长度上限的字符串，或其（一层）数组。
func plainValue(v any, allowArray bool) bool {
	switch x := v.(type) {
	case nil, bool, float64, float32, int, int32, int64:
		return true
	case string:
		return len(x) <= maxScalarBytes && utf8.ValidString(x) && !strings.ContainsRune(x, 0)
	case []any:
		if !allowArray || len(x) > 32 {
			return false
		}
		for _, e := range x {
			if !plainValue(e, false) {
				return false
			}
		}
		return true
	}
	return false
}

// plainObject 校验客户端提供的对象（input / row / params）：键数、键名与值都受限。
func plainObject(m map[string]any) bool {
	if len(m) > maxParamKeys {
		return false
	}
	for k, v := range m {
		if k == "" || len(k) > 64 || strings.HasPrefix(k, "__") || !plainValue(v, true) {
			return false
		}
	}
	return true
}

// actionAt 按 JSON Pointer 取出文档里的一个动作对象。指针必须指向含 type 字符串的对象。
func (d *document) actionAt(pointer string) (map[string]any, bool) {
	if pointer == "" || len(pointer) > 512 || !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	tokens := strings.Split(pointer[1:], "/")
	if len(tokens) > 40 {
		return nil, false
	}
	var cur any = d.root
	for _, tok := range tokens {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch x := cur.(type) {
		case map[string]any:
			next, ok := x[tok]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(x) || strconv.Itoa(i) != tok {
				return nil, false
			}
			cur = x[i]
		default:
			return nil, false
		}
	}
	act, ok := cur.(map[string]any)
	if !ok {
		return nil, false
	}
	if _, ok := act["type"].(string); !ok {
		return nil, false
	}
	return act, true
}

// boardMoveOwner 判断 pointer 指向的动作是否位于某个 board 节点的 on_move 动作链之下
// （/…/on_move/<n>，包含其 then 嵌套），是则返回该 board 节点。
// 看板拖动没有 form，渲染器为它提供 {id, to} 作为 input；只有这条路径允许「无 form 却带 input」。
func (d *document) boardMoveOwner(pointer string) (map[string]any, bool) {
	if pointer == "" || len(pointer) > 512 || !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	tokens := strings.Split(pointer[1:], "/")
	var cur any = d.root
	for i, tok := range tokens {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch x := cur.(type) {
		case map[string]any:
			if t, _ := x["type"].(string); t == "board" && tok == "on_move" && i+1 < len(tokens) {
				return x, true
			}
			next, ok := x[tok]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			n, err := strconv.Atoi(tok)
			if err != nil || n < 0 || n >= len(x) || strconv.Itoa(n) != tok {
				return nil, false
			}
			cur = x[n]
		default:
			return nil, false
		}
	}
	return nil, false
}

// boardColumnAllowed 报告 to 是否是该 board 声明的某一列的 value（字面量，按 JSON 值比较）。
func boardColumnAllowed(board map[string]any, to any) bool {
	cols, _ := board["columns"].([]any)
	for _, c := range cols {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if v, has := cm["value"]; has && reflect.DeepEqual(v, to) {
			return true
		}
	}
	return false
}

// formFields 返回文档里某个 form 节点声明的字段名。
func (d *document) formFields(id string) (map[string]bool, bool) {
	var found map[string]bool
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if found != nil || depth > 96 {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			if t, _ := x["type"].(string); t == "form" {
				if fid, _ := x["id"].(string); fid == id {
					fields := map[string]bool{}
					if fs, ok := x["fields"].([]any); ok {
						for _, f := range fs {
							if fm, ok := f.(map[string]any); ok {
								if name, ok := fm["name"].(string); ok {
									fields[name] = true
								}
							}
						}
					}
					found = fields
					return
				}
			}
			for _, e := range x {
				walk(e, depth+1)
			}
		case []any:
			for _, e := range x {
				walk(e, depth+1)
			}
		}
	}
	walk(d.root["root"], 0)
	return found, found != nil
}

// slotCtxKeys 是插槽上下文的白名单键：并集取自 sdk/ui-contract.json uiSlots[].context，
// 加上邮件插槽的发件人字段（from_email / from_name / subject，供「按发件人匹配客户」）。
// 名单之外的键一律拒绝，避免客户端借 ctx 注入未声明的「系统值」。
var slotCtxKeys = map[string]bool{
	"folder": true, "uid": true, "uid_validity": true, "from_email": true, "from_name": true, "subject": true,
	"note_id": true, "space_id": true, "task_id": true, "contact_id": true, "email": true, "display_name": true,
	"event_uid": true, "calendar_id": true, "starts_at": true, "ends_at": true, "result_type": true, "result_id": true,
}

// sanitizeCtx 校验客户端提供的插槽上下文并加上服务端写入的 app_id（服务端值不可被覆盖）。
// ctx 不是授权依据（授权永远来自会话 + RLS），它只是过滤值的来源，与 state 同级别不可信。
func sanitizeCtx(appID string, in map[string]any) (map[string]any, error) {
	out := map[string]any{"app_id": appID}
	if len(in) > len(slotCtxKeys) {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	for k, v := range in {
		if !slotCtxKeys[k] || !plainValue(v, false) {
			return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		out[k] = v
	}
	return out, nil
}
