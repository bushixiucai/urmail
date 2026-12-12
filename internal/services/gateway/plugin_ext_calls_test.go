package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	"github.com/bushixiucai/urmail/internal/services/integration/appext/hostops"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 宿主进程登记的转发 op（hostops）必须与网关处理器声明的 op / ReadOnly 完全一致，
// 否则同步钩子放行与 request_id 要求会在两侧不一致。
func TestExtHandlerOpsMatchHostOps(t *testing.T) {
	cases := []struct {
		handler PluginCallHandler
		ops     map[string]bool
	}{
		{&jobsCallHandler{}, hostops.JobsOps},
		{&brokerCallHandler{}, hostops.BrokerOps},
	}
	for _, c := range cases {
		var names []string
		for name, readOnly := range c.ops {
			names = append(names, name)
			meta, ok := c.handler.Op(name)
			if !ok {
				t.Errorf("%s: handler does not declare op %q", c.handler.Capability(), name)
				continue
			}
			if meta.ReadOnly != readOnly {
				t.Errorf("%s.%s: ReadOnly handler=%v hostops=%v", c.handler.Capability(), name, meta.ReadOnly, readOnly)
			}
			if !meta.AllowAppService || len(meta.RequiredScopes) != 0 {
				t.Errorf("%s.%s: unexpected meta %+v", c.handler.Capability(), name, meta)
			}
		}
		sort.Strings(names)
		if _, ok := c.handler.Op("nope"); ok {
			t.Errorf("%s: unknown op must not be declared", c.handler.Capability())
		}
	}
	if (&jobsCallHandler{}).Capability() != contracts.HostCapabilityJobs || (&brokerCallHandler{}).Capability() != contracts.HostCapabilityBroker {
		t.Fatal("handler capability ids drifted from the registry")
	}
}

func TestExtCallErrorMapping(t *testing.T) {
	for code, status := range map[string]int{
		appext.CodeAccessDenied:          http.StatusForbidden,
		appext.CodeCapabilityUnbound:     http.StatusForbidden,
		appext.CodeNamespaceViolation:    http.StatusForbidden,
		appext.CodeNotFound:              http.StatusNotFound,
		appext.CodeQuotaExceeded:         http.StatusTooManyRequests,
		appext.CodeDepthExceeded:         http.StatusBadRequest,
		appext.CodeProviderDegraded:      http.StatusServiceUnavailable,
		appext.CodeProviderTimeout:       http.StatusGatewayTimeout,
		appext.CodeResponseTooLarge:      http.StatusInsufficientStorage,
		appext.CodeCapabilityUnavailable: http.StatusServiceUnavailable,
	} {
		err := extCallError(appext.NewError(code, "x"))
		var pe *PluginCallError
		if !errors.As(err, &pe) || pe.Status != status {
			t.Errorf("%s → %+v, want status %d", code, err, status)
			continue
		}
		if code == appext.CodeAccessDenied && pe.Code != PluginCallCodeForbidden {
			t.Errorf("access denied must map to %s, got %s", PluginCallCodeForbidden, pe.Code)
		}
	}
	// 内部错误不向应用暴露细节，且不是结构化错误。
	var pe *PluginCallError
	if err := extCallError(appext.NewError(appext.CodeInternal, "pg: secret detail")); errors.As(err, &pe) {
		t.Errorf("internal errors must not be exposed as call errors: %+v", pe)
	}
}

// --- 以下用最小桩验证处理器接线 ---

type stubPlugins map[string]plugin.PluginRecord

func (s stubPlugins) GetPlugin(_ context.Context, id string) (plugin.PluginRecord, error) {
	r, ok := s[id]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return r, nil
}

type stubAccess struct{ enabled bool }

func (a stubAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return a.enabled, nil
}
func (a stubAccess) HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error) {
	return a.enabled, nil
}

type stubBindings struct{}

func (stubBindings) Approve(context.Context, appext.Binding, time.Time) (appext.Binding, error) {
	return appext.Binding{}, nil
}
func (stubBindings) Revoke(context.Context, int64, int64, time.Time) (appext.Binding, error) {
	return appext.Binding{}, appext.ErrBindingNotFound
}
func (stubBindings) Approved(context.Context, string, string) ([]appext.Binding, error) {
	return nil, nil
}
func (stubBindings) List(context.Context, appext.BindingFilter) ([]appext.Binding, error) {
	return nil, nil
}

func stubV5(id string, mutate func(*plugin.PluginRecord)) plugin.PluginRecord {
	r := plugin.PluginRecord{
		ID: id, Version: "1.0.0", ApprovedByOperator: true, Enabled: true, Status: plugin.StatusRunning, DomainScope: "all",
		Manifest: plugin.Manifest{SchemaVersion: contracts.AppPlatformManifestVersion, ID: id, Version: "1.0.0", Requires: []string{"cap:billing.quote@1"}},
	}
	if mutate != nil {
		mutate(&r)
	}
	return r
}

func TestBrokerHandlerRejectsUnboundCall(t *testing.T) {
	h := &brokerCallHandler{svc: &appext.BrokerService{
		Plugins:  stubPlugins{"crm": stubV5("crm", nil)},
		Access:   stubAccess{enabled: true},
		Bindings: stubBindings{},
	}}
	_, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm", MailboxID: 7, Principal: "delegated"}, "call",
		json.RawMessage(`{"capability":"cap:billing.quote@1"}`))
	var pe *PluginCallError
	if !errors.As(err, &pe) || pe.Code != appext.CodeCapabilityUnbound || pe.Status != http.StatusForbidden {
		t.Fatalf("unbound call = %v", err)
	}
	// 载荷非法。
	if _, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm"}, "call", json.RawMessage(`[1]`)); err == nil {
		t.Fatal("malformed payload must be rejected")
	}
	if _, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm"}, "bogus", nil); err == nil {
		t.Fatal("unknown op must be rejected")
	}
}

type captureJobs struct {
	mu   sync.Mutex
	last appext.Job
}

func (c *captureJobs) Insert(_ context.Context, j appext.Job, _ appext.JobLimits) (appext.Job, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j.ID, j.Status = 1, appext.JobQueued
	c.last = j
	return j, true, nil
}
func (c *captureJobs) Get(context.Context, string, int64) (appext.Job, error) {
	return appext.Job{}, appext.ErrJobNotFound
}
func (c *captureJobs) List(context.Context, string, appext.JobFilter) ([]appext.Job, error) {
	return nil, nil
}
func (c *captureJobs) Cancel(context.Context, string, int64, time.Time) (appext.Job, error) {
	return appext.Job{}, appext.ErrJobNotFound
}

func TestJobsHandlerEnqueueUsesRequestIDAsIdempotencyKey(t *testing.T) {
	store := &captureJobs{}
	h := &jobsCallHandler{svc: &appext.JobService{
		Store: store, Plugins: stubPlugins{"crm": stubV5("crm", func(r *plugin.PluginRecord) {
			r.ApprovedHostCapabilities = []string{contracts.HostCapabilityJobs}
		})}, Access: stubAccess{enabled: true},
	}}
	_, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm", MailboxID: 7, RequestID: "req-1", Depth: 2}, "enqueue",
		json.RawMessage(`{"delay":"1m","export":"sync"}`))
	if err != nil {
		t.Fatal(err)
	}
	if store.last.IdempotencyKey != "rid:req-1" || store.last.OriginDepth != 2 || store.last.MailboxID != 7 {
		t.Fatalf("inserted job = %+v", store.last)
	}
	// 显式幂等键优先。
	if _, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm", MailboxID: 7, RequestID: "req-2"}, "enqueue",
		json.RawMessage(`{"delay":"1m","idempotency_key":"mine"}`)); err != nil {
		t.Fatal(err)
	}
	if store.last.IdempotencyKey != "mine" {
		t.Fatalf("key = %q", store.last.IdempotencyKey)
	}
	// 链路深度已满的任务不能再入队（防止 事件→任务→事件 环）。
	if _, err := h.Handle(context.Background(), PluginCallContext{PluginID: "crm", MailboxID: 7, RequestID: "req-3", Depth: appext.MaxCallDepth}, "enqueue",
		json.RawMessage(`{"delay":"1m"}`)); err == nil {
		t.Fatal("enqueue at max depth must be rejected")
	}
}
