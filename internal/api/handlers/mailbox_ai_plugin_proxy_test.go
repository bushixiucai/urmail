package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/webmail"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

type proxyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f proxyRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMailboxAIPluginProxyDisabledReturnsHiddenTargetAnd503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 7,
			Address:   "user@example.com",
		})
		c.Next()
	})

	proxy := &MailboxAIPluginProxy{PlatformPool: nil}
	RegisterNativeMailboxAIPluginProxy(r.Group("/api/v1/mailbox"), proxy)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/ai/target", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for disabled target, got %d body=%s", rec.Code, rec.Body.String())
	}
	var target map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &target); err != nil {
		t.Fatalf("unmarshal target: %v", err)
	}
	if target["enabled"] != false || target["plugin_enabled"] != false {
		t.Fatalf("expected enabled=false & plugin_enabled=false, got %+v", target)
	}

	reqAssist := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/ai/assist", strings.NewReader(`{"operation":"summarize","body":"hi"}`))
	recAssist := httptest.NewRecorder()
	r.ServeHTTP(recAssist, reqAssist)
	if recAssist.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when disabled, got %d", recAssist.Code)
	}
}

func TestMailboxAIPluginProxyForwardEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenSecret string
	var seenCall plugingo.HTTPRequest
	client := &http.Client{
		Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenSecret = r.Header.Get("X-Internal-Secret")
			_ = json.NewDecoder(r.Body).Decode(&seenCall)
			respBody := `{"result":{"revised_text":"Hello."}}`
			envelope, _ := json.Marshal(plugingo.HTTPResponse{
				Status:  200,
				BodyB64: base64.StdEncoding.EncodeToString([]byte(respBody)),
			})
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(string(envelope))),
				Header:     make(http.Header),
			}, nil
		}),
	}

	proxy := &MailboxAIPluginProxy{
		PluginHostURL:  "http://pluginhost.local",
		InternalSecret: []byte("sec-123"),
		HTTPClient:     client,
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/ai/assist", nil)
	proxy.forward(c, 42, http.MethodPost, "/v1/mailbox/assist", "", []byte(`{"operation":"polish","draft":"hello"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if seenSecret != "sec-123" || seenCall.Path != "/v1/mailbox/assist" || seenCall.Headers["X-Urmail-Mailbox-ID"] != "42" {
		t.Fatalf("unexpected forward call: secret=%q call=%+v", seenSecret, seenCall)
	}
}
