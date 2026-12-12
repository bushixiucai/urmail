package dsl

// actions 校验动作数组属性 m[key]。adepth 是 then 链的嵌套层数。
func (v *validator) actions(path string, m map[string]any, key string, required bool, sc scope, depth, adepth int) {
	val, ok := m[key]
	if !ok {
		if required {
			v.add(path+"/"+key, CodeMissingProp, "%s is required", key)
		}
		return
	}
	list, isArr := val.([]any)
	if !isArr {
		v.add(path+"/"+key, CodeInvalidProp, "%s must be an array of actions", key)
		return
	}
	if len(list) == 0 {
		v.add(path+"/"+key, CodeInvalidProp, "%s needs at least one action", key)
	}
	if len(list) > maxActionsPerList {
		v.add(path+"/"+key, CodeTooMany, "%s has %d actions, limit is %d", key, len(list), maxActionsPerList)
		list = list[:maxActionsPerList]
	}
	for i, a := range list {
		v.action(idx(path+"/"+key, i), a, sc, depth, adepth)
	}
}

func (v *validator) action(path string, val any, sc scope, depth, adepth int) {
	if v.over {
		return
	}
	if adepth > maxActionDepth {
		v.add(path, CodeTooDeep, "action chaining exceeds %d levels", maxActionDepth)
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
		v.add(path, CodeInvalidProp, "action must be an object")
		return
	}
	v.checkForbiddenProps(path, m)
	t, _ := m["type"].(string)
	if _, has := m["type"]; !has {
		v.add(path+"/type", CodeMissingProp, "type is required")
		return
	}
	switch t {
	case "navigate":
		to, has := m["to"]
		if !has {
			v.add(path+"/to", CodeMissingProp, "to is required")
			return
		}
		v.dyn(path+"/to", to, litString, sc)
		if s, isStr := to.(string); isStr && classifyURL(s) != "route" {
			v.add(path+"/to", CodeUnsafeURL, "navigate only targets in-app routes starting with a single '/'; use a link node for external addresses")
		}
	case "open_dialog":
		v.optDyn(path, m, "title", litString, sc)
		v.optEnum(path, m, "size", []string{"sm", "md", "lg"})
		v.reqNode(path, m, "content", depth, sc)
	case "submit_form":
		v.submitForm(path, m, sc, depth, adepth)
	case "invoke":
		v.invoke(path, m, sc, depth, adepth)
	case "notify":
		v.reqDyn(path, m, "message", litString, sc)
		v.optEnum(path, m, "tone", enumTone)
	case "set_state":
		v.stateKeyProp(path, m, "key")
		if _, has := m["key"]; !has {
			v.add(path+"/key", CodeMissingProp, "key is required")
		}
		v.reqDyn(path, m, "value", litScalar, sc)
	case "open_composer":
		for _, k := range sortedKeys(m) {
			if forbiddenComposerProps[k] {
				v.add(path+"/"+esc(k), CodeForbiddenProp, "open_composer only pre-fills a draft; it never sends mail (%q is not allowed)", k)
			}
		}
		for _, k := range []string{"to", "cc", "bcc", "subject", "body"} {
			v.optDyn(path, m, k, litString, sc)
		}
	default:
		v.add(path+"/type", CodeUnknownAction, "action type %q is not supported by DSL v%d", t, CurrentDSL)
	}
}

func (v *validator) submitForm(path string, m map[string]any, sc scope, depth, adepth int) {
	var form formInfo
	haveForm := false
	if val, has := m["form"]; has {
		s, isStr := val.(string)
		switch {
		case !isStr || !validIdent(s):
			v.add(path+"/form", CodeInvalidProp, "form must reference a form node id")
		default:
			fi, declared := v.forms[s]
			if !declared {
				v.add(path+"/form", CodeUnknownForm, "form %q is not defined in this document", s)
			} else {
				form, haveForm = fi, true
			}
		}
	}
	values := v.object(path, m, "values", false)
	if values != nil && len(values) > maxParams*4 {
		v.add(path+"/values", CodeTooMany, "values has %d entries, limit is %d", len(values), maxParams*4)
		values = nil
	}
	// 删除集合记录不携带数据（只靠 target.id 定位），因此是唯一不需要 form / values 的写法。
	deletesRecord := false
	if tgt, isObj := m["target"].(map[string]any); isObj {
		kind, _ := tgt["kind"].(string)
		mode, _ := tgt["mode"].(string)
		deletesRecord = kind == "collection" && mode == "delete"
	}
	if _, hasForm := m["form"]; !hasForm && len(values) == 0 && !deletesRecord {
		v.add(path, CodeMissingProp, "submit_form needs a form reference or values")
	}

	target := v.object(path, m, "target", true)
	if target != nil {
		tp := path + "/target"
		switch v.reqEnum(tp, target, "kind", []string{"collection", "provider"}) {
		case "collection":
			mode := v.reqEnum(tp, target, "mode", []string{"create", "update", "delete"})
			if mode == "update" || mode == "delete" {
				v.reqDyn(tp, target, "id", litString, sc)
			}
			name, ok := v.collectionName(tp, target, "collection")
			if ok {
				if ci, known := v.collectionInfo(tp+"/collection", name); known {
					if haveForm {
						for _, f := range sortedKeys(form.fields) {
							if _, exists := ci.Fields[f]; !exists {
								v.add(path+"/form", CodeUnknownField, "form field %q does not exist in collection %q", f, name)
							}
						}
					}
					for _, k := range sortedKeys(values) {
						if _, exists := ci.Fields[k]; !exists {
							v.add(path+"/values/"+esc(k), CodeUnknownField, "field %q does not exist in collection %q", k, name)
						}
					}
				}
			}
		case "provider":
			v.providerTarget(tp, target, "contract", "op")
		}
	}
	for _, k := range sortedKeys(values) {
		if !validFieldName(k) {
			v.add(path+"/values/"+esc(k), CodeInvalidProp, "value name %q is not valid", k)
			continue
		}
		v.dyn(path+"/values/"+k, values[k], litScalar, sc)
	}
	v.thenActions(path, m, sc, depth, adepth)
}

func (v *validator) invoke(path string, m map[string]any, sc scope, depth, adepth int) {
	kind := v.reqEnum(path, m, "target", []string{"export", "ui_action"})
	name, hasName := m["name"].(string)
	if !hasName || !validDotted(name, maxIdentLen) {
		if _, present := m["name"]; present {
			v.add(path+"/name", CodeInvalidProp, "name must be an export or ui action name")
		} else {
			v.add(path+"/name", CodeMissingProp, "name is required")
		}
	} else if v.refChecks() {
		switch {
		case kind == "export" && !v.opts.KnownExports[name]:
			v.add(path+"/name", CodeUnknownInvoke, "export %q is not declared by this application", name)
		case kind == "ui_action" && !v.opts.KnownUIActions[name]:
			v.add(path+"/name", CodeUnknownInvoke, "ui action %q is not declared by this application", name)
		}
	}
	v.paramMap(path, m, "params", sc)
	v.thenActions(path, m, sc, depth, adepth)
}

func (v *validator) thenActions(path string, m map[string]any, sc scope, depth, adepth int) {
	v.actions(path, m, "then", false, sc, depth, adepth+1)
}
