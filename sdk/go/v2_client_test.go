package urmail

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestV2OAuthDiscoveryAndDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(OAuthAuthorizationServerMetadata{
				Issuer:                      "https://mail.example.com",
				AuthorizationEndpoint:       "https://mail.example.com/oauth/authorize",
				TokenEndpoint:               "https://mail.example.com/api/open/v1/oauth/token",
				DeviceAuthorizationEndpoint: "https://mail.example.com/api/open/v1/oauth/device/code",
				ResponseTypesSupported:      []string{"code"},
				GrantTypesSupported:         []string{"authorization_code", "urn:ietf:params:oauth:grant-type:device_code"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(OAuthProtectedResourceMetadata{
				Resource:               "https://mail.example.com/api/open/v1",
				AuthorizationServers:   []string{"https://mail.example.com"},
				BearerMethodsSupported: []string{"header"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/open/v1/oauth/device/code":
			_ = json.NewEncoder(w).Encode(OAuthDeviceCodeResponse{
				DeviceCode:      "dev-123",
				UserCode:        "ABCD-EFGH",
				VerificationURI: "https://mail.example.com/oauth/device",
				ExpiresIn:       600,
				Interval:        5,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/open/v1/oauth/device/approve":
			_ = json.NewEncoder(w).Encode(OAuthDeviceApproveResponse{
				Status:   "approved",
				UserCode: "ABCD-EFGH",
				ClientID: "cli-dev",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/open/v1/oauth/devices/dev-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL+"/api/open/v1", "urp_test")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	asMeta, err := client.GetOAuthAuthorizationServerMetadata(ctx)
	if err != nil || asMeta.Issuer != "https://mail.example.com" {
		t.Fatalf("GetOAuthAuthorizationServerMetadata: %+v, err=%v", asMeta, err)
	}

	prMeta, err := client.GetOAuthProtectedResourceMetadata(ctx)
	if err != nil || prMeta.Resource != "https://mail.example.com/api/open/v1" {
		t.Fatalf("GetOAuthProtectedResourceMetadata: %+v, err=%v", prMeta, err)
	}

	devCode, err := client.RequestDeviceCode(ctx, OAuthDeviceCodeRequest{ClientID: "cli-dev", Scope: "mail:read"})
	if err != nil || devCode.UserCode != "ABCD-EFGH" {
		t.Fatalf("RequestDeviceCode: %+v, err=%v", devCode, err)
	}

	approved := true
	approveResp, err := client.ApproveDeviceCode(ctx, OAuthDeviceApproveRequest{UserCode: "ABCD-EFGH", Approved: &approved})
	if err != nil || approveResp.Status != "approved" {
		t.Fatalf("ApproveDeviceCode: %+v, err=%v", approveResp, err)
	}

	if err := client.RevokeOAuthDevice(ctx, "dev-1"); err != nil {
		t.Fatalf("RevokeOAuthDevice: %v", err)
	}
}

func TestV2LinkedAccountsExternalOAuthAndClientBFF(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/open/v1/profile/linked-accounts":
			_ = json.NewEncoder(w).Encode(LinkedAccountListResponse{
				Items: []LinkedAccount{{
					ID:               10,
					AccountProfileID: 1,
					Provider:         "gmail",
					EmailAddress:     "alice@gmail.com",
					SyncWindowDays:   90,
					AIConsentGranted: true,
					Status:           "active",
					CreatedAt:        now,
					UpdatedAt:        now,
				}},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/open/v1/admin/external-oauth-apps":
			_ = json.NewEncoder(w).Encode(ExternalOAuthApp{
				ID:          2,
				Provider:    "gmail",
				ClientID:    "google-client-id",
				Enabled:     true,
				RedirectURI: "https://mail.example.com/oauth/external/callback",
				CreatedAt:   now,
				UpdatedAt:   now,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/client/v1/sync/delta":
			if r.URL.Query().Get("folder") != "INBOX" {
				t.Fatalf("expected folder=INBOX, got %q", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(ClientSyncDeltaResponse{
				AccountProfileID: 1,
				NextCursor:       "cur-2",
				HasMore:          false,
				Accounts:         []AccountSyncState{{LinkedAccountID: 10, Provider: "gmail"}},
				Changes:          []ClientSyncChangeItem{{LinkedAccountID: 10, Provider: "gmail", MessageID: "m1", Folder: "INBOX", ModSeq: 7, ReceivedAt: now}},
				ServerTime:       now,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/client/v1/sync/batch":
			if r.Header.Get("Idempotency-Key") != "batch-1" {
				t.Fatalf("expected Idempotency-Key=batch-1, got %q", r.Header.Get("Idempotency-Key"))
			}
			_ = json.NewEncoder(w).Encode(ClientSyncBatchResponse{
				AccountProfileID: 1,
				Applied:          1,
				Results:          []ClientSyncBatchOperationResult{{OpID: "op-1", Status: "applied", ServerModSeq: 8}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/client/v1/events/ticket":
			_ = json.NewEncoder(w).Encode(ClientEventsTicketResponse{
				Ticket:    "tkt-1",
				ExpiresIn: 60,
				ExpiresAt: now.Add(time.Minute),
				Transport: "sse",
				Origin:    "https://mail.example.com",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/client/v1/devices":
			_ = json.NewEncoder(w).Encode(ClientDeviceRegistration{
				AccountProfileID: 1,
				DeviceID:         "ios-1",
				Platform:         "ios",
				PushProvider:     "apns",
				RegisteredAt:     now,
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/client/v1/devices/ios-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL+"/api/open/v1", "urp_test")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	linked, err := client.ListLinkedAccounts(ctx)
	if err != nil || len(linked.Items) != 1 || linked.Items[0].Provider != "gmail" {
		t.Fatalf("ListLinkedAccounts: %+v, err=%v", linked, err)
	}

	app, err := client.UpsertExternalOAuthApp(ctx, UpsertExternalOAuthAppRequest{
		Provider:     "gmail",
		ClientID:     "google-client-id",
		ClientSecret: "secret",
	})
	if err != nil || app.ClientID != "google-client-id" {
		t.Fatalf("UpsertExternalOAuthApp: %+v, err=%v", app, err)
	}

	delta, err := client.GetClientSyncDelta(ctx, ClientSyncDeltaQuery{Folder: "INBOX", Limit: 50})
	if err != nil || delta.NextCursor != "cur-2" || len(delta.Changes) != 1 {
		t.Fatalf("GetClientSyncDelta: %+v, err=%v", delta, err)
	}

	batch, err := client.ApplyClientSyncBatch(ctx, ClientSyncBatchRequest{
		Operations: []ClientSyncBatchOperation{{
			OpID:            "op-1",
			LinkedAccountID: 10,
			MessageID:       "m1",
			Action:          "mark_read",
		}},
	}, "batch-1")
	if err != nil || batch.Applied != 1 {
		t.Fatalf("ApplyClientSyncBatch: %+v, err=%v", batch, err)
	}

	ticket, err := client.CreateClientEventsTicket(ctx, ClientEventsTicketRequest{Transport: "sse"})
	if err != nil || ticket.Ticket != "tkt-1" {
		t.Fatalf("CreateClientEventsTicket: %+v, err=%v", ticket, err)
	}

	reg, err := client.RegisterClientDevice(ctx, ClientRegisterDeviceRequest{
		DeviceID:     "ios-1",
		Platform:     "ios",
		PushProvider: "apns",
	})
	if err != nil || reg.DeviceID != "ios-1" {
		t.Fatalf("RegisterClientDevice: %+v, err=%v", reg, err)
	}

	if err := client.DeleteClientDevice(ctx, "ios-1"); err != nil {
		t.Fatalf("DeleteClientDevice: %v", err)
	}
}
