package webhook

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// OnAttempt 在每次投递尝试（成功 / 失败 / 授权拒绝 / 订阅撤销）后带稳定结果码被调用，且从不带载荷。
func TestPluginDispatcher_OnAttemptReportsEveryOutcome(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	store := newMemPluginDeliveryStore(PluginSubscription{
		PluginID: "sink", EventType: "plugin.crm.deal.won.v1", Enabled: true, SigningSecret: []byte("secret-secret-secret"),
	})
	status := http.StatusAccepted
	allow := true
	type seen struct {
		eventType string
		outcome   string
		http      int
	}
	var got []seen
	d, err := NewPluginDispatcher(store, PluginDeliveryConfig{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})},
		Now:       func() time.Time { return now },
		Authorize: func(context.Context, PluginDelivery) (bool, error) { return allow, nil },
		OnAttempt: func(_ context.Context, del PluginDelivery, a PluginDeliveryAttempt) {
			s := seen{eventType: del.EventType, outcome: a.Outcome}
			if a.HTTPStatus != nil {
				s.http = *a.HTTPStatus
			}
			got = append(got, s)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	payload := []byte(`{"event":"plugin.crm.deal.won.v1"}`)
	dispatch := func(eventID int64) error {
		return d.DispatchEvent(ctx, 1, eventID, "plugin.crm.deal.won.v1", payload)
	}

	if err := dispatch(1); err != nil {
		t.Fatal(err)
	}
	status = http.StatusInternalServerError
	if err := dispatch(2); err == nil {
		t.Fatal("a 500 must surface as an error")
	}
	allow = false
	if err := dispatch(3); err != nil {
		t.Fatal(err)
	}
	// 授权拒绝发生在入队阶段（dispatch 的 authorize）时不会产生投递，也就没有尝试。
	want := []seen{
		{"plugin.crm.deal.won.v1", "ok", 202},
		{"plugin.crm.deal.won.v1", "http_500", 500},
	}
	if len(got) != len(want) {
		t.Fatalf("attempts = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("attempt %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// 重试时的授权复核拒绝：直接走 DeliverAttempt（与 ProcessDueRetries 同一路径）。
	got = nil
	del := PluginDelivery{ID: 50, TenantID: 1, PluginID: "sink", EventID: 50, EventType: "plugin.crm.deal.won.v1", Payload: payload, Attempt: 1}
	store.deliveries[50] = del
	if err := d.DeliverAttempt(ctx, PluginSubscription{PluginID: "sink", Enabled: true, SigningSecret: []byte("secret-secret-secret")}, del); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].outcome != "authorization_denied" {
		t.Fatalf("denied attempt = %+v", got)
	}
}
