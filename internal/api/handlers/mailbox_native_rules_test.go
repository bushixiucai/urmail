package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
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
	sieveDir := filepath.Join(storageRoot, "mail", "sieve", "urmail.cn")
	if err := os.MkdirAll(sieveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyScript := "require [\"copy\"];\r\nif true\r\n{\r\n\tredirect :copy \"dest@gmail.com\";\r\n\tkeep;\r\n}\r\n"
	if err := os.WriteFile(filepath.Join(sieveDir, "tiger.sieve"), []byte(legacyScript), 0o640); err != nil {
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
			Address:   "tiger@urmail.cn",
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

func TestSanitizeFlagsAllowsCustomLabelKeywords(t *testing.T) {
	got := sanitizeFlags([]string{`\Seen`, `$urmail_l_12`, `$urmail_l_abc`, `$malicious_flag`, `bad flag`})
	want := []string{`\Seen`, `$urmail_l_12`, `$urmail_l_abc`}
	if !slices.Equal(got, want) {
		t.Fatalf("sanitizeFlags=%v want=%v", got, want)
	}
}
