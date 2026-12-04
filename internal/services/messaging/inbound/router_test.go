package inbound

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type stubRouteStore struct {
	routes []Route
}

func (s *stubRouteStore) ListEnabledRoutes(_ context.Context, tenantID int64) ([]Route, error) {
	var out []Route
	for _, r := range s.routes {
		if r.TenantID == tenantID && r.Enabled {
			out = append(out, r)
		}
	}
	return out, nil
}

func TestRouter_PatternPrecedenceAndDeliverFlag(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	store := &stubRouteStore{
		routes: []Route{
			{ID: 1, TenantID: 1, Pattern: "*", Action: ActionWebhookOnly, WebhookURL: "https://hook.test/all", Enabled: true},
			{ID: 2, TenantID: 1, Pattern: "*@example.com", Action: ActionWebhookAndDeliver, WebhookURL: "https://hook.test/domain", Enabled: true},
			{ID: 3, TenantID: 1, Pattern: "alerts-*@example.com", Action: ActionWebhookOnly, WebhookURL: "https://hook.test/alerts", Enabled: true},
			{ID: 4, TenantID: 1, Pattern: "alerts-vip@example.com", Action: ActionWebhookAndDeliver, WebhookURL: "https://hook.test/vip", Enabled: true},
		},
	}

	router, err := NewRouter(Options{
		Store:         store,
		SigningSecret: []byte("super-secret-signing-key"),
		RawBaseURL:    "https://mail.example.com",
		RawURLTTL:     10 * time.Minute,
		Clock:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}

	tests := []struct {
		name        string
		to          string
		wantRouteID int64
		wantDeliver bool
	}{
		{"exact", "alerts-vip@example.com", 4, true},
		{"prefix", "alerts-billing@example.com", 3, false},
		{"domain catch-all", "support@example.com", 2, true},
		{"general wildcard", "other@otherdomain.org", 1, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := router.Route(context.Background(), InboundMessage{
				TenantID:     1,
				MessageID:    "msg-1",
				From:         "sender@remote.org",
				To:           tc.to,
				Subject:      "Inbound",
				TextBody:     "hello",
				RawObjectKey: "raw/1/msg-1.eml",
			})
			if err != nil {
				t.Fatalf("Route() error = %v", err)
			}
			if !res.Matched || res.Route == nil {
				t.Fatalf("expected match, got unmatched")
			}
			if res.Route.ID != tc.wantRouteID {
				t.Fatalf("Route.ID = %d, want %d", res.Route.ID, tc.wantRouteID)
			}
			if res.DeliverToMailbox != tc.wantDeliver {
				t.Fatalf("DeliverToMailbox = %v, want %v", res.DeliverToMailbox, tc.wantDeliver)
			}
			if res.RawMIMEURL == "" || res.RawMIMEToken == "" {
				t.Fatalf("expected signed RawMIMEURL and token")
			}

			var decoded WebhookPayload
			if err := json.Unmarshal(res.PayloadJSON, &decoded); err != nil {
				t.Fatalf("unmarshal PayloadJSON: %v", err)
			}
			if decoded.RawMIMEURL != res.RawMIMEURL {
				t.Fatalf("payload raw_mime_url mismatch")
			}
		})
	}
}

func TestRouter_RawMIMETokenVerificationAndTTL(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	store := &stubRouteStore{
		routes: []Route{
			{ID: 1, TenantID: 1, Pattern: "support@example.com", Action: ActionWebhookOnly, WebhookURL: "https://hook.test/support", Enabled: true},
		},
	}

	router, err := NewRouter(Options{
		Store:         store,
		SigningSecret: []byte("secret-key"),
		RawBaseURL:    "https://mail.example.com",
		RawURLTTL:     5 * time.Minute,
		Clock:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}

	res, err := router.Route(context.Background(), InboundMessage{
		TenantID:     1,
		MessageID:    "msg-42",
		From:         "user@outside.org",
		To:           "support@example.com",
		Subject:      "Help",
		RawObjectKey: "raw/1/msg-42.eml",
	})
	if err != nil {
		t.Fatalf("Route() error = %v", err)
	}

	claims, err := router.VerifyRawMIMEToken(res.RawMIMEToken, now.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("VerifyRawMIMEToken() before expiry error = %v", err)
	}
	if claims.TenantID != 1 || claims.MessageID != "msg-42" || claims.RawObjectKey != "raw/1/msg-42.eml" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Tampered token rejected.
	if _, err := router.VerifyRawMIMEToken(res.RawMIMEToken+"x", now.Add(time.Minute)); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Expired token rejected.
	if _, err := router.VerifyRawMIMEToken(res.RawMIMEToken, now.Add(6*time.Minute)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken, got %v", err)
	}
}

func TestRouter_NoMatchDeliversToMailbox(t *testing.T) {
	store := &stubRouteStore{
		routes: []Route{
			{ID: 1, TenantID: 1, Pattern: "specific@example.com", Action: ActionWebhookOnly, WebhookURL: "https://hook.test", Enabled: true},
		},
	}
	router, err := NewRouter(Options{
		Store:         store,
		SigningSecret: []byte("secret-key"),
	})
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}

	res, err := router.Route(context.Background(), InboundMessage{
		TenantID: 1,
		To:       "normal@example.com",
	})
	if err != nil {
		t.Fatalf("Route() error = %v", err)
	}
	if res.Matched || !res.DeliverToMailbox {
		t.Fatalf("expected unmatched with DeliverToMailbox=true, got %+v", res)
	}
}
