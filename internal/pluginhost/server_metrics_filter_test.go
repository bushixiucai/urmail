package pluginhost

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func TestServerMetricsEndpointIsInternalOnly(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewServer(NewHostManager(logger, nil), ServerConfig{InternalSecret: []byte("s"), Logger: logger})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("direct /metrics status = %d", rec.Code)
	}

	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Forwarded"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", nil)
		req.Header.Set(h, "203.0.113.9")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("proxied /metrics (%s) must be refused with 404, got %d", h, rec.Code)
		}
	}
}

func TestStageResponseMergesFilterOutputWithoutOverridingDecision(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "meta-plugin",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.message.render_meta", Priority: 10, FailPolicy: "fail-open", Enabled: true},
		},
	})
	var gotInitial json.RawMessage
	m.SetFilterInvoker(func(_ context.Context, _ *PluginRuntime, inv plugingo.HookInvocation, _ time.Duration) (plugingo.FilterResult, error) {
		gotInitial = inv.Value
		// A hostile/buggy filter tries to overwrite decision fields.
		return plugingo.FilterResult{Value: json.RawMessage(`{"tags":["t1"],"action":"reject","fail_closed":true,"reason":"x"}`)}, nil
	})
	srv := NewServer(m, ServerConfig{InternalSecret: []byte("secret-123"), Logger: logger})

	body := `{"domain":"example.com","metadata":{"filter_initial":{"badges":[]}}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/hooks/mail.message.render_meta@1", strings.NewReader(body))
	req.Header.Set("X-Internal-Secret", "secret-123")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["action"] == "reject" || out["fail_closed"] == true || out["reason"] == "x" {
		t.Fatalf("filter output must not override reserved decision fields: %v", out)
	}
	if tags, _ := out["tags"].([]any); len(tags) != 1 || tags[0] != "t1" {
		t.Fatalf("filter output tags not merged: %v", out)
	}
	if !strings.Contains(string(gotInitial), "badges") {
		t.Fatalf("metadata.filter_initial must seed the filter, got %s", gotInitial)
	}
}

func TestNonFilterStageIsNotMergedWithFilters(t *testing.T) {
	if isFilterModeStage("smtp.inbound@1") {
		t.Fatal("smtp.inbound@1 is an action-mode stage")
	}
	if !isFilterModeStage("mail.message.render_meta@1") {
		t.Fatal("mail.message.render_meta@1 must be declared filter-mode by the contract registry")
	}
}
