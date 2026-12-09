package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/sieve"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakeRulesTakeoverStore struct {
	script    string
	mode      string
	takenOver bool
}

func (f *fakeRulesTakeoverStore) Sieve(context.Context, int64, int64) (string, string, error) {
	return f.script, f.mode, nil
}

func (f *fakeRulesTakeoverStore) SaveSieve(_ context.Context, _, _ int64, script, expected string) (bool, error) {
	if f.mode != "managed" || f.script != expected {
		return false, nil
	}
	f.script = script
	return true, nil
}

func (f *fakeRulesTakeoverStore) TakeoverLegacySieve(_ context.Context, _, _ int64, script string) (bool, error) {
	if f.mode != "legacy_v80" {
		return false, nil
	}
	f.mode = "managed"
	f.script = script
	f.takenOver = true
	return true, nil
}

type fakeSieveActivator struct {
	activated bool
}

func (f *fakeSieveActivator) ActivateSieve(context.Context, int64, int64, string) error {
	f.activated = true
	return nil
}

func TestLegacyRulesPreviewAndTakeover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	storageRoot := t.TempDir()
	sieveDir := filepath.Join(storageRoot, "mail", "sieve", "example.com")
	if err := os.MkdirAll(sieveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyScript := "require [\"copy\"];\r\nif true\r\n{\r\n\tredirect :copy \"dest@gmail.com\";\r\n\tkeep;\r\n}\r\n"
	if err := os.WriteFile(filepath.Join(sieveDir, "alice.sieve"), []byte(legacyScript), 0o640); err != nil {
		t.Fatal(err)
	}

	st := &fakeRulesTakeoverStore{mode: "legacy_v80"}
	act := &fakeSieveActivator{}
	h := &MailboxNativeHandler{
		Enabled:     true,
		Auth:        fakeMailboxAuth{},
		Sessions:    &fakeMailboxSessions{},
		StorageRoot: storageRoot,
		Rules:       st,
		Sieve:       act,
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 2,
			Address:   "alice@example.com",
		})
		c.Next()
	})
	r.GET("/rules", h.GetRules)
	r.POST("/rules/takeover", h.TakeoverRules)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/rules", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rules status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		State        string      `json:"state"`
		LegacyScript string      `json:"legacy_script"`
		Lossless     bool        `json:"lossless"`
		ParsedRules  sieve.Rules `json:"parsed_rules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "legacy_managesieve" || !got.Lossless || got.ParsedRules.Forwarding == nil || got.ParsedRules.Forwarding.Target != "dest@gmail.com" {
		t.Fatalf("unexpected legacy preview: %+v", got)
	}

	body := bytes.NewBufferString(`{"use_parsed":true,"confirmed":true}`)
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/rules/takeover", body)
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /rules/takeover status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if !st.takenOver || !act.activated || st.mode != "managed" {
		t.Fatalf("takeover did not transition and activate: store=%+v act=%+v", st, act)
	}
}

func TestLegacyRulesMissingFileFallbackAllowsDirectEdit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	storageRoot := t.TempDir()

	st := &fakeRulesTakeoverStore{mode: "legacy_v80"}
	act := &fakeSieveActivator{}
	h := &MailboxNativeHandler{
		Enabled:     true,
		Auth:        fakeMailboxAuth{},
		Sessions:    &fakeMailboxSessions{},
		StorageRoot: storageRoot,
		Rules:       st,
		Sieve:       act,
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 2,
			Address:   "bob@example.com",
		})
		c.Next()
	})
	r.GET("/rules", h.GetRules)
	r.PUT("/rules", h.PutRules)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/rules", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rules status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		State   string `json:"state"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "active" || got.Version != sieve.Digest("") {
		t.Fatalf("expected active empty state when legacy file missing, got %+v", got)
	}

	putBody := bytes.NewBufferString(`{"confirmed":true,"expected_version":"` + got.Version + `","rules":{"rules":[{"header":"subject","match":"contains","value":"hello","action":"fileinto","folder":"Archive"}]}}`)
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/rules", putBody)
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("PUT /rules status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if !st.takenOver || !act.activated || st.mode != "managed" {
		t.Fatalf("PUT /rules did not auto-transition missing legacy file to managed: store=%+v act=%+v", st, act)
	}
}

func TestSanitizeFlagsAllowsCustomLabelKeywords(t *testing.T) {
	got := sanitizeFlags([]string{`\Seen`, `$urmail_l_12`, `$urmail_l_abc`, `$malicious_flag`, `bad flag`})
	want := []string{`\Seen`, `$urmail_l_12`, `$urmail_l_abc`}
	if !slices.Equal(got, want) {
		t.Fatalf("sanitizeFlags=%v want=%v", got, want)
	}
}

func TestVerifiedForwardingTargetCannotBeRemovedWhileInUse(t *testing.T) {
	f := newIDNDBHarness(t)
	domain := f.scalar("INSERT INTO domains(tenant_id,fqdn,status,verified_at,verification_token) VALUES($1,'forward.example.test','active',now(),'token') RETURNING id", f.tenant)
	mailbox := f.scalar("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'qa','qa@forward.example.test','fixture-hash','active') RETURNING id", f.tenant, domain)
	const destination = "target@example.test"
	target := f.scalar("INSERT INTO mailbox_forwarding_targets(tenant_id,mailbox_id,target_email,verified_at) VALUES($1,$2,$3,now()) RETURNING id", f.tenant, mailbox, destination)

	token := "verified-forwarding-fixture"
	hash := mailboxprincipal.HashToken(token)
	sessions := &fakeMailboxSessions{byHash: map[string]webmail.Session{hash: {
		TokenHash: hash, TenantID: f.tenant, MailboxID: mailbox, Address: "qa@forward.example.test", ExpiresAt: time.Now().Add(time.Hour),
	}}}
	h := &MailboxNativeHandler{
		Enabled: true, Auth: fakeMailboxAuth{}, Sessions: sessions, Pool: f.platform,
		Rules: StoreMailboxRules{Pool: f.platform}, Sieve: &fakeActivator{},
	}
	r := newSettingsTestRouter(h, sessions)
	r.DELETE("/targets/:id", middleware.RequireMailboxAuth(sessions), h.DeleteForwardingTarget)
	enable := sieve.Rules{Forwarding: &sieve.Forwarding{Enabled: true, Target: destination, KeepCopy: true}}
	save := func(rules sieve.Rules, version string) *httptest.ResponseRecorder {
		t.Helper()
		return settingsRequest(t, r, token, http.MethodPut, "/api/v1/mailbox/rules", map[string]any{"rules": rules, "confirmed": true, "expected_version": version})
	}
	w := save(enable, sieve.Digest(""))
	if w.Code != http.StatusOK {
		t.Fatalf("enable verified forwarding: %d %s", w.Code, w.Body.String())
	}
	var saved struct{ Version string }
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	targetPath := fmt.Sprintf("/targets/%d", target)
	w = settingsRequest(t, r, token, http.MethodDelete, targetPath, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "FORWARDING_TARGET_IN_USE") {
		t.Fatalf("removed active target: %d %s", w.Code, w.Body.String())
	}
	if w = save(sieve.Rules{}, saved.Version); w.Code != http.StatusOK {
		t.Fatalf("disable forwarding: %d %s", w.Code, w.Body.String())
	}
	if w = settingsRequest(t, r, token, http.MethodDelete, targetPath, nil); w.Code != http.StatusOK {
		t.Fatalf("remove disabled target: %d %s", w.Code, w.Body.String())
	}
}
