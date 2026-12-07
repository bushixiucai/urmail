package handlers

import (
	"bytes"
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

func TestMailboxExternalPluginProxyStatusWhenDisabled(t *testing.T) {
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

	proxy := &MailboxExternalPluginProxy{PlatformPool: nil}
	RegisterNativeMailboxExternalPluginProxy(r.Group("/api/v1/mailbox"), proxy)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/external/status", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for disabled external status, got %d body=%s", rec.Code, rec.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if status["enabled"] != false || status["allow_user_binding"] != false {
		t.Fatalf("expected enabled=false & allow_user_binding=false, got %+v", status)
	}

	reqTest := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/external/accounts/test", strings.NewReader(`{}`))
	recTest := httptest.NewRecorder()
	r.ServeHTTP(recTest, reqTest)
	if recTest.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when disabled, got %d", recTest.Code)
	}
}

func TestMailboxExternalPluginProxyCallPluginRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	attBytes := []byte("%PDF-1.4\nhello")
	pluginPayload, _ := json.Marshal(map[string]string{
		"filename":     "../../evil\r\nreport.pdf",
		"content_type": "application/pdf",
		"content_b64":  base64.StdEncoding.EncodeToString(attBytes),
	})
	pluginRespBytes, _ := json.Marshal(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		BodyB64: base64.StdEncoding.EncodeToString(pluginPayload),
	})

	proxy := &MailboxExternalPluginProxy{
		PluginHostURL:  "http://plugin-host.test",
		InternalSecret: []byte("sec-123"),
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("X-Internal-Secret") != "sec-123" {
					t.Fatalf("missing X-Internal-Secret")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(pluginRespBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/external/accounts/1/messages/2/attachments/3", nil)

	status, respBody, ok := proxy.callPlugin(c, 7, http.MethodGet, "/v1/external/accounts/1/messages/2/attachments/3", "", nil, 36<<20)
	if !ok || status != http.StatusOK {
		t.Fatalf("callPlugin failed: ok=%v status=%d", ok, status)
	}
	disp := attachmentContentDisposition("../../evil\r\nreport.pdf", "3")
	if !strings.Contains(disp, "attachment") || !strings.Contains(disp, "report.pdf") || strings.ContainsAny(disp, "\r\n") {
		t.Fatalf("unexpected Content-Disposition: %q", disp)
	}
	if !bytes.Contains(respBody, []byte("application/pdf")) {
		t.Fatalf("unexpected respBody: %s", string(respBody))
	}
}
