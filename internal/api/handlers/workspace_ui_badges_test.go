package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type badgeProvider struct {
	calls []plugingo.ProviderRequest
	data  string
}

func (p *badgeProvider) Call(_ context.Context, _ string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	p.calls = append(p.calls, req)
	return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(p.data)}, nil
}

type badgeAccess struct{ granted bool }

func (a *badgeAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return true, nil
}
func (a *badgeAccess) HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error) {
	return a.granted, nil
}

func badgeRouter(t *testing.T, provider *badgeProvider, access *badgeAccess, clock *time.Time) (*gin.Engine, *WorkspacePlatformHandler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := plugin.PluginRecord{
		ID: "crm", Enabled: true, Status: plugin.StatusRunning, ApprovedByOperator: true,
		Manifest: plugin.Manifest{ID: "crm", Providers: &contracts.Providers{UIActions: []contracts.UIActionProvider{
			{ID: "flag", Point: "mail.message.row.badge", LabelKey: "badge.flag"},
			{ID: "organize", Point: "command.actions", LabelKey: "organize"},
			{ID: "pagebadge", Point: "mail.message.row.badge", LabelKey: "x", Page: "ui/x.html"},
		}}},
	}
	h := &WorkspacePlatformHandler{
		Access:        access,
		Provider:      provider,
		InstalledApps: func(context.Context) ([]plugin.PluginRecord, error) { return []plugin.PluginRecord{rec}, nil },
	}
	if clock != nil {
		h.badges.now = func() time.Time { return *clock }
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 9, Address: "member@example.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r)
	return r, h
}

func postBadges(t *testing.T, r *gin.Engine, action, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/workspace/ui-actions/crm/"+action+"/badges", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestUIBadgesBatchCacheAndSanitization(t *testing.T) {
	provider := &badgeProvider{data: `{"badges":{"3":{"label_key":"badge.vip","tone":"success"},"4":{"label_key":"badge.x","tone":"<script>"},"99":{"label_key":"outside","tone":"info"},"5":{"label_key":"","tone":"info"}}}`}
	access := &badgeAccess{granted: true}
	r, _ := badgeRouter(t, provider, access, nil)

	res := postBadges(t, r, "flag", `{"folder":"INBOX","uid_validity":7,"uids":[5,3,4,3]}`)
	if res.Code != 200 {
		t.Fatalf("badges: %d %s", res.Code, res.Body)
	}
	var out struct {
		Badges map[string]uiBadge `json:"badges"`
		Cached bool               `json:"cached"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// 只保留本次请求出现过且字段合法的 UID；未知 tone 降级为 neutral。
	if len(out.Badges) != 2 || out.Badges["3"].Tone != "success" || out.Badges["4"].Tone != "neutral" || out.Cached {
		t.Fatalf("sanitized badges: %#v", out)
	}
	// 一页只产生一次 Provider 调用，且 UID 去重排序。
	if len(provider.calls) != 1 || provider.calls[0].Operation != "badges" || provider.calls[0].MailboxID != 9 ||
		!strings.Contains(string(provider.calls[0].Payload), `"uids":[3,4,5]`) {
		t.Fatalf("provider calls: %#v", provider.calls)
	}
	// 相同页再次请求命中缓存，不再调用 Provider。
	res = postBadges(t, r, "flag", `{"folder":"INBOX","uid_validity":7,"uids":[3,4,5]}`)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"cached":true`) || len(provider.calls) != 1 {
		t.Fatalf("cache: %d %s calls %d", res.Code, res.Body, len(provider.calls))
	}
}

func TestUIBadgesRejectionsAndBudget(t *testing.T) {
	provider := &badgeProvider{data: `{"badges":{}}`}
	access := &badgeAccess{granted: true}
	now := time.Unix(1_700_000_000, 0)
	r, _ := badgeRouter(t, provider, access, &now)

	for name, tc := range map[string]struct {
		action, body string
		code         int
	}{
		"not a badge point": {"organize", `{"folder":"INBOX","uids":[1]}`, 403},
		"page action":       {"pagebadge", `{"folder":"INBOX","uids":[1]}`, 403},
		"unknown action":    {"ghost", `{"folder":"INBOX","uids":[1]}`, 403},
		"no uids":           {"flag", `{"folder":"INBOX","uids":[]}`, 400},
		"no folder":         {"flag", `{"uids":[1]}`, 400},
		"zero uid":          {"flag", `{"folder":"INBOX","uids":[0]}`, 400},
		"too many uids":     {"flag", `{"folder":"INBOX","uids":[` + strings.TrimSuffix(strings.Repeat("1,", badgeMaxUIDs+1), ",") + `]}`, 400},
	} {
		if res := postBadges(t, r, tc.action, tc.body); res.Code != tc.code {
			t.Fatalf("%s: %d %s", name, res.Code, res.Body)
		}
	}
	if len(provider.calls) != 0 {
		t.Fatalf("provider called for rejected requests: %d", len(provider.calls))
	}

	// 预算：每分钟最多 badgeCallsPerMinute 次真实调用（缓存命中不消耗）。
	for i := 1; i <= badgeCallsPerMinute; i++ {
		if res := postBadges(t, r, "flag", `{"folder":"INBOX","uids":[`+strconv.Itoa(i)+`]}`); res.Code != 200 {
			t.Fatalf("call %d: %d", i, res.Code)
		}
	}
	res := postBadges(t, r, "flag", `{"folder":"INBOX","uids":[500]}`)
	if res.Code != http.StatusTooManyRequests || errorCode(t, res) != "BADGE_BUDGET_EXCEEDED" || len(provider.calls) != badgeCallsPerMinute {
		t.Fatalf("budget: %d %s calls %d", res.Code, res.Body, len(provider.calls))
	}
	if res := postBadges(t, r, "flag", `{"folder":"INBOX","uids":[1]}`); res.Code != 200 {
		t.Fatalf("cached page must not need budget: %d", res.Code)
	}
	now = now.Add(61 * time.Second)
	if res := postBadges(t, r, "flag", `{"folder":"INBOX","uids":[500]}`); res.Code != 200 {
		t.Fatalf("budget reset: %d", res.Code)
	}

	// 成员撤销授权后立即拒绝，且不调用 Provider。
	access.granted = false
	before := len(provider.calls)
	if res := postBadges(t, r, "flag", `{"folder":"INBOX","uids":[777]}`); res.Code != 403 || len(provider.calls) != before {
		t.Fatalf("revoked: %d", res.Code)
	}
}
