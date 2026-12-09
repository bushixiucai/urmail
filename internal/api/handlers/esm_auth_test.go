package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type fakeESMAuthStore struct {
	plugins map[string]ESMAuthRecord
	themes  map[string]ESMAuthRecord
}

func (f *fakeESMAuthStore) SetPluginESMAuth(_ context.Context, pluginID string, authorized bool, actorUserID int64, _ string) (ESMAuthRecord, error) {
	rec, ok := f.plugins[pluginID]
	if !ok {
		return ESMAuthRecord{}, plugin.ErrPluginNotFound
	}
	rec.ESMAuthorized = authorized
	if authorized {
		now := time.Now().UTC()
		rec.ESMAuthorizedPublisher = rec.Publisher
		rec.ESMAuthorizedAt = &now
		rec.ESMAuthorizedBy = &actorUserID
	} else {
		rec.ESMAuthorizedPublisher = ""
		rec.ESMAuthorizedAt = nil
		rec.ESMAuthorizedBy = nil
	}
	f.plugins[pluginID] = rec
	return rec, nil
}

func (f *fakeESMAuthStore) SetThemeESMAuth(_ context.Context, themeID string, authorized bool, actorUserID int64, _ string) (ESMAuthRecord, error) {
	rec, ok := f.themes[themeID]
	if !ok {
		return ESMAuthRecord{}, theme.ErrThemeNotFound
	}
	rec.ESMAuthorized = authorized
	if authorized {
		now := time.Now().UTC()
		rec.ESMAuthorizedPublisher = rec.Publisher
		rec.ESMAuthorizedAt = &now
		rec.ESMAuthorizedBy = &actorUserID
	} else {
		rec.ESMAuthorizedPublisher = ""
		rec.ESMAuthorizedAt = nil
		rec.ESMAuthorizedBy = nil
	}
	f.themes[themeID] = rec
	return rec, nil
}

func TestShouldRevokeESMAuth(t *testing.T) {
	cases := []struct {
		name     string
		prevPub  string
		nextPub  string
		prevMode string
		nextMode string
		want     bool
	}{
		{"same publisher and already esm", "urmail-official", "urmail-official", "esm", "esm", false},
		{"publisher changed", "urmail-official", "third-party", "esm", "esm", true},
		{"publisher case insensitive match", "UrMail-Official", "urmail-official", "esm", "esm", false},
		{"switched from iframe to esm", "urmail-official", "urmail-official", "iframe", "esm", true},
		{"switched from isolated to esm", "urmail-official", "urmail-official", "isolated", "esm", true},
		{"switched from empty to esm", "urmail-official", "urmail-official", "", "esm", true},
		{"switched from esm to iframe", "urmail-official", "urmail-official", "esm", "iframe", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldRevokeESMAuth(tc.prevPub, tc.nextPub, tc.prevMode, tc.nextMode); got != tc.want {
				t.Fatalf("ShouldRevokeESMAuth(%q, %q, %q, %q) = %v, want %v",
					tc.prevPub, tc.nextPub, tc.prevMode, tc.nextMode, got, tc.want)
			}
		})
	}
}

func TestESMAuthHandler_SuperAdminStepUpAuthorizeAndRevoke(t *testing.T) {
	gin.SetMode(gin.TestMode)

	st := &fakeESMAuthStore{
		plugins: map[string]ESMAuthRecord{
			"urmail-ai": {ID: "urmail-ai", Kind: "plugin", Publisher: "urmail-official"},
		},
		themes: map[string]ESMAuthRecord{
			"frost": {ID: "frost", Kind: "theme", Publisher: "urmail-official"},
		},
	}

	h := &ESMAuthHandler{
		Store: st,
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "valid-stepup" {
				return "", errors.New("bad step-up")
			}
			return "totp", nil
		},
	}

	r := gin.New()
	r.POST("/api/v1/console/plugins/:plugin_id/esm-auth", func(c *gin.Context) {
		if c.GetHeader("X-Test-Role") == "super" {
			c.Set(middleware.ContextUserID, int64(7))
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 7, IsSuperAdmin: true})
		} else if c.GetHeader("X-Test-Role") == "mail_admin" {
			c.Set(middleware.ContextUserID, int64(8))
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 8, IsSuperAdmin: false})
		}
		h.AuthorizePluginESM(c)
	})
	r.POST("/api/v1/console/themes/:theme_id/esm-auth", func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(7))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 7, IsSuperAdmin: true})
		h.AuthorizeThemeESM(c)
	})

	// 1. Non-super-admin -> 403.
	reqNonSuper := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/plugins/urmail-ai/esm-auth",
		bytes.NewBufferString(`{"authorized":true,"step_up_token":"valid-stepup"}`))
	reqNonSuper.Header.Set("Content-Type", "application/json")
	reqNonSuper.Header.Set("X-Test-Role", "mail_admin")
	wNonSuper := httptest.NewRecorder()
	r.ServeHTTP(wNonSuper, reqNonSuper)
	if wNonSuper.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-super-admin, got %d", wNonSuper.Code)
	}

	// 2. Missing step-up token -> 403.
	reqNoStep := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/plugins/urmail-ai/esm-auth",
		bytes.NewBufferString(`{"authorized":true}`))
	reqNoStep.Header.Set("Content-Type", "application/json")
	reqNoStep.Header.Set("X-Test-Role", "super")
	wNoStep := httptest.NewRecorder()
	r.ServeHTTP(wNoStep, reqNoStep)
	if wNoStep.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing step-up, got %d", wNoStep.Code)
	}

	// 3. Invalid step-up token -> 403.
	reqBadStep := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/plugins/urmail-ai/esm-auth",
		bytes.NewBufferString(`{"authorized":true,"step_up_token":"wrong"}`))
	reqBadStep.Header.Set("Content-Type", "application/json")
	reqBadStep.Header.Set("X-Test-Role", "super")
	wBadStep := httptest.NewRecorder()
	r.ServeHTTP(wBadStep, reqBadStep)
	if wBadStep.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid step-up, got %d", wBadStep.Code)
	}

	// 4. Valid super-admin + Step-Up approve plugin -> 200.
	reqApprove := httptest.NewRequest(http.MethodPost, "/api/v1/console/plugins/urmail-ai/esm-auth",
		bytes.NewBufferString(`{"authorized":true,"step_up_token":"valid-stepup","reason":"verified"}`))
	reqApprove.Header.Set("Content-Type", "application/json")
	reqApprove.Header.Set("X-Test-Role", "super")
	wApprove := httptest.NewRecorder()
	r.ServeHTTP(wApprove, reqApprove)
	if wApprove.Code != http.StatusOK {
		t.Fatalf("expected 200 for approve, got %d body=%s", wApprove.Code, wApprove.Body.String())
	}
	var got ESMAuthRecord
	if err := json.Unmarshal(wApprove.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.ESMAuthorized || got.ESMAuthorizedPublisher != "urmail-official" || got.ESMAuthorizedBy == nil || *got.ESMAuthorizedBy != 7 || got.ESMAuthorizedAt == nil {
		t.Fatalf("unexpected approved ESMAuthRecord: %+v", got)
	}

	// 5. Revoke plugin -> 200.
	reqRevoke := httptest.NewRequest(http.MethodPost, "/api/v1/console/plugins/urmail-ai/esm-auth",
		bytes.NewBufferString(`{"authorized":false,"step_up_token":"valid-stepup"}`))
	reqRevoke.Header.Set("Content-Type", "application/json")
	reqRevoke.Header.Set("X-Test-Role", "super")
	wRevoke := httptest.NewRecorder()
	r.ServeHTTP(wRevoke, reqRevoke)
	if wRevoke.Code != http.StatusOK {
		t.Fatalf("expected 200 for revoke, got %d", wRevoke.Code)
	}
	var revoked ESMAuthRecord
	if err := json.Unmarshal(wRevoke.Body.Bytes(), &revoked); err != nil {
		t.Fatalf("decode revoke response: %v", err)
	}
	if revoked.ESMAuthorized || revoked.ESMAuthorizedPublisher != "" || revoked.ESMAuthorizedAt != nil || revoked.ESMAuthorizedBy != nil {
		t.Fatalf("expected cleared ESMAuthRecord on revoke, got %+v", revoked)
	}

	// 6. Approve theme -> 200.
	reqTheme := httptest.NewRequest(http.MethodPost, "/api/v1/console/themes/frost/esm-auth",
		bytes.NewBufferString(`{"authorized":true,"step_up_token":"valid-stepup"}`))
	reqTheme.Header.Set("Content-Type", "application/json")
	wTheme := httptest.NewRecorder()
	r.ServeHTTP(wTheme, reqTheme)
	if wTheme.Code != http.StatusOK {
		t.Fatalf("expected 200 for theme approve, got %d body=%s", wTheme.Code, wTheme.Body.String())
	}
	var gotTheme ESMAuthRecord
	if err := json.Unmarshal(wTheme.Body.Bytes(), &gotTheme); err != nil {
		t.Fatalf("decode theme response: %v", err)
	}
	if !gotTheme.ESMAuthorized || gotTheme.Kind != "theme" || gotTheme.ESMAuthorizedPublisher != "urmail-official" {
		t.Fatalf("unexpected theme ESMAuthRecord: %+v", gotTheme)
	}
}
