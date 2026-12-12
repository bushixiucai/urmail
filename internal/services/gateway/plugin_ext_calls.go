package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// core:jobs@1 / core:broker@1 的 PluginCallHandler（M1-C）。
//
// 主体、邮箱、scope 与同步钩子限制由分发器统一处理（plugin_call_dispatch.go）；处理器只把请求映射到
// appext 的服务层，并把结构化错误映射为分发器的统一错误码。op 元数据须与
// internal/services/integration/appext/hostops 保持一致（plugin_ext_calls_test.go 校验）。

func init() {
	RegisterPluginCallFactory(func(env PluginCallBuildEnv) (PluginCallHandler, error) {
		ext := pluginExtFor(env.Pool, env.Logger)
		if ext == nil {
			return nil, ErrPluginCallHandlerUnavailable
		}
		return &jobsCallHandler{svc: ext.jobs}, nil
	})
	RegisterPluginCallFactory(func(env PluginCallBuildEnv) (PluginCallHandler, error) {
		ext := pluginExtFor(env.Pool, env.Logger)
		if ext == nil {
			return nil, ErrPluginCallHandlerUnavailable
		}
		return &brokerCallHandler{svc: ext.broker}, nil
	})
}

func extPrincipal(call PluginCallContext) appext.Principal {
	return appext.Principal{PluginID: call.PluginID, TenantID: plugin.BuiltinTenantID, MailboxID: call.MailboxID, Depth: call.Depth}
}

// extCallError 把 appext 的结构化错误映射为分发器的错误。
func extCallError(err error) error {
	var e *appext.Error
	if !errors.As(err, &e) || e == nil {
		return err // 未分类错误：由分发器记日志并映射为 INTERNAL
	}
	code, status := e.Code, http.StatusBadRequest
	switch e.Code {
	case appext.CodeAccessDenied:
		code, status = PluginCallCodeForbidden, http.StatusForbidden
	case appext.CodeCapabilityUnbound, appext.CodeNamespaceViolation, appext.CodeCapabilityNotRequired:
		status = http.StatusForbidden
	case appext.CodeNotFound:
		status = http.StatusNotFound
	case appext.CodeConflict:
		status = http.StatusConflict
	case appext.CodeQuotaExceeded, appext.CodeRateLimited:
		status = http.StatusTooManyRequests
	case appext.CodePayloadTooLarge, appext.CodeRequestTooLarge:
		status = http.StatusRequestEntityTooLarge
	case appext.CodeResponseTooLarge:
		status = http.StatusInsufficientStorage
	case appext.CodeProviderTimeout:
		status = http.StatusGatewayTimeout
	case appext.CodeProviderFailed:
		status = http.StatusBadGateway
	case appext.CodeProviderDegraded, appext.CodeCapabilityUnavailable, appext.CodeHostUnavailable:
		status = http.StatusServiceUnavailable
	case appext.CodeInternal:
		return errors.New(e.Message) // 不向应用暴露内部细节
	}
	return &PluginCallError{Code: code, MessageKey: e.MessageKey, Message: e.Message, Status: status}
}

func decodeExtPayload(payload json.RawMessage, v any) error {
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(payload, v); err != nil {
		return pluginCallInvalid("payload is not valid for this op")
	}
	return nil
}

// ---------------------------------------------------------------------------
// core:jobs@1
// ---------------------------------------------------------------------------

type jobsCallHandler struct{ svc *appext.JobService }

var _ PluginCallHandler = (*jobsCallHandler)(nil)

// Capability implements PluginCallHandler.
func (h *jobsCallHandler) Capability() string { return capJobs }

// Op implements PluginCallHandler。jobs 不需要成员 scope：成员授权由应用对邮箱的启用与入队时声明的 scopes 约束；
// 任务可由应用级主体（无邮箱）入队。
func (h *jobsCallHandler) Op(op string) (PluginCallOpMeta, bool) {
	switch op {
	case "enqueue", "cancel":
		return PluginCallOpMeta{ReadOnly: false, AllowAppService: true}, true
	case "list", "status":
		return PluginCallOpMeta{ReadOnly: true, AllowAppService: true}, true
	}
	return PluginCallOpMeta{}, false
}

// Handle implements PluginCallHandler。
func (h *jobsCallHandler) Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	p := extPrincipal(call)
	switch op {
	case "enqueue":
		var req appext.EnqueueRequest
		if err := decodeExtPayload(payload, &req); err != nil {
			return nil, err
		}
		if req.IdempotencyKey == "" && call.RequestID != "" {
			// host_call 的 request_id 即重试幂等键：同一次调用的重试不会重复入队。
			req.IdempotencyKey = "rid:" + call.RequestID
		}
		job, created, err := h.svc.Enqueue(ctx, p, req)
		if err != nil {
			return nil, extCallError(err)
		}
		return map[string]any{"job": job, "created": created}, nil
	case "cancel", "status":
		var req struct {
			ID int64 `json:"id"`
		}
		if err := decodeExtPayload(payload, &req); err != nil {
			return nil, err
		}
		if req.ID <= 0 {
			return nil, pluginCallInvalid("id is required")
		}
		var (
			job appext.JobView
			err error
		)
		if op == "cancel" {
			job, err = h.svc.Cancel(ctx, p, req.ID)
		} else {
			job, err = h.svc.Status(ctx, p, req.ID)
		}
		if err != nil {
			return nil, extCallError(err)
		}
		return map[string]any{"job": job}, nil
	case "list":
		var req struct {
			Status    string `json:"status"`
			MailboxID int64  `json:"mailbox_id"`
			AfterID   int64  `json:"after_id"`
			Limit     int    `json:"limit"`
		}
		if err := decodeExtPayload(payload, &req); err != nil {
			return nil, err
		}
		jobs, err := h.svc.List(ctx, p, appext.JobFilter{Status: req.Status, MailboxID: req.MailboxID, AfterID: req.AfterID, Limit: req.Limit})
		if err != nil {
			return nil, extCallError(err)
		}
		out := map[string]any{"jobs": jobs}
		if len(jobs) > 0 {
			out["next_after_id"] = jobs[len(jobs)-1].ID
		}
		return out, nil
	}
	return nil, pluginCallErr(PluginCallCodeOpUnknown, "plugin.host_call.op_unknown", "unknown op: "+op)
}

// ---------------------------------------------------------------------------
// core:broker@1
// ---------------------------------------------------------------------------

type brokerCallHandler struct{ svc *appext.BrokerService }

var _ PluginCallHandler = (*brokerCallHandler)(nil)

// Capability implements PluginCallHandler.
func (h *brokerCallHandler) Capability() string { return capBroker }

// Op implements PluginCallHandler。call 可能有副作用，按写 op 处理（必须带 request_id）。
func (h *brokerCallHandler) Op(op string) (PluginCallOpMeta, bool) {
	switch op {
	case "call", "publish":
		return PluginCallOpMeta{ReadOnly: false, AllowAppService: true}, true
	case "list_bindings":
		return PluginCallOpMeta{ReadOnly: true, AllowAppService: true}, true
	}
	return PluginCallOpMeta{}, false
}

// Handle implements PluginCallHandler。
func (h *brokerCallHandler) Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	p := extPrincipal(call)
	switch op {
	case "call":
		var req appext.CallRequest
		if err := decodeExtPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err := h.svc.Call(ctx, p, req)
		if err != nil {
			return nil, extCallError(err)
		}
		return res, nil
	case "publish":
		var req appext.PublishRequest
		if err := decodeExtPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err := h.svc.Publish(ctx, p, req)
		if err != nil {
			return nil, extCallError(err)
		}
		return res, nil
	case "list_bindings":
		views, err := h.svc.ListBindings(ctx, p)
		if err != nil {
			return nil, extCallError(err)
		}
		return map[string]any{"bindings": views}, nil
	}
	return nil, pluginCallErr(PluginCallCodeOpUnknown, "plugin.host_call.op_unknown", "unknown op: "+op)
}
