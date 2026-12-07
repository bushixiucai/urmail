package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type stubSetupStore struct {
	initialized bool
	lastInput   SetupBootstrapInput
}

func (s *stubSetupStore) GetSetupState(_ context.Context) (SetupState, error) {
	return SetupState{Initialized: s.initialized}, nil
}

func (s *stubSetupStore) Bootstrap(_ context.Context, in SetupBootstrapInput) (SetupBootstrapResult, error) {
	if s.initialized {
		return SetupBootstrapResult{}, ErrSetupAlreadyInitialized
	}
	s.initialized = true
	s.lastInput = in
	return SetupBootstrapResult{TenantID: 1, DomainID: 10, MailboxID: 20, UserID: 30}, nil
}

func TestSetupBootstrap(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("status reflects initialized and setup_enabled", func(t *testing.T) {
		store := &stubSetupStore{initialized: false}
		h := &SetupBootstrapHandler{Store: store, SetupToken: "secret-setup-token"}
		r := gin.New()
		h.RegisterRoutes(r)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/setup/status", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var resp map[string]bool
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["initialized"] || !resp["setup_enabled"] {
			t.Fatalf("expected initialized=false setup_enabled=true, got %v", resp)
		}
	})

	t.Run("bootstrap rejects invalid X-Setup-Token", func(t *testing.T) {
		h := &SetupBootstrapHandler{Store: &stubSetupStore{}, SetupToken: "correct-token"}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"domain":   "example.com",
			"email":    "admin@example.com",
			"password": "strong-password-123",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/setup/bootstrap", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Setup-Token", "wrong-token")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("bootstrap succeeds once and returns 409 ALREADY_INITIALIZED on second call", func(t *testing.T) {
		store := &stubSetupStore{}
		h := &SetupBootstrapHandler{Store: store, SetupToken: "correct-token"}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"domain":     "example.com",
			"email":      "admin@example.com",
			"password":   "strong-password-123",
			"brand_name": "Acme Mail",
		})
		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/setup/bootstrap", bytes.NewReader(body))
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("X-Setup-Token", "correct-token")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
		}
		var resp1 map[string]any
		_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
		if resp1["initialized"] != true || !strings.HasPrefix(resp1["mfa_provisioning_uri"].(string), "otpauth://totp/") {
			t.Fatalf("unexpected bootstrap response: %v", resp1)
		}
		if store.lastInput.Domain != "example.com" || store.lastInput.Email != "admin@example.com" {
			t.Fatalf("unexpected persisted input: %+v", store.lastInput)
		}

		// Second call must return 409 ALREADY_INITIALIZED.
		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/setup/bootstrap", bytes.NewReader(body))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("X-Setup-Token", "correct-token")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		if w2.Code != http.StatusConflict {
			t.Fatalf("expected 409 on second bootstrap, got %d: %s", w2.Code, w2.Body.String())
		}
		var errBody struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w2.Body.Bytes(), &errBody)
		if errBody.Error.Code != "ALREADY_INITIALIZED" {
			t.Fatalf("expected ALREADY_INITIALIZED, got %q", errBody.Error.Code)
		}
	})
}
