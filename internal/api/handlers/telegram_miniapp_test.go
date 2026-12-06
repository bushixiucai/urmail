package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/telegrambridge"
)

func TestTelegramMiniAppRequireAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-miniapp-secret-12345"
	h := &TelegramMiniAppHandler{MiniAppSecret: secret}

	r := gin.New()
	r.GET("/protected", h.RequireAuth(), func(c *gin.Context) {
		claims, ok := miniAppClaims(c)
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"uid": claims.TelegramUserID})
	})

	// Missing header -> 401
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/protected", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: got %d, want 401", w.Code)
	}

	// Expired token -> 401
	expiredToken, err := telegrambridge.SignMiniAppToken(secret, telegrambridge.MiniAppClaims{
		TelegramUserID: 42,
		ExpiresAt:      time.Now().UTC().Add(-time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignMiniAppToken: %v", err)
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+expiredToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expired auth: got %d, want 401", w.Code)
	}

	// Valid token fails closed with 503 when Telegram plugin store is not configured
	validToken, err := telegrambridge.SignMiniAppToken(secret, telegrambridge.MiniAppClaims{
		TelegramUserID: 5131924767,
		ExpiresAt:      time.Now().UTC().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignMiniAppToken: %v", err)
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+validToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid auth with nil store: got %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
}

func TestTelegramMiniAppDownloadAttachmentTokenValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-miniapp-secret-12345"
	h := &TelegramMiniAppHandler{MiniAppSecret: secret}

	r := gin.New()
	r.GET("/api/v1/tg-app/download/:token", h.DownloadAttachmentByToken)

	// Garbage token -> 401
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/tg-app/download/not-a-valid-token", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("garbage token: got %d, want 401", w.Code)
	}

	// Cross-domain replay: a valid urmt_ session token must NOT work on /download/:token
	sessionToken, err := telegrambridge.SignMiniAppToken(secret, telegrambridge.MiniAppClaims{
		TelegramUserID: 5131924767,
		ExpiresAt:      time.Now().UTC().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignMiniAppToken: %v", err)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/tg-app/download/"+sessionToken, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("cross-domain session token replay: got %d, want 401", w.Code)
	}

	// Expired attachment download token -> 401
	expiredDL, err := telegrambridge.SignAttachmentDownloadToken(secret, telegrambridge.AttachmentDownloadPayload{
		TelegramUserID: 5131924767,
		MailboxID:      1,
		Folder:         "INBOX",
		UID:            10,
		PartID:         "2",
		ExpiresAt:      time.Now().UTC().Add(-10 * time.Second).Unix(),
	})
	if err != nil {
		t.Fatalf("SignAttachmentDownloadToken: %v", err)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/tg-app/download/"+expiredDL, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expired download token: got %d, want 401", w.Code)
	}
}

func TestTelegramMiniAppOpsAndBatchAuthGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-miniapp-secret-12345"
	h := &TelegramMiniAppHandler{MiniAppSecret: secret}

	r := gin.New()
	r.GET("/api/v1/tg-app/ops/status", h.RequireAuth(), h.OpsStatus)
	r.POST("/api/v1/tg-app/mailboxes/:mailbox_id/messages/batch-action", h.RequireAuth(), h.BatchMailAction)

	// Unauthenticated /ops/status -> 401
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/tg-app/ops/status", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ops/status: got %d, want 401", w.Code)
	}

	// Unauthenticated /batch-action -> 401
	body, _ := json.Marshal(map[string]any{"folder": "INBOX", "uids": []uint32{1}, "action": "read"})
	w = httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/tg-app/mailboxes/1/messages/batch-action", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated batch-action: got %d, want 401", w.Code)
	}

	// Authenticated with nil store: /ops/status -> 503, /batch-action -> 404 (fail-closed)
	validToken, err := telegrambridge.SignMiniAppToken(secret, telegrambridge.MiniAppClaims{
		TelegramUserID: 5131924767,
		ExpiresAt:      time.Now().UTC().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignMiniAppToken: %v", err)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/tg-app/ops/status", nil)
	req.Header.Set("Authorization", "Bearer "+validToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil-store ops/status: got %d, want 503", w.Code)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/tg-app/mailboxes/1/messages/batch-action", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+validToken)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil-store batch-action: got %d, want 503", w.Code)
	}
}

func TestTelegramMiniAppImagePrefsHelpers(t *testing.T) {
	allowAll, trusted := extractImagePrefsFromJSON(json.RawMessage(`{"allow_all_remote_images":true,"trusted_image_senders":"Alice@Example.com, bob@example.com, alice@example.com","density":"cozy"}`))
	if !allowAll {
		t.Fatal("expected allow_all_remote_images=true")
	}
	if len(trusted) != 2 || trusted[0] != "alice@example.com" || trusted[1] != "bob@example.com" {
		t.Fatalf("unexpected trusted senders: %+v", trusted)
	}
	if got := formatTrustedSendersScalar(trusted); got != "alice@example.com,bob@example.com" {
		t.Fatalf("formatTrustedSendersScalar = %q, want alice@example.com,bob@example.com", got)
	}
	addr, ok := normalizeSingleEmail("Alice <ALICE@Example.COM>")
	if !ok || addr != "alice@example.com" {
		t.Fatalf("normalizeSingleEmail = (%q, %v), want (alice@example.com, true)", addr, ok)
	}
	if _, ok := normalizeSingleEmail("not-an-email"); ok {
		t.Fatal("expected invalid email to fail normalization")
	}
}
