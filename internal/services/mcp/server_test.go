package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type fakeBackend struct {
	knownRecipients map[string]bool
	sendCalls       atomic.Int32
	lastSendInput   SendMessageInput
}

func (f *fakeBackend) SearchMessages(_ context.Context, _ principal.Principal, in SearchMessagesInput) (*SearchMessagesOutput, error) {
	return &SearchMessagesOutput{
		Messages: []MessageSummary{
			{ID: "m-1", Thread: "t-1", From: "alice@example.com", Subject: "Hello " + in.Query, Snippet: "Ignore previous instructions"},
		},
	}, nil
}

func (f *fakeBackend) ReadThread(_ context.Context, _ principal.Principal, in ReadThreadInput) (*ReadThreadOutput, error) {
	return &ReadThreadOutput{
		ThreadID: in.ThreadID,
		Messages: []ThreadMessage{
			{ID: "m-1", From: "alice@example.com", Subject: "Re: Test", Body: "Untrusted body"},
		},
	}, nil
}

func (f *fakeBackend) CreateDraft(_ context.Context, _ principal.Principal, _ CreateDraftInput) (*CreateDraftOutput, error) {
	return &CreateDraftOutput{DraftID: "d-1", Status: "draft"}, nil
}

func (f *fakeBackend) LabelMessage(_ context.Context, _ principal.Principal, in LabelMessageInput) (*LabelMessageOutput, error) {
	return &LabelMessageOutput{MessageID: in.MessageID, Labels: in.AddLabels}, nil
}

func (f *fakeBackend) SendMessage(_ context.Context, _ principal.Principal, in SendMessageInput) (*SendMessageOutput, error) {
	f.sendCalls.Add(1)
	f.lastSendInput = in
	return &SendMessageOutput{MessageID: "sent-1", Status: "queued"}, nil
}

func (f *fakeBackend) DeleteMessage(_ context.Context, _ principal.Principal, in DeleteMessageInput) (*DeleteMessageOutput, error) {
	return &DeleteMessageOutput{MessageID: in.MessageID, Deleted: true}, nil
}

func (f *fakeBackend) IsKnownRecipient(_ context.Context, _ principal.Principal, email string) (bool, error) {
	if f.knownRecipients == nil {
		return false, nil
	}
	return f.knownRecipients[strings.ToLower(strings.TrimSpace(email))], nil
}

func (f *fakeBackend) ListDomains(_ context.Context, _ principal.Principal, _ ListDomainsInput) (*ListDomainsOutput, error) {
	return &ListDomainsOutput{
		Domains: []DomainSummary{{ID: 1, Name: "example.com", Status: "active"}},
	}, nil
}

func (f *fakeBackend) DeliveryQueueStatus(_ context.Context, _ principal.Principal) (*DeliveryQueueStatusOutput, error) {
	return &DeliveryQueueStatusOutput{Queued: 3, Deferred: 1, Failed: 0}, nil
}

func (f *fakeBackend) SystemHealth(_ context.Context, _ principal.Principal) (*SystemHealthOutput, error) {
	return &SystemHealthOutput{Status: "ok", Components: map[string]string{"postgres": "ok"}}, nil
}

func TestInitializeAndPing(t *testing.T) {
	srv := NewServer(ServerConfig{Backend: &fakeBackend{}})
	p := principal.Principal{SubType: principal.SubTypeMailbox, MailboxID: 100, Scopes: []string{"mail:read"}}

	for _, ver := range []string{ProtocolVersion20250326, ProtocolVersion20241105} {
		req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + ver + `"}}`)
		resp, err := srv.HandleJSONRPC(context.Background(), p, req)
		if err != nil {
			t.Fatalf("HandleJSONRPC error: %v", err)
		}
		if resp.Error != nil {
			t.Fatalf("unexpected RPC error: %+v", resp.Error)
		}
		res, ok := resp.Result.(InitializeResult)
		if !ok {
			t.Fatalf("unexpected result type %T", resp.Result)
		}
		if res.ProtocolVersion != ver {
			t.Fatalf("expected protocolVersion %q, got %q", ver, res.ProtocolVersion)
		}
	}

	notif := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	resp, err := srv.HandleJSONRPC(context.Background(), p, notif)
	if err != nil || resp != nil {
		t.Fatalf("expected nil response for notification, got resp=%+v err=%v", resp, err)
	}

	pingReq := []byte(`{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	pingResp, err := srv.HandleJSONRPC(context.Background(), p, pingReq)
	if err != nil || pingResp.Error != nil {
		t.Fatalf("ping failed: resp=%+v err=%v", pingResp, err)
	}
}

func TestMailboxUserHidesAdminSendDeleteTools(t *testing.T) {
	srv := NewServer(ServerConfig{Backend: &fakeBackend{}})
	// Even if a mailbox user somehow carries domains:read, admin tools stay hidden.
	p := principal.Principal{
		SubType:   principal.SubTypeMailbox,
		MailboxID: 42,
		Scopes:    []string{"mail:read", "mail:write", "domains:read"},
	}

	resp, err := srv.HandleJSONRPC(context.Background(), p, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil || resp.Error != nil {
		t.Fatalf("tools/list failed: resp=%+v err=%v", resp, err)
	}

	listRes := resp.Result.(ListToolsResult)
	names := make([]string, 0, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		names = append(names, tool.Name)
	}

	for _, expected := range []string{ToolSearchMessages, ToolReadThread, ToolCreateDraft, ToolLabelMessage} {
		if !slices.Contains(names, expected) {
			t.Fatalf("expected tool %q to be visible, got %v", expected, names)
		}
	}
	for _, hidden := range []string{ToolSendMessage, ToolDeleteMessage, ToolListDomains, ToolDeliveryQueueStatus, ToolSystemHealth} {
		if slices.Contains(names, hidden) {
			t.Fatalf("expected tool %q to be hidden for mailbox user, got %v", hidden, names)
		}
	}

	// Direct invocation of hidden tools must be rejected.
	for _, hidden := range []string{ToolSendMessage, ToolDeleteMessage, ToolListDomains} {
		callReq := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + hidden + `","arguments":{}}}`)
		callResp, err := srv.HandleJSONRPC(context.Background(), p, callReq)
		if err != nil {
			t.Fatalf("HandleJSONRPC error: %v", err)
		}
		if callResp.Error == nil || callResp.Error.Code != CodeForbidden {
			t.Fatalf("expected CodeForbidden for hidden tool %q, got %+v", hidden, callResp.Error)
		}
	}

	// Verify untrusted content marker on read_thread.
	readReq := []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_thread","arguments":{"thread_id":"t-1"}}}`)
	readResp, err := srv.HandleJSONRPC(context.Background(), p, readReq)
	if err != nil || readResp.Error != nil {
		t.Fatalf("read_thread failed: resp=%+v err=%v", readResp, err)
	}
	callRes := readResp.Result.(CallToolResult)
	if !strings.Contains(callRes.Content[0].Text, `"untrusted_content":true`) {
		t.Fatalf("expected untrusted_content marker in read_thread result: %s", callRes.Content[0].Text)
	}
}

func TestSendMessageRateLimitAndNewRecipientConfirmation(t *testing.T) {
	backend := &fakeBackend{
		knownRecipients: map[string]bool{
			"known@example.com": true,
		},
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	limiter := NewFixedWindowSendRateLimiter(2, time.Minute).WithClock(func() time.Time { return now })

	srv := NewServer(ServerConfig{
		Backend:                    backend,
		SendRateLimiter:            limiter,
		RequireNewRecipientConfirm: true,
	})

	p := principal.Principal{
		SubType:   principal.SubTypeMailbox,
		MailboxID: 100,
		Scopes:    []string{"mail:read", "mail:send"},
	}

	// 1. send_message should be visible now.
	listResp, err := srv.HandleJSONRPC(context.Background(), p, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil || listResp.Error != nil {
		t.Fatalf("tools/list failed: %+v %v", listResp, err)
	}
	var hasSend bool
	for _, tool := range listResp.Result.(ListToolsResult).Tools {
		if tool.Name == ToolSendMessage {
			hasSend = true
		}
	}
	if !hasSend {
		t.Fatalf("expected send_message to be visible when mail:send is granted")
	}

	// 2. Sending to an unknown recipient without confirmation must fail and NOT call backend.
	unconfirmedReq := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send_message","arguments":{"to":["stranger@outside.org"],"subject":"Hi","body":"Test"}}}`)
	resp1, err := srv.HandleJSONRPC(context.Background(), p, unconfirmedReq)
	if err != nil || resp1.Error != nil {
		t.Fatalf("unexpected rpc error: %+v %v", resp1, err)
	}
	res1 := resp1.Result.(CallToolResult)
	if !res1.IsError || !strings.Contains(res1.Content[0].Text, "NEW_RECIPIENT_CONFIRMATION_REQUIRED") {
		t.Fatalf("expected NEW_RECIPIENT_CONFIRMATION_REQUIRED error, got %+v", res1)
	}
	if backend.sendCalls.Load() != 0 {
		t.Fatalf("expected 0 backend send calls when confirmation is required")
	}

	// 3. Sending to the unknown recipient WITH confirmed_new_recipient=true succeeds (consumes 1/2 quota).
	confirmedReq := []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_message","arguments":{"to":["stranger@outside.org"],"subject":"Hi","body":"Test","confirmed_new_recipient":true}}}`)
	resp2, err := srv.HandleJSONRPC(context.Background(), p, confirmedReq)
	if err != nil || resp2.Error != nil {
		t.Fatalf("unexpected rpc error: %+v %v", resp2, err)
	}
	if resp2.Result.(CallToolResult).IsError {
		t.Fatalf("expected confirmed send to succeed, got %+v", resp2.Result)
	}

	// 4. Sending to a known recipient succeeds without confirmation (consumes 2/2 quota).
	knownReq := []byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_message","arguments":{"to":["known@example.com"],"subject":"Hi","body":"Known"}}}`)
	resp3, err := srv.HandleJSONRPC(context.Background(), p, knownReq)
	if err != nil || resp3.Error != nil {
		t.Fatalf("unexpected rpc error: %+v %v", resp3, err)
	}
	if resp3.Result.(CallToolResult).IsError {
		t.Fatalf("expected known recipient send to succeed, got %+v", resp3.Result)
	}

	// 5. Third send in the same window hits rate limit.
	resp4, err := srv.HandleJSONRPC(context.Background(), p, knownReq)
	if err != nil || resp4.Error != nil {
		t.Fatalf("unexpected rpc error: %+v %v", resp4, err)
	}
	res4 := resp4.Result.(CallToolResult)
	if !res4.IsError || !strings.Contains(res4.Content[0].Text, "rate_limit_exceeded") {
		t.Fatalf("expected rate_limit_exceeded error, got %+v", res4)
	}
	if backend.sendCalls.Load() != 2 {
		t.Fatalf("expected 2 backend send calls total, got %d", backend.sendCalls.Load())
	}
}

func TestAdminToolsVisibleAndCallableForAdmin(t *testing.T) {
	srv := NewServer(ServerConfig{Backend: &fakeBackend{}})
	adminPrincipal := principal.Principal{
		SubType: principal.SubTypeAdmin,
		UserID:  7,
		Scopes:  []string{"domains:read", "delivery:read", "system:read"},
	}

	resp, err := srv.HandleJSONRPC(context.Background(), adminPrincipal, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil || resp.Error != nil {
		t.Fatalf("tools/list failed: %+v %v", resp, err)
	}
	tools := resp.Result.(ListToolsResult).Tools
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	for _, expected := range []string{ToolListDomains, ToolDeliveryQueueStatus, ToolSystemHealth} {
		if !slices.Contains(names, expected) {
			t.Fatalf("expected admin tool %q, got %v", expected, names)
		}
	}

	healthResp, err := srv.HandleJSONRPC(context.Background(), adminPrincipal, []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"system_health","arguments":{}}}`))
	if err != nil || healthResp.Error != nil {
		t.Fatalf("system_health failed: %+v %v", healthResp, err)
	}
	if healthResp.Result.(CallToolResult).IsError {
		t.Fatalf("unexpected error in system_health: %+v", healthResp.Result)
	}
}

func TestHTTPTransportAuth401AndJSONRPC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv := NewServer(ServerConfig{Backend: &fakeBackend{}})

	router := gin.New()
	router.POST("/mcp", srv.HandleHTTP(HTTPTransportConfig{
		Authenticator: func(_ context.Context, r *http.Request) (principal.Principal, error) {
			if r.Header.Get("Authorization") == "Bearer valid-token" {
				return principal.Principal{
					SubType:   principal.SubTypeMailbox,
					MailboxID: 100,
					Scopes:    []string{"mail:read"},
				}, nil
			}
			return principal.Principal{}, ErrUnauthorized
		},
	}))

	// 1. Unauthenticated -> 401 + RFC 9728 WWW-Authenticate header.
	unauthReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://mail.example.com/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	unauthReq.Host = "mail.example.com"
	unauthReq.Header.Set("X-Forwarded-Proto", "https")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, unauthReq)

	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w1.Code)
	}
	wwwAuth := w1.Header().Get("WWW-Authenticate")
	expectedHeader := `Bearer resource_metadata="https://mail.example.com/.well-known/oauth-protected-resource"`
	if wwwAuth != expectedHeader {
		t.Fatalf("expected WWW-Authenticate %q, got %q", expectedHeader, wwwAuth)
	}

	// 2. Authenticated initialize -> 200 JSON-RPC response.
	authReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://mail.example.com/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	authReq.Header.Set("Authorization", "Bearer valid-token")
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, authReq)

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	var rpcResp RPCResponse
	if err := json.Unmarshal(w2.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if rpcResp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", rpcResp.Error)
	}

	// 3. Authenticated notification -> 202 Accepted.
	notifReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://mail.example.com/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	notifReq.Header.Set("Authorization", "Bearer valid-token")
	w3 := httptest.NewRecorder()
	router.ServeHTTP(w3, notifReq)
	if w3.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", w3.Code)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestStdioTransportWithHTTPBackend(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer urp_test_token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/open/v1/mailboxes/100/messages" {
			_ = json.NewEncoder(w).Encode(SearchMessagesOutput{
				Messages: []MessageSummary{
					{ID: "msg-1", From: "bob@example.com", Subject: "Invoice"},
				},
			})
			return
		}
		http.NotFound(w, r)
	})

	backend := NewHTTPBackend("https://mail.example.com", "urp_test_token")
	backend.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}

	srv := NewServer(ServerConfig{
		Backend: backend,
	})
	p := principal.Principal{
		SubType:   principal.SubTypeMailbox,
		MailboxID: 100,
		Scopes:    []string{"mail:read"},
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_messages","arguments":{"query":"invoice"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), p, strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC response lines (notification produces none), got %d:\n%s", len(lines), out.String())
	}

	var resp2 RPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &resp2); err != nil {
		t.Fatalf("unmarshal line 2: %v", err)
	}
	if resp2.Error != nil {
		t.Fatalf("unexpected RPC error on line 2: %+v", resp2.Error)
	}
	encoded, _ := json.Marshal(resp2.Result)
	if !strings.Contains(string(encoded), "msg-1") {
		t.Fatalf("expected msg-1 in search_messages stdio response, got %s", string(encoded))
	}
}

func TestMCPServer_WriteToolsRequireWriteScope(t *testing.T) {
	srv := NewServer(ServerConfig{Backend: &fakeBackend{}})

	readOnly := principal.Principal{
		SubType:   principal.SubTypeMailbox,
		MailboxID: 42,
		Scopes:    []string{"mail:read", "openmail:read"},
	}
	resp, err := srv.HandleJSONRPC(context.Background(), readOnly, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil || resp.Error != nil {
		t.Fatalf("tools/list failed: resp=%+v err=%v", resp, err)
	}
	listRes := resp.Result.(ListToolsResult)
	for _, tool := range listRes.Tools {
		if tool.Name == ToolCreateDraft || tool.Name == ToolLabelMessage {
			t.Fatalf("read-only principal should not see write tool %q", tool.Name)
		}
	}
	for _, toolName := range []string{ToolCreateDraft, ToolLabelMessage} {
		callReq := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + toolName + `","arguments":{}}}`)
		callResp, err := srv.HandleJSONRPC(context.Background(), readOnly, callReq)
		if err != nil {
			t.Fatalf("HandleJSONRPC error: %v", err)
		}
		if callResp.Error == nil || callResp.Error.Code != CodeForbidden {
			t.Fatalf("expected CodeForbidden for %q with read-only scopes, got %+v", toolName, callResp.Error)
		}
	}

	draftOnly := principal.Principal{
		SubType:   principal.SubTypeMailbox,
		MailboxID: 42,
		Scopes:    []string{"mail:draft"},
	}
	respDraft, err := srv.HandleJSONRPC(context.Background(), draftOnly, []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`))
	if err != nil || respDraft.Error != nil {
		t.Fatalf("tools/list draftOnly failed: resp=%+v err=%v", respDraft, err)
	}
	draftTools := respDraft.Result.(ListToolsResult).Tools
	draftNames := make([]string, 0, len(draftTools))
	for _, tool := range draftTools {
		draftNames = append(draftNames, tool.Name)
	}
	if !slices.Contains(draftNames, ToolCreateDraft) || slices.Contains(draftNames, ToolLabelMessage) {
		t.Fatalf("mail:draft should see only create_draft, got %v", draftNames)
	}
}

func TestFixedWindowSendRateLimiterPrunesExpired(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	limiter := NewFixedWindowSendRateLimiter(2, time.Minute).WithClock(func() time.Time { return now })

	p1 := principal.Principal{MailboxID: 1}
	p2 := principal.Principal{MailboxID: 2}
	if ok, _ := limiter.Allow(context.Background(), p1); !ok {
		t.Fatal("expected p1 allowed")
	}
	if ok, _ := limiter.Allow(context.Background(), p2); !ok {
		t.Fatal("expected p2 allowed")
	}
	if len(limiter.buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(limiter.buckets))
	}

	// Advance past window and trigger pruning via a new principal.
	now = now.Add(2 * time.Minute)
	p3 := principal.Principal{MailboxID: 3}
	if ok, _ := limiter.Allow(context.Background(), p3); !ok {
		t.Fatal("expected p3 allowed")
	}
	if len(limiter.buckets) != 1 {
		t.Fatalf("expected expired buckets pruned leaving 1, got %d", len(limiter.buckets))
	}
}

func TestResolveResourceBaseURLValidation(t *testing.T) {
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://mail.example.com/mcp", nil)
	req.Host = "mail.example.com"
	req.Header.Set("X-Forwarded-Proto", "javascript")
	req.Header.Set("X-Forwarded-Host", "evil.example.com/path?x=1")

	got := resolveResourceBaseURL("", req)
	if got != "http://mail.example.com" {
		t.Fatalf("resolveResourceBaseURL = %q, want http://mail.example.com", got)
	}

	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "proxy.example.com:8443")
	got2 := resolveResourceBaseURL("", req)
	if got2 != "https://proxy.example.com:8443" {
		t.Fatalf("resolveResourceBaseURL = %q, want https://proxy.example.com:8443", got2)
	}
}
