package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 声明式集合（core:collections@1，M1-A，EX-12 / EX-13）的网关接入层。
//
// 业务、授权（RLS）与配额全部在 internal/services/integration/collections；本文件只做：
//  1. 把服务注册为 PluginCallHandler（经 RegisterPluginCallFactory，host_call 走 /call）；
//  2. 声明 op 元数据（与 pluginhost 转发表一致，由测试保证）；
//  3. 把领域错误映射为分发器的统一错误码。
//
// 主体规则：集合数据的可见性按「成员」判定（owner / app / scoped 都以邮箱为锚），因此只接受成员委托
// 与应用发起（邮箱已由分发器校验）；应用服务主体没有邮箱，一律 FORBIDDEN。
// scope：读 `collections:read`，写 `collections:write`（成员 Consent 授予 ∩ 管理员批准）。
// 所有 op 的数据读取都发生在 urmail_app 角色下，由数据库 RLS 兜底，网关层逻辑出错也不会越权。

// 集合 op 的 scope。
const (
	CollectionsScopeRead  = "collections:read"
	CollectionsScopeWrite = "collections:write"
)

// collectionOps 是 core:collections@1 的 op 元数据（name → meta）。
var collectionOps = map[string]PluginCallOpMeta{
	"describe":  {ReadOnly: true, RequiredScopes: []string{CollectionsScopeRead}},
	"get":       {ReadOnly: true, RequiredScopes: []string{CollectionsScopeRead}},
	"query":     {ReadOnly: true, RequiredScopes: []string{CollectionsScopeRead}},
	"count":     {ReadOnly: true, RequiredScopes: []string{CollectionsScopeRead}},
	"aggregate": {ReadOnly: true, RequiredScopes: []string{CollectionsScopeRead}},
	"insert":    {RequiredScopes: []string{CollectionsScopeWrite}},
	// update 会读取并回传合并后的记录，因此同时要求读 scope。
	"update": {RequiredScopes: []string{CollectionsScopeRead, CollectionsScopeWrite}},
	"delete": {RequiredScopes: []string{CollectionsScopeWrite}},
}

func init() {
	RegisterPluginCallFactory(func(env PluginCallBuildEnv) (PluginCallHandler, error) {
		if env.Pool == nil {
			return nil, ErrPluginCallHandlerUnavailable
		}
		return &collectionsCallHandler{svc: collectionsvc.NewService(env.Pool)}, nil
	})
}

// collectionsCallHandler 实现 PluginCallHandler。
type collectionsCallHandler struct{ svc *collectionsvc.Service }

var _ PluginCallHandler = (*collectionsCallHandler)(nil)

// Capability implements PluginCallHandler。
func (h *collectionsCallHandler) Capability() string { return collectionsvc.Capability }

// Op implements PluginCallHandler。
func (h *collectionsCallHandler) Op(op string) (PluginCallOpMeta, bool) {
	meta, ok := collectionOps[op]
	if !ok {
		return PluginCallOpMeta{}, false
	}
	meta.RequiredScopes = append([]string(nil), meta.RequiredScopes...)
	return meta, true
}

// 请求体。字段名即对插件公开的契约。
type (
	collectionInsertReq struct {
		Collection string                 `json:"collection"`
		Data       json.RawMessage        `json:"data"`
		Visibility collections.Visibility `json:"visibility,omitempty"`
		Scope      *collectionsvc.Scope   `json:"scope,omitempty"`
	}
	collectionGetReq struct {
		Collection string `json:"collection"`
		ID         string `json:"id"`
	}
	collectionUpdateReq struct {
		Collection string          `json:"collection"`
		ID         string          `json:"id"`
		Data       json.RawMessage `json:"data"`
		Merge      bool            `json:"merge,omitempty"`
		IfVersion  *int            `json:"if_version,omitempty"`
	}
	collectionDeleteReq struct {
		Collection string `json:"collection"`
		ID         string `json:"id"`
		IfVersion  *int   `json:"if_version,omitempty"`
	}
	collectionQueryReq struct {
		Collection string `json:"collection"`
		collections.QuerySpec
	}
	collectionCountReq struct {
		Collection string                   `json:"collection"`
		Filter     []collections.FilterSpec `json:"filter,omitempty"`
	}
	collectionAggregateReq struct {
		Collection string `json:"collection"`
		collections.AggregateSpec
	}
)

// Handle implements PluginCallHandler。
func (h *collectionsCallHandler) Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	if call.Principal != PrincipalDelegated && call.Principal != PrincipalAppInitiated {
		return nil, collectionsCallError(collections.NewError(collections.CodeForbidden, "collections require a mailbox principal"))
	}
	caller := collectionsvc.Caller{TenantID: plugin.BuiltinTenantID, AppID: call.PluginID, MailboxID: call.MailboxID}
	out, err := h.dispatch(ctx, caller, call, op, payload)
	if err != nil {
		return nil, collectionsCallError(err)
	}
	return out, nil
}

func (h *collectionsCallHandler) dispatch(ctx context.Context, c collectionsvc.Caller, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	switch op {
	case "describe":
		infos, err := h.svc.Describe(ctx, c)
		if err != nil {
			return nil, err
		}
		return map[string]any{"collections": infos}, nil
	case "insert":
		var req collectionInsertReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.svc.Insert(ctx, c, collectionsvc.InsertInput{
			RequestID: call.RequestID, Collection: req.Collection, Data: req.Data, Visibility: req.Visibility, Scope: req.Scope,
		})
	case "get":
		var req collectionGetReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.svc.Get(ctx, c, req.Collection, req.ID)
	case "update":
		var req collectionUpdateReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.svc.Update(ctx, c, collectionsvc.UpdateInput{
			RequestID: call.RequestID, Collection: req.Collection, ID: req.ID, Data: req.Data, Merge: req.Merge, IfVersion: req.IfVersion,
		})
	case "delete":
		var req collectionDeleteReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		rec, err := h.svc.Delete(ctx, c, collectionsvc.DeleteInput{
			RequestID: call.RequestID, Collection: req.Collection, ID: req.ID, IfVersion: req.IfVersion,
		})
		if err != nil {
			return nil, err
		}
		// delete 只回传确认信息，不回传已删除记录的内容。
		return map[string]any{"id": rec.ID, "collection": rec.Collection, "version": rec.Version, "deleted": true, "replayed": rec.Replayed}, nil
	case "query":
		var req collectionQueryReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.svc.Query(ctx, c, req.Collection, req.QuerySpec)
	case "count":
		var req collectionCountReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		n, err := h.svc.Count(ctx, c, req.Collection, req.Filter)
		if err != nil {
			return nil, err
		}
		return map[string]any{"count": n}, nil
	case "aggregate":
		var req collectionAggregateReq
		if err := decodeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.svc.Aggregate(ctx, c, req.Collection, req.AggregateSpec)
	}
	return nil, collections.NewError(collections.CodeInvalidRequest, "unknown op")
}

// decodeCollectionPayload 严格解码 payload（拒绝未知字段与尾随数据）；空 payload 视为 {}。
func decodeCollectionPayload(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return collections.NewError(collections.CodeInvalidRequest, "payload is not valid for this op")
	}
	if dec.More() {
		return collections.NewError(collections.CodeInvalidRequest, "trailing data in payload")
	}
	return nil
}

// collectionsCallError 把集合错误映射为分发器错误：授权类 → FORBIDDEN，请求类 → INVALID_REQUEST
// （细分码放 message），其余保留稳定的集合错误码与状态码。message 不含集合内容。
func collectionsCallError(err error) *PluginCallError {
	var e *collections.Error
	if !errors.As(err, &e) || e == nil {
		return pluginCallErr(PluginCallCodeInternal, "plugin.host_call.internal", "")
	}
	out := &PluginCallError{Code: e.Code, Message: e.Message, Status: e.Status}
	switch e.Code {
	case collections.CodeForbidden:
		out.Code, out.Status = PluginCallCodeForbidden, http.StatusForbidden
	case collections.CodeInvalidRequest:
		out.Code, out.Status = PluginCallCodeInvalidRequest, http.StatusBadRequest
	case collections.CodeUnavailable:
		out.Code, out.Message, out.Status = PluginCallCodeInternal, "", http.StatusServiceUnavailable
	}
	if out.Status == 0 {
		out.Status = http.StatusInternalServerError
	}
	return out
}
