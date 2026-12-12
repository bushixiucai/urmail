package declarative

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// ActionRequest 是白名单操作请求，二选一：
//
//   - operation + params：执行清单 operations[] 里声明的操作；
//   - view + path：执行视图 DSL 文档里某个 submit_form(collection) 动作（path 是指向该动作的 JSON Pointer，
//     必须落在 /root 之下），表单值与 state / row 由客户端提供，目标集合与写入模式来自已批准的文档。
//
// 请求体按严格模式解码；任何集合名、过滤或字段映射都不会从请求里读取。
type ActionRequest struct {
	Operation string         `json:"operation,omitempty"`
	Params    map[string]any `json:"params,omitempty"`

	View  string         `json:"view,omitempty"`
	Path  string         `json:"path,omitempty"`
	State map[string]any `json:"state,omitempty"`
	Input map[string]any `json:"input,omitempty"`
	Row   map[string]any `json:"row,omitempty"`
	// Ctx 是挂载插槽的上下文（同 QueryRequest.Ctx）。
	Ctx map[string]any `json:"ctx,omitempty"`

	// RequestID 是写入的幂等键（必填）。
	RequestID string `json:"request_id,omitempty"`
	// Confirmed 由界面在核心确认框被确认后置位（删除类操作必须）。
	Confirmed bool `json:"confirmed,omitempty"`
}

// ActionResponse 是操作结果。Effect 告诉客户端发生了什么：
// record（集合写入）/ workspace（工作台写入）/ notify（已通知本人）/ navigate / open_composer（仅界面效果）。
type ActionResponse struct {
	Effect   string          `json:"effect"`
	Data     json.RawMessage `json:"data,omitempty"`
	Replayed bool            `json:"replayed,omitempty"`
	Target   string          `json:"target,omitempty"`
	Prefill  map[string]any  `json:"prefill,omitempty"`
}

// plan 是校验后的、待执行的一个操作。
type plan struct {
	kind       string
	opID       string
	collection string
	id         string
	data       map[string]any
	visibility string
	wsSpec     plugin.DeclarativeWorkspaceOp
	scopes     []string
	// notify
	notifyType, title string
	// navigate / open_composer
	target  string
	prefill map[string]any
	confirm bool
	// mustSee 非空表示这是看板拖动：执行前必须确认该记录对当前成员可见（RLS），不可见时与「不存在」不可区分。
	mustSee string
}

// Action 执行一个白名单操作。
func (r *Runtime) Action(ctx context.Context, tenantID, mailboxID int64, appID string, req ActionRequest) (*ActionResponse, error) {
	rec, err := r.authorizeApp(ctx, tenantID, mailboxID, appID)
	if err != nil {
		return nil, err
	}
	hasOp := req.Operation != ""
	hasPath := req.View != "" || req.Path != ""
	if hasOp == hasPath || (hasPath && (req.View == "" || req.Path == "")) {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	if len(req.RequestID) > maxRequestIDBytes {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	var p plan
	if hasOp {
		p, err = planOperation(rec.Manifest, req)
	} else {
		p, err = r.planDSLAction(ctx, rec.Manifest, tenantID, mailboxID, appID, req)
	}
	if err != nil {
		return nil, err
	}
	if err = r.checkScopes(ctx, rec, tenantID, mailboxID, p.scopes); err != nil {
		return nil, err
	}
	if err = r.checkVisible(ctx, tenantID, mailboxID, appID, p); err != nil {
		return nil, err
	}
	effectOnly := p.kind == plugin.OpNavigate || p.kind == plugin.OpOpenComposer
	if !effectOnly {
		if strings.TrimSpace(req.RequestID) == "" {
			return nil, newErr(http.StatusBadRequest, CodeRequestIDRequired)
		}
		if p.confirm && !req.Confirmed {
			e := newErr(http.StatusPreconditionRequired, CodeConfirmationRequired)
			e.Params = map[string]any{"operation": p.opID}
			return nil, e
		}
	}
	if err = r.checkRate(mailboxID, appID, !effectOnly); err != nil {
		return nil, err
	}
	return r.execute(ctx, rec, tenantID, mailboxID, req.RequestID, p)
}

// planOperation 把 operations[] 里的声明与客户端 params 合成可执行计划：
// params 的键必须落在操作声明的 fields 内；fixed 由服务端强制写入，客户端不得提供同名键。
func planOperation(m plugin.Manifest, req ActionRequest) (plan, error) {
	op, ok := m.FindOperation(req.Operation)
	if !ok {
		return plan{}, newErr(http.StatusNotFound, CodeUnknownOperation)
	}
	if !plainObject(req.Params) {
		return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	p := plan{kind: op.Kind, opID: op.ID, collection: op.Collection, visibility: op.Visibility}
	switch op.Kind {
	case plugin.OpCollectionInsert, plugin.OpCollectionUpdate, plugin.OpCollectionDelete:
		extra := []string{}
		if op.Kind != plugin.OpCollectionInsert {
			extra = []string{"id"}
		}
		id, data, err := splitParams(req.Params, op, extra)
		if err != nil {
			return plan{}, err
		}
		p.id, p.data = id, data
		switch op.Kind {
		case plugin.OpCollectionInsert:
			p.scopes = []string{"collections:write"}
		case plugin.OpCollectionUpdate:
			p.scopes = []string{"collections:read", "collections:write"}
			if p.id == "" || len(data) == 0 {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
		case plugin.OpCollectionDelete:
			p.scopes = []string{"collections:write"}
			p.confirm = true
			if p.id == "" {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
		}
	case plugin.OpNotify:
		p.notifyType, p.title = op.NotificationType, op.Title
		p.scopes = []string{"collections:read"}
		if len(req.Params) != 0 {
			return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
	case plugin.OpNavigate:
		p.target = op.Target
		if len(req.Params) != 0 {
			return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
	case plugin.OpOpenComposer:
		_, data, err := splitParams(req.Params, op, nil)
		if err != nil {
			return plan{}, err
		}
		p.prefill = data
	default:
		spec, ok := plugin.DeclarativeWorkspaceOpFor(op.Kind)
		if !ok {
			return plan{}, newErr(http.StatusBadRequest, CodeUnsupportedAction)
		}
		extra := []string{}
		if spec.NeedsID {
			extra = []string{"id", "version"}
		}
		_, data, err := splitParams(req.Params, op, extra)
		if err != nil {
			return plan{}, err
		}
		for _, k := range extra { // id / version 属于定位信息，随载荷传给工作台 API
			if v, ok := req.Params[k]; ok {
				data[k] = v
			}
		}
		if spec.NeedsID {
			if _, ok := data["id"]; !ok {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
		}
		p.wsSpec, p.data, p.scopes = spec, data, []string{spec.Scope}
	}
	return p, nil
}

// splitParams 校验 params：键必须在 op.Fields（或 extra）内，且不得与 fixed 同名；
// 返回（id, 数据）。数据 = params 里的字段 + fixed。extra 里的 id 单独返回，其它 extra 键不并入数据。
func splitParams(params map[string]any, op plugin.DeclarativeOperation, extra []string) (string, map[string]any, error) {
	data := map[string]any{}
	id := ""
	for k, v := range params {
		switch {
		case slices.Contains(extra, k):
			if k == "id" {
				s, ok := v.(string)
				if !ok {
					// 工作台记录 ID 是整数：以数字形式保留，由工作台 API 校验归属。
					if f, isNum := v.(float64); isNum && f > 0 && f == float64(int64(f)) {
						continue
					}
					return "", nil, newErr(http.StatusBadRequest, CodeInvalidParams)
				}
				if s == "" || len(s) > 64 {
					return "", nil, newErr(http.StatusBadRequest, CodeInvalidParams)
				}
				id = s
			}
		case slices.Contains(op.Fields, k):
			if _, forced := op.Fixed[k]; forced {
				return "", nil, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
			data[k] = v
		default:
			return "", nil, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
	}
	for k, v := range op.Fixed {
		data[k] = v
	}
	return id, data, nil
}

// planDSLAction 解析视图文档里的 submit_form(collection) 动作。
func (r *Runtime) planDSLAction(ctx context.Context, m plugin.Manifest, tenantID, mailboxID int64, appID string, req ActionRequest) (plan, error) {
	view, ok := m.FindView(req.View)
	if !ok {
		return plan{}, newErr(http.StatusNotFound, CodeUnknownView)
	}
	if !strings.HasPrefix(req.Path, "/root") { // 只信任节点树里的动作；/data 与 /state 里的静态内容不是动作
		return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	for _, obj := range []map[string]any{req.State, req.Input, req.Row} {
		if !plainObject(obj) {
			return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
	}
	doc, err := parseDoc(view.DSL)
	if err != nil {
		return plan{}, err
	}
	act, ok := doc.actionAt(req.Path)
	if !ok {
		return plan{}, newErr(http.StatusNotFound, CodeUnsupportedAction)
	}
	if t, _ := act["type"].(string); t != "submit_form" {
		return plan{}, newErr(http.StatusBadRequest, CodeUnsupportedAction)
	}
	target, _ := act["target"].(map[string]any)
	if kind, _ := target["kind"].(string); kind != "collection" {
		return plan{}, newErr(http.StatusBadRequest, CodeUnsupportedAction)
	}
	collection, _ := target["collection"].(string)
	mode, _ := target["mode"].(string)
	// 防御纵深：动作的 (集合, 模式) 必须在批准时推导出的写入集合里。
	if !slices.Contains(plugin.DSLCollectionWrites(view.DSL), plugin.DSLWrite{Collection: collection, Mode: mode}) {
		return plan{}, newErr(http.StatusForbidden, CodeScopeDenied)
	}

	state, serr := doc.mergeState(req.State)
	if serr != nil {
		return plan{}, serr
	}
	slotCtx, cerr := sanitizeCtx(appID, req.Ctx)
	if cerr != nil {
		return plan{}, cerr
	}
	addr, _ := r.memberAddress(ctx, tenantID, mailboxID)
	scope := map[string]any{
		"state": state,
		"input": toMap(req.Input),
		"row":   toMap(req.Row),
		"user":  map[string]any{"mailbox": addr},
		"ctx":   slotCtx,
	}
	now := r.now()

	data := map[string]any{}
	var board map[string]any // 非 nil：动作位于 board 的 on_move 之下
	if formID, _ := act["form"].(string); formID != "" {
		fields, ok := doc.formFields(formID)
		if !ok {
			return plan{}, newErr(http.StatusInternalServerError, CodeInternal)
		}
		for k, v := range req.Input {
			if !fields[k] {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
			data[k] = v
		}
	} else if len(req.Input) > 0 {
		// 无 form 却带 input 只有一种合法情形：看板拖动，input 恰为 {id, to}。
		// to 必须是该 board 声明的某一列的值（不能由客户端凭空指定阶段），id 的可见性在 checkVisible 里判定。
		var isMove bool
		if board, isMove = doc.boardMoveOwner(req.Path); !isMove {
			return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		if err = checkBoardMoveInput(doc, board, collection, req.Input); err != nil {
			return plan{}, err
		}
	}
	if values, ok := act["values"].(map[string]any); ok { // 文档里的 values 覆盖表单输入（服务端定义优先）
		for k, dyn := range values {
			v, verr := evalDyn(dyn, scope, now)
			if verr != nil {
				return plan{}, verr
			}
			data[k] = v
		}
	}
	p := plan{opID: "dsl:" + req.View + req.Path, collection: collection, data: data}
	switch mode {
	case "create":
		if board != nil { // 拖动只能改写已有记录
			return plan{}, newErr(http.StatusBadRequest, CodeUnsupportedAction)
		}
		p.kind = plugin.OpCollectionInsert
		p.scopes = []string{"collections:write"}
	case "update", "delete":
		idv, verr := evalDyn(target["id"], scope, now)
		if verr != nil {
			return plan{}, verr
		}
		id, _ := idv.(string)
		if id == "" || len(id) > 64 {
			return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		p.id = id
		if mode == "update" {
			p.kind = plugin.OpCollectionUpdate
			p.scopes = []string{"collections:read", "collections:write"}
			if len(data) == 0 {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
		} else {
			p.kind = plugin.OpCollectionDelete
			p.scopes = []string{"collections:write"}
			p.confirm = true
			p.data = nil
		}
		if board != nil {
			// 看板拖动：被拖动的记录必须就是 input.id（防止 target.id 表达式把写入引向别的记录）。
			if mid, _ := req.Input["id"].(string); mid != id {
				return plan{}, newErr(http.StatusBadRequest, CodeInvalidParams)
			}
			p.mustSee = id
			p.scopes = appendUnique(p.scopes, "collections:read")
		}
	default:
		return plan{}, newErr(http.StatusBadRequest, CodeUnsupportedAction)
	}
	return p, nil
}

// checkBoardMoveInput 校验看板拖动的 input：键恰为 id 与 to；id 是定长字符串；to 是 board 声明的列值；
// board 的数据源若是集合，动作的目标集合必须与之相同（拖动只能改写看板自己所展示的记录）。
func checkBoardMoveInput(doc *document, board map[string]any, collection string, input map[string]any) error {
	if len(input) != 2 {
		return newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	id, ok := input["id"].(string)
	if !ok || id == "" || len(id) > 64 {
		return newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	to, hasTo := input["to"]
	if !hasTo || !boardColumnAllowed(board, to) {
		return newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	name, _ := board["source"].(string)
	if src, ok := doc.source(name); ok {
		if kind, _ := src["kind"].(string); kind == "collection" {
			if c, _ := src["collection"].(string); c != collection {
				return newErr(http.StatusBadRequest, CodeUnsupportedAction)
			}
		}
	}
	return nil
}

func appendUnique(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// checkVisible 在授权通过之后确认看板拖动的记录对当前成员可见（走 RLS）：
// 不存在、已删除、他人不可见的记录一律得到同一个 RECORD_NOT_FOUND，不泄露存在性。
func (r *Runtime) checkVisible(ctx context.Context, tenantID, mailboxID int64, appID string, p plan) error {
	if p.mustSee == "" {
		return nil
	}
	if r.Collections == nil {
		return newErr(http.StatusServiceUnavailable, CodeUnavailable)
	}
	_, err := r.Collections.Get(ctx, collectionsvc.Caller{TenantID: tenantID, AppID: appID, MailboxID: mailboxID}, p.collection, p.mustSee)
	return fromCollections(err)
}

func toMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// execute 执行校验后的计划。
func (r *Runtime) execute(ctx context.Context, rec plugin.PluginRecord, tenantID, mailboxID int64, requestID string, p plan) (*ActionResponse, error) {
	appID := rec.ID
	switch p.kind {
	case plugin.OpNavigate:
		return &ActionResponse{Effect: "navigate", Target: p.target}, nil
	case plugin.OpOpenComposer:
		return &ActionResponse{Effect: "open_composer", Prefill: p.prefill}, nil
	case plugin.OpNotify:
		return r.executeNotify(ctx, rec, tenantID, mailboxID, requestID, p)
	case plugin.OpCollectionInsert, plugin.OpCollectionUpdate, plugin.OpCollectionDelete:
		return r.executeCollection(ctx, tenantID, mailboxID, appID, requestID, p)
	}
	if r.Workspace == nil {
		return nil, newErr(http.StatusServiceUnavailable, CodeUnavailable)
	}
	payload, err := json.Marshal(p.data)
	if err != nil {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	res, werr := r.Workspace.Execute(ctx, pluginapi.Caller{
		Kind: pluginapi.PrincipalDelegated, AppID: appID, TenantID: tenantID, MailboxID: mailboxID,
	}, p.wsSpec.APIOp, pluginapi.Request{RequestID: requestID, Payload: payload})
	if werr != nil {
		return nil, fromWorkspace(werr)
	}
	return &ActionResponse{Effect: "workspace", Data: res.Data, Replayed: res.Replayed}, nil
}

func (r *Runtime) executeCollection(ctx context.Context, tenantID, mailboxID int64, appID, requestID string, p plan) (*ActionResponse, error) {
	if r.Collections == nil {
		return nil, newErr(http.StatusServiceUnavailable, CodeUnavailable)
	}
	caller := collectionsvc.Caller{TenantID: tenantID, AppID: appID, MailboxID: mailboxID}
	var data json.RawMessage
	if p.kind != plugin.OpCollectionDelete {
		raw, err := json.Marshal(p.data)
		if err != nil {
			return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
		}
		data = raw
	}
	var (
		out *collectionsvc.Record
		err error
	)
	switch p.kind {
	case plugin.OpCollectionInsert:
		out, err = r.Collections.Insert(ctx, caller, collectionsvc.InsertInput{
			RequestID: requestID, Collection: p.collection, Data: data, Visibility: dc.Visibility(p.visibility),
		})
	case plugin.OpCollectionUpdate:
		out, err = r.Collections.Update(ctx, caller, collectionsvc.UpdateInput{
			RequestID: requestID, Collection: p.collection, ID: p.id, Data: data, Merge: true,
		})
	default:
		out, err = r.Collections.Delete(ctx, caller, collectionsvc.DeleteInput{
			RequestID: requestID, Collection: p.collection, ID: p.id,
		})
	}
	if err != nil {
		mapped := fromCollections(err)
		r.audit(ctx, tenantID, mailboxID, appID, p, requestID, "", AsError(mapped).Code)
		return nil, mapped
	}
	r.audit(ctx, tenantID, mailboxID, appID, p, requestID, out.ID, "")
	row := rowOf(*out)
	if out.Deleted {
		row["deleted"] = true
	}
	raw, _ := json.Marshal(row)
	return &ActionResponse{Effect: "record", Data: raw}, nil
}

// executeNotify 只通知操作者本人（站内），类型必须是清单声明的 notification_sources。
func (r *Runtime) executeNotify(ctx context.Context, rec plugin.PluginRecord, tenantID, mailboxID int64, requestID string, p plan) (*ActionResponse, error) {
	if r.Notifier == nil {
		return nil, newErr(http.StatusServiceUnavailable, CodeUnavailable)
	}
	if strings.TrimSpace(requestID) == "" {
		return nil, newErr(http.StatusBadRequest, CodeRequestIDRequired)
	}
	params, _ := json.Marshal(map[string]string{"title": p.title, "app": rec.Manifest.Name})
	_, err := r.Notifier.CreateFromDeclarativeApp(ctx, rec.ID, tenantID, mailboxID, workspace.NewNotification{
		TypeID:   p.notifyType,
		EventKey: "op:" + p.opID + ":" + requestID,
		TitleKey: "workspace.notifications.app_message",
		Params:   params,
		Link:     "/workspace/apps/" + rec.ID,
	})
	switch {
	case err == nil:
		return &ActionResponse{Effect: "notify"}, nil
	case errors.Is(err, workspace.ErrForbidden):
		return nil, newErr(http.StatusForbidden, CodeAppDisabled)
	case errors.Is(err, workspace.ErrInvalidInput):
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	return nil, newErr(http.StatusServiceUnavailable, CodeUnavailable)
}

// auditDetail 只含标识符，不含记录内容。
type auditDetail struct {
	Op         string `json:"op"`
	Collection string `json:"collection,omitempty"`
	RecordID   string `json:"record_id,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	MailboxID  int64  `json:"mailbox_id"`
	Code       string `json:"code,omitempty"`
}

// audit 记录集合写入：acting_app 是应用，on_behalf_of 是代为操作的成员邮箱。
func (r *Runtime) audit(ctx context.Context, tenantID, mailboxID int64, appID string, p plan, requestID, recordID, code string) {
	if r.Audit == nil {
		return
	}
	addr, _ := r.memberAddress(ctx, tenantID, mailboxID)
	detail, _ := json.Marshal(auditDetail{
		Op: p.kind, Collection: p.collection, RecordID: recordID, RequestID: requestID, MailboxID: mailboxID, Code: code,
	})
	action := "declarative." + p.kind
	if code != "" {
		action += ".denied"
	}
	r.Audit.Record(context.WithoutCancel(ctx), pluginapi.AuditEvent{
		TenantID: tenantID, ActingApp: appID, OnBehalfOf: addr, ActorKind: pluginapi.ActorMember,
		Principal: pluginapi.PrincipalDelegated, Action: action, Detail: string(detail),
	})
}
