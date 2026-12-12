package appext

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// memBindings 是内存 BindingStore。
type memBindings struct {
	mu   sync.Mutex
	next int64
	rows []Binding
}

func (m *memBindings) Approve(_ context.Context, b Binding, now time.Time) (Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.CallerPluginID == b.CallerPluginID && r.ProviderPluginID == b.ProviderPluginID && r.Capability == b.Capability {
			r.Status, r.RevokedAt = "approved", nil
			return *r, nil
		}
	}
	m.next++
	b.ID, b.Status, b.ApprovedAt = m.next, "approved", now
	m.rows = append(m.rows, b)
	return b, nil
}

func (m *memBindings) Revoke(_ context.Context, id, _ int64, now time.Time) (Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		if m.rows[i].ID == id {
			m.rows[i].Status, m.rows[i].RevokedAt = "revoked", &now
			return m.rows[i], nil
		}
	}
	return Binding{}, ErrBindingNotFound
}

func (m *memBindings) Approved(_ context.Context, caller, capability string) ([]Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Binding
	for _, r := range m.rows {
		if r.CallerPluginID == caller && r.Capability == capability && r.Status == "approved" {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memBindings) List(context.Context, BindingFilter) ([]Binding, error) { return m.rows, nil }

// fakeHost 记录能力调用，并允许提供方在处理过程中回调 broker（模拟环形调用）。
type fakeHost struct {
	mu      sync.Mutex
	calls   []CapabilityCallMeta
	headers []map[string]string
	handler func(meta CapabilityCallMeta, req plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error)
}

func (h *fakeHost) CallCapability(_ context.Context, _ string, meta CapabilityCallMeta, req plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
	h.mu.Lock()
	h.calls = append(h.calls, meta)
	h.headers = append(h.headers, req.Headers)
	h.mu.Unlock()
	if h.handler != nil {
		return h.handler(meta, req)
	}
	return plugingo.HTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte("ok"))}, nil
}

func (h *fakeHost) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

const (
	capQuote = "cap:billing.quote@1"
	capAudit = "cap:crm.audit@1"
)

func brokerFixture(t *testing.T) (*BrokerService, *fakeAccess, *fakePlugins, *memBindings, *fakeHost) {
	t.Helper()
	crm := v5Record("crm", func(r *plugin.PluginRecord) {
		r.Manifest.Requires = []string{capQuote}
		r.Manifest.Provides = []string{capAudit}
	})
	billing := v5Record("billing", func(r *plugin.PluginRecord) {
		r.Manifest.Provides = []string{capQuote}
		r.Manifest.Requires = []string{capAudit}
		r.Manifest.Providers = &contracts.Providers{Capabilities: []contracts.CapabilityProvider{{Key: capQuote, Value: json.RawMessage(`{"timeout_ms":1500}`)}}}
	})
	plugins := newFakePlugins(crm, billing)
	access := newFakeAccess()
	access.grant("crm", 7, false)
	access.grant("billing", 7, false)
	host := &fakeHost{}
	svc := &BrokerService{Plugins: plugins, Access: access, Bindings: &memBindings{}, Host: host, Breaker: &Breaker{}}
	return svc, access, plugins, svc.Bindings.(*memBindings), host
}

func bind(t *testing.T, b *memBindings, caller, provider, capability string) {
	t.Helper()
	if _, err := b.Approve(context.Background(), Binding{CallerPluginID: caller, ProviderPluginID: provider, Capability: capability}, t0); err != nil {
		t.Fatal(err)
	}
}

func TestBrokerUnboundCallRejected(t *testing.T) {
	svc, _, _, bindings, host := brokerFixture(t)
	ctx := context.Background()
	p := Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}

	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeCapabilityUnbound {
		t.Fatalf("unbound call: %v", err)
	}
	if host.count() != 0 {
		t.Fatal("an unbound call must never reach the provider")
	}
	// 已批准的绑定放行，且超时取自提供方声明。
	bind(t, bindings, "crm", "billing", capQuote)
	res, err := svc.Call(ctx, p, CallRequest{Capability: capQuote, Method: "post", Path: "/quote"})
	if err != nil || res.Status != 200 {
		t.Fatalf("bound call = %+v, %v", res, err)
	}
	if got := host.calls[0]; got.Timeout != 1500*time.Millisecond || got.MailboxID != 7 || got.Depth != 1 || got.CallerPlugin != "crm" {
		t.Fatalf("meta = %+v", got)
	}
	// 撤销绑定后再次拒绝。
	if _, err := bindings.Revoke(ctx, 1, 1, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeCapabilityUnbound {
		t.Fatalf("revoked binding: %v", err)
	}
}

func TestBrokerRejectsIllegitimateCalls(t *testing.T) {
	svc, _, plugins, bindings, host := brokerFixture(t)
	ctx := context.Background()
	p := Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}
	bind(t, bindings, "crm", "billing", capQuote)

	// 调用方没在 requires 中声明（即使有人为它建了绑定）。
	bind(t, bindings, "billing", "crm", "cap:crm.secret@1")
	if _, err := svc.Call(ctx, Principal{PluginID: "billing", TenantID: 1, MailboxID: 7}, CallRequest{Capability: "cap:crm.secret@1"}); errCode(err) != CodeCapabilityNotRequired {
		t.Fatalf("not in requires: %v", err)
	}
	// 非自定义能力（核心能力、遗留能力）不能走 broker。
	for _, c := range []string{"", "core:workspace@1", "ai.complete", "cap:bad"} {
		if _, err := svc.Call(ctx, p, CallRequest{Capability: c}); errCode(err) != CodeInvalidRequest {
			t.Errorf("capability %q: %v", c, err)
		}
	}
	// 提供方不再声明 provides / 被停用 → 不可用。
	plugins.update("billing", func(r *plugin.PluginRecord) { r.Manifest.Provides = nil })
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeCapabilityUnavailable {
		t.Fatalf("provider dropped provides: %v", err)
	}
	// 请求体过大 / 非法 base64。
	big := base64.StdEncoding.EncodeToString(make([]byte, MaxCapabilityRequestBytes+1))
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote, BodyB64: big}); errCode(err) != CodeRequestTooLarge {
		t.Fatalf("oversized request: %v", err)
	}
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote, BodyB64: "***"}); errCode(err) != CodeInvalidRequest {
		t.Fatalf("bad base64: %v", err)
	}
	if host.count() != 0 {
		t.Fatalf("rejected calls reached the provider %d times", host.count())
	}
}

func TestBrokerRevokedMemberReceivesNoCalls(t *testing.T) {
	svc, access, _, bindings, host := brokerFixture(t)
	ctx := context.Background()
	bind(t, bindings, "crm", "billing", capQuote)
	p := Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}

	access.revoke("billing", 7) // 提供方对该邮箱被撤权
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeAccessDenied {
		t.Fatalf("provider revoked: %v", err)
	}
	access.grant("billing", 7, false)
	access.revoke("crm", 7) // 调用方对该邮箱被撤权
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeAccessDenied {
		t.Fatalf("caller revoked: %v", err)
	}
	if host.count() != 0 {
		t.Fatal("revoked mailbox must never reach the provider")
	}
	access.grant("crm", 7, false)
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); err != nil {
		t.Fatalf("restored: %v", err)
	}
}

// 环形调用（crm→billing→crm→billing→…）必须被深度上限终止，而不是无限递归。
func TestBrokerCyclicCallTerminatedByDepthLimit(t *testing.T) {
	svc, _, _, bindings, host := brokerFixture(t)
	ctx := context.Background()
	bind(t, bindings, "crm", "billing", capQuote)
	bind(t, bindings, "billing", "crm", capAudit)

	var innerErr error
	host.handler = func(meta CapabilityCallMeta, req plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
		// 被调用的提供方立即回调对方（核心把 meta.Depth 作为其调用主体的深度）。
		next, capName := "billing", capQuote
		if meta.Capability == capQuote {
			next, capName = "crm", capAudit
		}
		_ = next
		callerID := "billing"
		if meta.Capability == capAudit {
			callerID = "crm"
		}
		_, err := svc.Call(ctx, Principal{PluginID: callerID, TenantID: 1, MailboxID: 7, Depth: meta.Depth}, CallRequest{Capability: capName})
		if err != nil && innerErr == nil {
			innerErr = err
		}
		if err != nil {
			var e *Error
			if errors.As(err, &e) {
				return plugingo.HTTPResponse{}, e
			}
			return plugingo.HTTPResponse{}, NewError(CodeInternal, "x")
		}
		return plugingo.HTTPResponse{Status: 200}, nil
	}
	_, err := svc.Call(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, CallRequest{Capability: capQuote})
	if err == nil {
		t.Fatal("cyclic call must fail")
	}
	if got := host.count(); got != MaxCallDepth {
		t.Fatalf("provider invoked %d times, want exactly the depth limit %d", got, MaxCallDepth)
	}
	if errCode(innerErr) != CodeDepthExceeded {
		t.Fatalf("innermost error = %v, want DEPTH_EXCEEDED", innerErr)
	}
	for i, m := range host.calls {
		if m.Depth != i+1 {
			t.Fatalf("call %d depth = %d", i, m.Depth)
		}
	}
}

func TestBrokerResponseLimitHeadersAndBreaker(t *testing.T) {
	svc, _, _, bindings, host := brokerFixture(t)
	ctx := context.Background()
	bind(t, bindings, "crm", "billing", capQuote)
	p := Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}

	// 调用方不能伪造核心注入的 X-Urmail-* 头。
	host.handler = func(CapabilityCallMeta, plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
		return plugingo.HTTPResponse{Status: 200}, nil
	}
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote, Headers: map[string]string{
		"X-Urmail-Mailbox-Id": "999", "x-urmail-caller-plugin": "billing", "X-Custom": "keep",
	}}); err != nil {
		t.Fatal(err)
	}
	h := host.headers[0]
	if h["X-Urmail-Mailbox-Id"] != "7" || h["X-Urmail-Caller-Plugin"] != "crm" || h["X-Urmail-Capability"] != capQuote || h["X-Custom"] != "keep" {
		t.Fatalf("headers = %v", h)
	}
	for k := range h {
		if k == "x-urmail-caller-plugin" {
			t.Fatalf("forged lower-case header survived: %v", h)
		}
	}

	// 响应超过 1 MiB 被拒绝。
	host.handler = func(CapabilityCallMeta, plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
		return plugingo.HTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString(make([]byte, MaxCapabilityResponseBytes+10))}, nil
	}
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeResponseTooLarge {
		t.Fatalf("oversized response: %v", err)
	}

	// 连续的提供方故障打开熔断；打开后不再触达提供方。
	host.handler = func(CapabilityCallMeta, plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
		return plugingo.HTTPResponse{}, NewError(CodeProviderFailed, "boom")
	}
	svc.Breaker = &Breaker{Threshold: 3, Cooldown: time.Minute}
	before := host.count()
	for i := 0; i < 3; i++ {
		if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeProviderFailed {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	if _, err := svc.Call(ctx, p, CallRequest{Capability: capQuote}); errCode(err) != CodeProviderDegraded {
		t.Fatalf("breaker should be open: %v", err)
	}
	if host.count() != before+3 {
		t.Fatalf("open breaker still reached the provider: %d calls", host.count()-before)
	}
}

func TestBreakerHalfOpenAndRecovery(t *testing.T) {
	now := t0
	b := &Breaker{Threshold: 2, Cooldown: 10 * time.Second, Now: func() time.Time { return now }}
	b.Report("k", false)
	b.Report("k", false)
	if b.Allow("k") {
		t.Fatal("breaker must be open after threshold failures")
	}
	if !b.Allow("other") {
		t.Fatal("breakers are per key")
	}
	now = now.Add(11 * time.Second)
	if !b.Allow("k") {
		t.Fatal("breaker must half-open after the cooldown")
	}
	b.Report("k", true)
	b.Report("k", false)
	if !b.Allow("k") {
		t.Fatal("success must reset the failure count")
	}
}

func TestBrokerPublishRules(t *testing.T) {
	svc, access, plugins, _, _ := brokerFixture(t)
	plugins.update("crm", func(r *plugin.PluginRecord) {
		r.Manifest.EventsPublished = []contracts.PublishedEvent{
			{Name: "deal.won", Version: 1, Subject: contracts.EventSubjectMailbox},
			{Name: "audit.sweep", Version: 1, Subject: contracts.EventSubjectAdmin},
		}
	})
	pub := &recordingPublisher{}
	svc.Events = pub
	ctx := context.Background()

	// 成员委托主体：邮箱取自主体；试图改写成别的邮箱被拒绝。
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, PublishRequest{Event: "deal.won"}); err != nil {
		t.Fatal(err)
	}
	if pub.last.MailboxID != 7 {
		t.Fatalf("subject = %+v", pub.last)
	}
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, PublishRequest{Event: "deal.won", MailboxID: 8}); errCode(err) != CodeAccessDenied {
		t.Fatalf("mailbox override: %v", err)
	}
	// 应用级主体只能发到已启用的邮箱。
	access.grant("crm", 9, false)
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1}, PublishRequest{Event: "deal.won", MailboxID: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1}, PublishRequest{Event: "deal.won", MailboxID: 55}); errCode(err) != CodeAccessDenied {
		t.Fatalf("mailbox not enabled: %v", err)
	}
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1}, PublishRequest{Event: "deal.won"}); errCode(err) != CodeSubjectInvalid {
		t.Fatalf("no mailbox: %v", err)
	}
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1}, PublishRequest{Event: "audit.sweep", MailboxID: 7}); errCode(err) != CodeSubjectInvalid {
		t.Fatalf("admin event with mailbox: %v", err)
	}
	// 命名空间违规、核心事件。
	for _, ev := range []string{"plugin.billing.invoice.paid.v1", "mail.received"} {
		if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, PublishRequest{Event: ev}); err == nil {
			t.Errorf("publishing %q must be rejected", ev)
		}
	}
	// 撤销启用后（成员被移出范围）不能再以其邮箱发布。
	access.revoke("crm", 7)
	if _, err := svc.Publish(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, PublishRequest{Event: "deal.won"}); errCode(err) != CodeAccessDenied {
		t.Fatalf("revoked publisher: %v", err)
	}
}

type recordingPublisher struct {
	last  EventSubject
	depth int
}

func (r *recordingPublisher) Publish(_ context.Context, pluginID, name string, s EventSubject, _ json.RawMessage, depth int) (string, error) {
	r.last, r.depth = s, depth
	return "plugin." + pluginID + "." + name + ".v1", nil
}

func TestValidateBinding(t *testing.T) {
	crm := v5Record("crm", func(r *plugin.PluginRecord) { r.Manifest.Requires = []string{capQuote} })
	billing := v5Record("billing", func(r *plugin.PluginRecord) { r.Manifest.Provides = []string{capQuote} })
	if err := ValidateBinding(crm, billing, capQuote); err != nil {
		t.Fatal(err)
	}
	other := v5Record("other", func(r *plugin.PluginRecord) { r.Manifest.Provides = []string{capQuote} })
	legacy := v5Record("legacy", func(r *plugin.PluginRecord) { r.Manifest.SchemaVersion = 4 })
	cases := map[string]func() error{
		"provider is not the namespace owner": func() error { return ValidateBinding(crm, other, capQuote) },
		"caller did not require":              func() error { return ValidateBinding(billing, crm, capQuote) },
		"provider did not provide":            func() error { return ValidateBinding(crm, v5Record("billing", nil), capQuote) },
		"self binding":                        func() error { return ValidateBinding(billing, billing, capQuote) },
		"core capability":                     func() error { return ValidateBinding(crm, billing, "core:workspace@1") },
		"legacy manifest":                     func() error { return ValidateBinding(crm, legacy, capQuote) },
	}
	for name, fn := range cases {
		if fn() == nil {
			t.Errorf("%s: binding must be rejected", name)
		}
	}
}
