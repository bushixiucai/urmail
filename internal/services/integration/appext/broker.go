package appext

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// core:broker@1（EX-14、设计 §5.5）：经核心中转的跨应用能力调用与自定义事件发布。
//
// 能力调用的安全模型：调用方必须在清单 requires[] 声明能力，管理员批准「调用方 → 提供方 + 能力」绑定；
// 核心中转，邮箱主体沿用调用方的（由核心签名的调用上下文），调用双方对该邮箱都必须启用；
// 调用链深度 ≤ 3，响应 ≤ 1 MiB，默认超时 5 秒（能力可声明更长，最大 30 秒），并带熔断。

// 能力调用的超时。
const (
	DefaultCapabilityTimeout = 5 * time.Second
	MaxCapabilityTimeout     = 30 * time.Second
	minCapabilityTimeout     = 100 * time.Millisecond
	maxCallHeaders           = 32
)

// CapabilityHost 让宿主执行一次能力调用（*HostClient 实现）。
type CapabilityHost interface {
	CallCapability(ctx context.Context, providerID string, meta CapabilityCallMeta, req plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error)
}

// EventPublisher 发布自定义事件（PGEventPublisher 实现）。返回完整事件 ID。
type EventPublisher interface {
	Publish(ctx context.Context, pluginID, eventName string, subject EventSubject, payload json.RawMessage, depth int) (string, error)
}

// PGEventPublisher 在独立事务中把事件写入 outbox（事务提交即触发 LISTEN/NOTIFY 唤醒中继）。
type PGEventPublisher struct {
	Pool *pgxpool.Pool
}

// Publish 实现 EventPublisher。
func (p *PGEventPublisher) Publish(ctx context.Context, pluginID, eventName string, subject EventSubject, payload json.RawMessage, depth int) (string, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(plugin.BuiltinTenantID, 10)); err != nil {
		return "", err
	}
	_, id, err := PublishPluginEventAtDepth(ctx, tx, pluginID, eventName, subject, payload, depth)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// Breaker 是核心侧的能力调用熔断：连续失败达到阈值后在冷却期内直接拒绝，避免对故障提供方反复施压。
// 宿主侧（PluginRuntime 的 capability:<id> 失败作用域）还有独立的退避；两者互补。
type Breaker struct {
	Threshold int
	Cooldown  time.Duration
	Now       func() time.Time

	mu    sync.Mutex
	state map[string]*breakerState
}

type breakerState struct {
	failures  int
	openUntil time.Time
}

func (b *Breaker) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Allow 判断 key 当前是否允许调用。
func (b *Breaker) Allow(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.state[key]
	return st == nil || !b.now().Before(st.openUntil)
}

// Report 记录一次调用结果；ok=false 且连续失败达到阈值时打开熔断。
func (b *Breaker) Report(key string, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == nil {
		b.state = make(map[string]*breakerState)
	}
	if ok {
		delete(b.state, key)
		return
	}
	threshold, cooldown := b.Threshold, b.Cooldown
	if threshold <= 0 {
		threshold = 5
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	st := b.state[key]
	if st == nil {
		st = &breakerState{}
		b.state[key] = st
	}
	st.failures++
	if st.failures >= threshold {
		st.openUntil = b.now().Add(cooldown)
	}
}

// BrokerService 是 core:broker@1 的服务层。
type BrokerService struct {
	Plugins  PluginSource
	Access   AccessChecker
	Bindings BindingStore
	Host     CapabilityHost
	Events   EventPublisher
	Activity ActivityRecorder
	Breaker  *Breaker
}

func (s *BrokerService) activity() ActivityRecorder {
	if s.Activity != nil {
		return s.Activity
	}
	return NopActivity{}
}

// CallRequest 是 broker.call 的请求。
type CallRequest struct {
	Capability string            `json:"capability"`
	Method     string            `json:"method,omitempty"`
	Path       string            `json:"path,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	BodyB64    string            `json:"body_b64,omitempty"`
}

// CallResult 是 broker.call 的返回（提供方的 HTTP 响应）。
type CallResult struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// CapabilityTimeout 返回提供方对能力声明的超时：providers.capabilities[] 中 key 等于能力 ID 的项，
// 其 value 为 {"timeout_ms": N}；缺省 5 秒，夹到 [100 ms, 30 s]。
func CapabilityTimeout(m plugin.Manifest, capability string) time.Duration {
	timeout := DefaultCapabilityTimeout
	if m.Providers != nil {
		for _, item := range m.Providers.Capabilities {
			if item.Key != capability {
				continue
			}
			var v struct {
				TimeoutMS int `json:"timeout_ms"`
			}
			if json.Unmarshal(item.Value, &v) == nil && v.TimeoutMS > 0 {
				timeout = time.Duration(v.TimeoutMS) * time.Millisecond
			}
		}
	}
	return min(max(timeout, minCapabilityTimeout), MaxCapabilityTimeout)
}

func servesRequests(rec plugin.PluginRecord) bool {
	return rec.Manifest.SchemaVersion == contracts.AppPlatformManifestVersion && rec.ApprovedByOperator && rec.Enabled &&
		statusServes(rec.Status, rec.ActiveVersion)
}

// Call 执行一次能力调用。判定顺序固定，任何一步失败都不会触达提供方：
// 深度 → 能力语法 → 调用方声明 requires → 绑定已批准 → 提供方声明 provides 且可服务 →
// 邮箱主体下双方都已启用 → 熔断 → 经宿主调用 → 响应上限。
func (s *BrokerService) Call(ctx context.Context, p Principal, req CallRequest) (CallResult, error) {
	started := time.Now()
	provider := ""
	res, err := s.call(ctx, p, req, &provider)
	outcome := "ok"
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			outcome = e.Code
		} else {
			outcome = CodeInternal
		}
	}
	s.activity().Record(ctx, Activity{
		TenantID: p.TenantID, Kind: ActivityCapabilityCall, PluginID: p.PluginID, TargetPluginID: provider,
		Subject: req.Capability, MailboxID: p.MailboxID, Depth: p.Depth, Outcome: outcome,
		Duration: time.Since(started), Bytes: base64.StdEncoding.DecodedLen(len(res.BodyB64)),
	})
	return res, err
}

func (s *BrokerService) call(ctx context.Context, p Principal, req CallRequest, providerOut *string) (CallResult, error) {
	if p.PluginID == "" {
		return CallResult{}, NewError(CodeAccessDenied, "plugin identity is required")
	}
	if p.Depth+1 > MaxCallDepth {
		return CallResult{}, NewError(CodeDepthExceeded, "capability call chain would exceed depth %d", MaxCallDepth)
	}
	if !contracts.IsExtensionCapabilityID(req.Capability) {
		return CallResult{}, NewError(CodeInvalidRequest, "capability must be a custom capability id (cap:<app_id>.<name>@N)")
	}
	if _, err := decodeBody(req.BodyB64); err != nil {
		return CallResult{}, err
	}
	caller, err := s.Plugins.GetPlugin(ctx, p.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return CallResult{}, NewError(CodeAccessDenied, "application is not installed")
	}
	if err != nil {
		return CallResult{}, err
	}
	if !servesRequests(caller) {
		return CallResult{}, NewError(CodeAccessDenied, "application is not active")
	}
	if !slices.Contains(caller.Manifest.Requires, req.Capability) {
		return CallResult{}, NewError(CodeCapabilityNotRequired, "capability %q is not declared in requires", req.Capability)
	}
	bindings, err := s.Bindings.Approved(ctx, p.PluginID, req.Capability)
	if err != nil {
		return CallResult{}, err
	}
	var binding *Binding
	for i := range bindings {
		if contracts.HasCapabilityNamespace(req.Capability, bindings[i].ProviderPluginID) {
			binding = &bindings[i]
			break
		}
	}
	if binding == nil {
		return CallResult{}, NewError(CodeCapabilityUnbound, "capability %q is not bound for this application; ask an administrator to approve it", req.Capability)
	}
	*providerOut = binding.ProviderPluginID
	provider, err := s.Plugins.GetPlugin(ctx, binding.ProviderPluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return CallResult{}, NewError(CodeCapabilityUnavailable, "provider application is not installed")
	}
	if err != nil {
		return CallResult{}, err
	}
	if !servesRequests(provider) || !slices.Contains(provider.Manifest.Provides, req.Capability) {
		return CallResult{}, NewError(CodeCapabilityUnavailable, "provider application does not currently provide %q", req.Capability)
	}
	if p.MailboxID > 0 {
		tenant := max(p.TenantID, 1)
		for _, rec := range []struct{ id, who string }{{p.PluginID, "application"}, {provider.ID, "provider application"}} {
			enabled, err := s.Access.IsEnabled(ctx, plugin.AppPlugin, rec.id, tenant, p.MailboxID)
			if err != nil {
				return CallResult{}, err
			}
			if !enabled {
				return CallResult{}, NewError(CodeAccessDenied, "%s is not enabled for this mailbox", rec.who)
			}
		}
	}

	breakerKey := provider.ID + "|" + req.Capability
	if s.Breaker != nil && !s.Breaker.Allow(breakerKey) {
		return CallResult{}, NewError(CodeProviderDegraded, "provider circuit breaker is open")
	}
	timeout := CapabilityTimeout(provider.Manifest, req.Capability)
	httpReq := plugingo.HTTPRequest{
		Method:   normalizeMethod(req.Method),
		Path:     normalizePath(req.Path),
		BasePath: "/_plugin/" + provider.ID,
		Headers:  callHeaders(req.Headers, p, req.Capability),
		BodyB64:  req.BodyB64,
	}
	resp, cerr := s.Host.CallCapability(ctx, provider.ID, CapabilityCallMeta{
		Capability: req.Capability, CallerPlugin: p.PluginID, TenantID: p.TenantID, MailboxID: p.MailboxID,
		Depth: p.Depth + 1, Timeout: timeout,
	}, httpReq)
	if cerr != nil {
		if s.Breaker != nil && breakerCounts(cerr.Code) {
			s.Breaker.Report(breakerKey, false)
		}
		return CallResult{}, cerr
	}
	if s.Breaker != nil {
		s.Breaker.Report(breakerKey, resp.Status < 500)
	}
	if base64.StdEncoding.DecodedLen(len(resp.BodyB64)) > MaxCapabilityResponseBytes+3 {
		return CallResult{}, NewError(CodeResponseTooLarge, "capability response exceeds %d bytes", MaxCapabilityResponseBytes)
	}
	return CallResult{Status: resp.Status, Headers: resp.Headers, BodyB64: resp.BodyB64}, nil
}

// breakerCounts 只把提供方自身的故障计入熔断（并发限流、调用方的错误不算）。
func breakerCounts(code string) bool {
	return code == CodeProviderTimeout || code == CodeProviderFailed || code == CodeHostUnavailable
}

func decodeBody(b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, nil
	}
	if base64.StdEncoding.DecodedLen(len(b64)) > MaxCapabilityRequestBytes+3 {
		return nil, NewError(CodeRequestTooLarge, "request body exceeds %d bytes", MaxCapabilityRequestBytes)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, NewError(CodeInvalidRequest, "body_b64 is not valid base64")
	}
	if len(raw) > MaxCapabilityRequestBytes {
		return nil, NewError(CodeRequestTooLarge, "request body exceeds %d bytes", MaxCapabilityRequestBytes)
	}
	return raw, nil
}

func normalizeMethod(m string) string {
	m = strings.ToUpper(strings.TrimSpace(m))
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return m
	default:
		return http.MethodPost
	}
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// callHeaders 合并调用方给的请求头并由核心注入身份头：调用方不能伪造 X-Urmail-*，
// 提供方据此得知「这是一次经核心中转的能力调用、调用方是谁、邮箱主体与深度」。
func callHeaders(in map[string]string, p Principal, capability string) map[string]string {
	out := make(map[string]string, len(in)+5)
	n := 0
	for k, v := range in {
		if n >= maxCallHeaders {
			break
		}
		if strings.HasPrefix(strings.ToLower(k), "x-urmail-") {
			continue
		}
		out[k] = v
		n++
	}
	out[HostHeaderCapability] = capability
	out[HostHeaderCallerPlugin] = p.PluginID
	out[HostHeaderCallDepth] = strconv.Itoa(p.Depth + 1)
	if p.MailboxID > 0 {
		out[HostHeaderMailboxID] = strconv.FormatInt(p.MailboxID, 10)
	}
	return out
}

// PublishRequest 是 broker.publish 的请求。
type PublishRequest struct {
	Event     string          `json:"event"`
	MailboxID int64           `json:"mailbox_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// PublishResult 是 broker.publish 的返回。
type PublishResult struct {
	Event string `json:"event"`
}

// Publish 发布自定义事件。主体规则：mailbox 事件的邮箱取自核心注入的主体（成员委托），
// 应用级主体可在 mailbox_id 中指明邮箱，但该邮箱必须已对本应用启用；admin 事件不带邮箱。
func (s *BrokerService) Publish(ctx context.Context, p Principal, req PublishRequest) (PublishResult, error) {
	started := time.Now()
	id, err := s.publish(ctx, p, req)
	outcome := "ok"
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			outcome = e.Code
		} else {
			outcome = CodeInternal
		}
	}
	subject := id
	if subject == "" {
		subject = req.Event
	}
	s.activity().Record(ctx, Activity{
		TenantID: p.TenantID, Kind: ActivityEventPublish, PluginID: p.PluginID, Subject: subject, MailboxID: p.MailboxID,
		Depth: p.Depth, Outcome: outcome, Duration: time.Since(started), Bytes: len(req.Payload),
	})
	return PublishResult{Event: id}, err
}

func (s *BrokerService) publish(ctx context.Context, p Principal, req PublishRequest) (string, error) {
	if p.PluginID == "" {
		return "", NewError(CodeAccessDenied, "plugin identity is required")
	}
	rec, err := s.Plugins.GetPlugin(ctx, p.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return "", NewError(CodeAccessDenied, "application is not installed")
	}
	if err != nil {
		return "", err
	}
	if !servesRequests(rec) {
		return "", NewError(CodeAccessDenied, "application is not active")
	}
	if contracts.IsExtensionEventID(req.Event) && !contracts.HasEventNamespace(req.Event, p.PluginID) {
		return "", NewError(CodeNamespaceViolation, "event %q is outside this application's namespace", req.Event)
	}
	declared, _, ok := findPublishedEvent(p.PluginID, rec.Manifest, strings.TrimSpace(req.Event))
	if !ok {
		return "", NewError(CodeEventNotDeclared, "event %q is not declared in events_published", req.Event)
	}
	subject := EventSubject{Kind: declared.Subject}
	if declared.Subject == contracts.EventSubjectMailbox {
		mailbox := p.MailboxID
		switch {
		case mailbox > 0 && req.MailboxID > 0 && req.MailboxID != mailbox:
			return "", NewError(CodeAccessDenied, "mailbox_id does not match the calling mailbox principal")
		case mailbox <= 0:
			mailbox = req.MailboxID
		}
		if mailbox <= 0 {
			return "", NewError(CodeSubjectInvalid, "event %q requires a mailbox", req.Event)
		}
		enabled, err := s.Access.IsEnabled(ctx, plugin.AppPlugin, p.PluginID, max(p.TenantID, 1), mailbox)
		if err != nil {
			return "", err
		}
		if !enabled {
			return "", NewError(CodeAccessDenied, "application is not enabled for this mailbox")
		}
		subject.MailboxID = mailbox
	} else if req.MailboxID != 0 {
		return "", NewError(CodeSubjectInvalid, "event %q has an admin subject and takes no mailbox", req.Event)
	}
	return s.Events.Publish(ctx, p.PluginID, req.Event, subject, req.Payload, p.Depth)
}

// ListBindings 返回调用应用自己的绑定与尚未批准的 requires 声明（便于应用自检）。
func (s *BrokerService) ListBindings(ctx context.Context, p Principal) ([]BindingView, error) {
	rec, err := s.Plugins.GetPlugin(ctx, p.PluginID)
	if err != nil {
		return nil, err
	}
	bindings, err := s.Bindings.List(ctx, BindingFilter{CallerPluginID: p.PluginID})
	if err != nil {
		return nil, err
	}
	out := make([]BindingView, 0, len(rec.Manifest.Requires))
	for _, capID := range rec.Manifest.Requires {
		view := BindingView{Capability: capID, Status: "unbound"}
		for _, b := range bindings {
			if b.Capability == capID && b.Status == BindingApproved {
				view.Status, view.Provider = BindingApproved, b.ProviderPluginID
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// BindingView 是应用可见的绑定状态。
type BindingView struct {
	Capability string `json:"capability"`
	Provider   string `json:"provider,omitempty"`
	// Status 为 approved 或 unbound。
	Status string `json:"status"`
}

// ApproveBinding 由管理员批准一个绑定（调用方 → 提供方 + 能力）。
func (s *BrokerService) ApproveBinding(ctx context.Context, adminID int64, caller, provider, capability string) (Binding, error) {
	callerRec, err := s.Plugins.GetPlugin(ctx, caller)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return Binding{}, NewError(CodeNotFound, "application %q not found", caller)
	}
	if err != nil {
		return Binding{}, err
	}
	providerRec, err := s.Plugins.GetPlugin(ctx, provider)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return Binding{}, NewError(CodeNotFound, "application %q not found", provider)
	}
	if err != nil {
		return Binding{}, err
	}
	if err := ValidateBinding(callerRec, providerRec, capability); err != nil {
		return Binding{}, err
	}
	b := Binding{CallerPluginID: caller, ProviderPluginID: provider, Capability: capability}
	if adminID > 0 {
		b.ApprovedBy = &adminID
	}
	return s.Bindings.Approve(ctx, b, time.Now().UTC())
}

// RevokeBinding 由管理员撤销绑定；撤销后的调用立即被拒绝。
func (s *BrokerService) RevokeBinding(ctx context.Context, adminID, id int64) (Binding, error) {
	return s.Bindings.Revoke(ctx, id, adminID, time.Now().UTC())
}
