package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

type stubPluginAuth struct {
	tokens map[string]PluginIdentity
}

func (a *stubPluginAuth) Authenticate(_ context.Context, bearerToken string) (PluginIdentity, error) {
	ident, ok := a.tokens[bearerToken]
	if !ok {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	return ident, nil
}

type stubPluginHostStore struct {
	cfg        PluginSelfConfig
	bindTokens map[string]BindTokenPreview
	links      map[int64]PluginAccountLink
	nextLinkID int64
	kv         map[string]PluginKVEntry
	acked      map[string]bool
}

func newStubPluginHostStore(cfg PluginSelfConfig) *stubPluginHostStore {
	return &stubPluginHostStore{
		cfg:        cfg,
		bindTokens: make(map[string]BindTokenPreview),
		links:      make(map[int64]PluginAccountLink),
		nextLinkID: 1,
		kv:         make(map[string]PluginKVEntry),
		acked:      make(map[string]bool),
	}
}

func (s *stubPluginHostStore) GetPluginConfig(_ context.Context, pluginID string) (PluginSelfConfig, error) {
	if s.cfg.PluginID != pluginID {
		return PluginSelfConfig{}, ErrPluginNotFound
	}
	return s.cfg, nil
}

func (s *stubPluginHostStore) CreateBindToken(_ context.Context, _ string, req CreateBindTokenRequest) (CreateBindTokenResult, error) {
	ttl := req.TTLSeconds
	if ttl <= 0 {
		ttl = 300
	}
	token := "bind-tok-" + strconv.FormatInt(req.MailboxID, 10)
	exp := time.Now().UTC().Add(time.Duration(ttl) * time.Second)
	s.bindTokens[token] = BindTokenPreview{
		Token:           token,
		MailboxID:       req.MailboxID,
		Email:           "user@example.com",
		DelegatedScopes: req.DelegatedScopes,
		ExpiresAt:       exp,
	}
	return CreateBindTokenResult{Token: token, ExpiresAt: exp}, nil
}

func (s *stubPluginHostStore) PreviewBindToken(_ context.Context, _ string, token string) (BindTokenPreview, error) {
	p, ok := s.bindTokens[token]
	if !ok {
		return BindTokenPreview{}, ErrPluginInvalidToken
	}
	return p, nil
}

func (s *stubPluginHostStore) ConsumeBindToken(_ context.Context, pluginID string, req ConsumeBindTokenRequest) (PluginAccountLink, error) {
	p, ok := s.bindTokens[req.Token]
	if !ok {
		return PluginAccountLink{}, ErrPluginInvalidToken
	}
	delete(s.bindTokens, req.Token)
	scopes := req.DelegatedScopes
	if len(scopes) == 0 {
		scopes = p.DelegatedScopes
	}
	id := s.nextLinkID
	s.nextLinkID++
	link := PluginAccountLink{
		ID:                id,
		PluginID:          pluginID,
		MailboxID:         p.MailboxID,
		Email:             p.Email,
		ExternalSubject:   req.ExternalSubject,
		ExternalChatID:    req.ExternalChatID,
		DelegatedScopes:   scopes,
		ContentPolicy:     s.cfg.ContentPolicy,
		IsActiveSelection: true,
		Preferences:       req.Preferences,
		CreatedAt:         time.Now().UTC(),
	}
	s.links[id] = link
	return link, nil
}

func (s *stubPluginHostStore) CancelBindToken(_ context.Context, _ string, token string) error {
	if _, ok := s.bindTokens[token]; !ok {
		return ErrPluginInvalidToken
	}
	delete(s.bindTokens, token)
	return nil
}

func (s *stubPluginHostStore) ListAccountLinks(_ context.Context, pluginID string, filter AccountLinkFilter) ([]PluginAccountLink, error) {
	var out []PluginAccountLink
	for _, l := range s.links {
		if l.PluginID != pluginID || l.RevokedAt != nil {
			continue
		}
		if filter.ExternalSubject != "" && l.ExternalSubject != filter.ExternalSubject {
			continue
		}
		if filter.MailboxID > 0 && l.MailboxID != filter.MailboxID {
			continue
		}
		out = append(out, l)
	}
	return out, nil
}

func (s *stubPluginHostStore) GetActiveMailboxLink(_ context.Context, pluginID string, mailboxID int64) (PluginAccountLink, error) {
	for _, l := range s.links {
		if l.PluginID == pluginID && l.MailboxID == mailboxID {
			return l, nil
		}
	}
	return PluginAccountLink{}, ErrPluginDelegationMissing
}

func (s *stubPluginHostStore) UpdateAccountLink(_ context.Context, pluginID string, linkID int64, patch AccountLinkPatch) (PluginAccountLink, error) {
	l, ok := s.links[linkID]
	if !ok || l.PluginID != pluginID {
		return PluginAccountLink{}, ErrPluginNotFound
	}
	if patch.IsActiveSelection != nil {
		l.IsActiveSelection = *patch.IsActiveSelection
	}
	if patch.Preferences != nil {
		l.Preferences = patch.Preferences
	}
	s.links[linkID] = l
	return l, nil
}

func (s *stubPluginHostStore) DeleteAccountLink(_ context.Context, pluginID string, linkID int64) error {
	l, ok := s.links[linkID]
	if !ok || l.PluginID != pluginID {
		return ErrPluginNotFound
	}
	now := time.Now().UTC()
	l.RevokedAt = &now
	s.links[linkID] = l
	return nil
}

func (s *stubPluginHostStore) ListKV(_ context.Context, pluginID, prefix string) ([]PluginKVEntry, error) {
	var out []PluginKVEntry
	for k, v := range s.kv {
		if strings.HasPrefix(k, pluginID+":"+prefix) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *stubPluginHostStore) GetKV(_ context.Context, pluginID, key string) (PluginKVEntry, error) {
	v, ok := s.kv[pluginID+":"+key]
	if !ok {
		return PluginKVEntry{}, ErrPluginNotFound
	}
	return v, nil
}

func (s *stubPluginHostStore) PutKV(_ context.Context, pluginID, key string, value []byte, ttlSeconds *int64) error {
	var exp *time.Time
	if ttlSeconds != nil && *ttlSeconds > 0 {
		t := time.Now().UTC().Add(time.Duration(*ttlSeconds) * time.Second)
		exp = &t
	}
	s.kv[pluginID+":"+key] = PluginKVEntry{
		Key:       key,
		ValueB64:  base64.StdEncoding.EncodeToString(value),
		ExpiresAt: exp,
	}
	return nil
}

func (s *stubPluginHostStore) DeleteKV(_ context.Context, pluginID, key string) error {
	if _, ok := s.kv[pluginID+":"+key]; !ok {
		return ErrPluginNotFound
	}
	delete(s.kv, pluginID+":"+key)
	return nil
}

func (s *stubPluginHostStore) AckEventDelivery(_ context.Context, pluginID, deliveryID string) error {
	s.acked[pluginID+":"+deliveryID] = true
	return nil
}

type stubPluginMailProxy struct{}

func (m *stubPluginMailProxy) ListFolders(_ context.Context, _ int64) ([]PluginMailFolder, error) {
	return []PluginMailFolder{{Name: "INBOX", UnreadCount: 2, TotalCount: 10}}, nil
}

func (m *stubPluginMailProxy) ListMessages(_ context.Context, _ int64, _ PluginListMessagesOpts) (PluginMailListResult, error) {
	return PluginMailListResult{
		Total:    1,
		Messages: []PluginMailMessageSummary{{UID: 42, Folder: "INBOX", From: "alice@example.com", Subject: "Hello"}},
	}, nil
}

func (m *stubPluginMailProxy) GetMessage(_ context.Context, _ int64, uid int64, _ PluginGetMessageOpts) (PluginMailMessageDetail, error) {
	return PluginMailMessageDetail{
		PluginMailMessageSummary: PluginMailMessageSummary{UID: uid, Folder: "INBOX", Subject: "Hello"},
		TextBody:                 "Secret body",
	}, nil
}

func (m *stubPluginMailProxy) ApplyMessageActions(_ context.Context, _ int64, _ string, _ []int64, _ []string) error {
	return nil
}

func (m *stubPluginMailProxy) MoveMessage(_ context.Context, _ int64, _ int64, _, _ string) error {
	return nil
}

func (m *stubPluginMailProxy) CreateAttachmentLinks(_ context.Context, _ int64, req PluginAttachmentLinksRequest) ([]PluginAttachmentLink, error) {
	return []PluginAttachmentLink{{PartID: "1", Filename: "doc.pdf", URL: "https://mail.example.com/att/1"}}, nil
}

func (m *stubPluginMailProxy) GetAttachment(_ context.Context, _ int64, _ int64, _, _ string) (PluginAttachmentData, error) {
	return PluginAttachmentData{Filename: "doc.pdf", ContentType: "application/pdf", DataB64: "JVBERi0="}, nil
}

func (m *stubPluginMailProxy) GetMailboxPreferences(_ context.Context, _ int64) (map[string]any, error) {
	return map[string]any{"allow_all_remote_images": false, "trusted_image_senders": []string{}}, nil
}

func (m *stubPluginMailProxy) UpdateMailboxPreferences(_ context.Context, _ int64, patch map[string]any) (map[string]any, error) {
	return patch, nil
}

func (m *stubPluginMailProxy) ListContacts(_ context.Context, _ int64, _ string, _ int) ([]map[string]any, error) {
	return []map[string]any{{"email": "bob@example.com", "use_count": 3}}, nil
}

func (m *stubPluginMailProxy) SendMessage(_ context.Context, _ int64, _ PluginSendRequest) (PluginSendResult, error) {
	return PluginSendResult{MessageID: "<msg-1@example.com>", Status: "queued"}, nil
}

type stubPluginAI struct{}

func (a *stubPluginAI) SummarizeMessage(_ context.Context, _ int64, _ int64, _ PluginSummarizeRequest) (PluginSummarizeResult, error) {
	return PluginSummarizeResult{Summary: "Short summary", Model: "gpt-test"}, nil
}

type stubPluginApprovals struct {
	expectedToken   string
	expectedSubject string
	expired         bool
}

func (a *stubPluginApprovals) RespondChallenge(_ context.Context, _ string, challengeID string, req PluginApprovalRespondRequest) (PluginApprovalRespondResult, error) {
	if a.expired {
		return PluginApprovalRespondResult{}, ErrPluginChallengeExpired
	}
	if req.Token != a.expectedToken {
		return PluginApprovalRespondResult{}, ErrPluginInvalidToken
	}
	if req.ExternalSubject != a.expectedSubject {
		return PluginApprovalRespondResult{}, ErrPluginChallengeOwner
	}
	return PluginApprovalRespondResult{
		ChallengeID: challengeID,
		Status:      "resolved",
		Decision:    req.Decision,
		ResolvedAt:  time.Now().UTC(),
	}, nil
}

type stubPluginOps struct{}

func (o *stubPluginOps) GetOpsStatus(_ context.Context) (map[string]any, error) {
	return map[string]any{"healthy": true}, nil
}

func (o *stubPluginOps) ListAlerts(_ context.Context, _ int) ([]map[string]any, error) {
	return []map[string]any{{"id": "alert-1", "severity": "warning"}}, nil
}

func newTestPluginHostRouter(deps PluginHostDeps) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Mailbox access is fail-closed without governance; most tests exercise other
	// behavior and use a permissive stub that mirrors an installed plugin that is
	// account-linking based (delegation link required, no extra consent row).
	if deps.Governance == nil {
		deps.Governance = &stubPluginGovernanceStore{accountLinking: true, autoGrant: true}
	}
	RegisterPluginHostRoutes(r.Group("/api/plugin/v1"), deps)
	return r
}

// newTestPluginHostRouterRaw mounts the routes exactly as given (no default governance).
func newTestPluginHostRouterRaw(deps PluginHostDeps) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPluginHostRoutes(r.Group("/api/plugin/v1"), deps)
	return r
}

func doPluginReq(r *gin.Engine, method, path, token string, body any) *httptest.ResponseRecorder {
	var bodyReader *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequestWithContext(context.Background(), method, "/api/plugin/v1"+path, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPluginMailProxyForwardsAuthenticatedApp(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if id := req.Header.Get("X-Plugin-ID"); id != "authorized-app" {
			t.Errorf("internal mail request selected app %q", id)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	defer upstream.Close()
	ident := PluginIdentity{PluginID: "authorized-app", ApprovedScopes: []string{"mail:read"}}
	store := newStubPluginHostStore(PluginSelfConfig{PluginID: ident.PluginID, ApprovedScopes: ident.ApprovedScopes, ContentPolicy: ContentPolicyFullBody})
	store.links[1] = PluginAccountLink{ID: 1, MailboxID: 7, PluginID: ident.PluginID, DelegatedScopes: ident.ApprovedScopes, ContentPolicy: ContentPolicyFullBody}
	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"token": ident}},
		Store:         store,
		Mail:          &pgPluginMailProxy{urmaildURL: upstream.URL, client: upstream.Client()},
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/mailboxes/7/messages/1", nil)
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("X-Plugin-ID", "unrelated-app")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("mail proxy status %d: %s", w.Code, w.Body.String())
	}
}

func TestPluginHostAPI_AuthAndLifecycle(t *testing.T) {
	store := newStubPluginHostStore(PluginSelfConfig{
		PluginID:       "telegram-bot",
		Version:        "2.1.0",
		ApprovedScopes: []string{"ops:read", "alerts:read", "mail:read"},
		ContentPolicy:  ContentPolicyNotifyOnly,
		Config:         map[string]any{"bot_token": "secret-token"},
	})
	store.bindTokens["bind-123"] = BindTokenPreview{
		Token:           "bind-123",
		MailboxID:       7,
		Email:           "alice@example.com",
		DelegatedScopes: []string{"mail:read", "ai:summarize"},
		ExpiresAt:       time.Now().Add(10 * time.Minute),
	}

	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{
			tokens: map[string]PluginIdentity{
				"tok-tg": {
					PluginID:       "telegram-bot",
					ApprovedScopes: []string{"ops:read", "alerts:read", "mail:read"},
				},
			},
		},
		Store: store,
		Mail:  &stubPluginMailProxy{},
		Ops:   &stubPluginOps{},
	})

	// Missing / invalid bearer token -> 401.
	if w := doPluginReq(r, http.MethodGet, "/self/config", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing token, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodGet, "/self/config", "bad", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", w.Code)
	}

	// Self config -> 200.
	w := doPluginReq(r, http.MethodGet, "/self/config", "tok-tg", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "secret-token") {
		t.Fatalf("GET /self/config failed: %d %s", w.Code, w.Body.String())
	}

	// Bind token create via plugin client_credentials is rejected (403 BIND_TOKEN_USER_AUTH_REQUIRED).
	reqCreate := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/plugin/v1/bind-tokens", strings.NewReader(`{"ttl_seconds":120}`))
	reqCreate.Header.Set("Authorization", "Bearer tok-tg")
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("X-Urmail-Mailbox-ID", "77")
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusForbidden || !strings.Contains(wCreate.Body.String(), "BIND_TOKEN_USER_AUTH_REQUIRED") {
		t.Fatalf("expected 403 BIND_TOKEN_USER_AUTH_REQUIRED, got %d %s", wCreate.Code, wCreate.Body.String())
	}
	if w := doPluginReq(r, http.MethodPost, "/bind-tokens/preview", "tok-tg", map[string]string{"token": "bind-123"}); w.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodPost, "/bind-tokens/consume", "tok-tg", map[string]any{
		"token":            "bind-123",
		"external_subject": "tg:1001",
	}); w.Code != http.StatusOK {
		t.Fatalf("consume failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/links?external_subject=tg:1001", "tok-tg", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "alice@example.com") {
		t.Fatalf("list links failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodPatch, "/links/1", "tok-tg", map[string]any{"is_active_selection": false}); w.Code != http.StatusOK {
		t.Fatalf("patch link failed: %d %s", w.Code, w.Body.String())
	}

	// KV put / get / list / delete.
	valB64 := base64.StdEncoding.EncodeToString([]byte("offset=42"))
	if w := doPluginReq(r, http.MethodPut, "/kv/cursor", "tok-tg", map[string]any{"value_b64": valB64, "ttl_seconds": 60}); w.Code != http.StatusOK {
		t.Fatalf("put kv failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/kv/cursor", "tok-tg", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), valB64) {
		t.Fatalf("get kv failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/kv?prefix=cur", "tok-tg", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "cursor") {
		t.Fatalf("list kv failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodDelete, "/kv/cursor", "tok-tg", nil); w.Code != http.StatusOK {
		t.Fatalf("delete kv failed: %d %s", w.Code, w.Body.String())
	}

	// Event ack + Ops + Alerts.
	if w := doPluginReq(r, http.MethodPost, "/events/deliv-9/ack", "tok-tg", nil); w.Code != http.StatusOK || !store.acked["telegram-bot:deliv-9"] {
		t.Fatalf("ack event failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/ops/status", "tok-tg", nil); w.Code != http.StatusOK {
		t.Fatalf("ops status failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/alerts", "tok-tg", nil); w.Code != http.StatusOK {
		t.Fatalf("alerts failed: %d %s", w.Code, w.Body.String())
	}

	// Delete link revokes delegation.
	if w := doPluginReq(r, http.MethodDelete, "/links/1", "tok-tg", nil); w.Code != http.StatusOK {
		t.Fatalf("delete link failed: %d %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok-tg", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after delegation revoked, got %d", w.Code)
	}
}

func TestPluginHostAPI_ThreeLayerIntersectionAndDenialPaths(t *testing.T) {
	store := newStubPluginHostStore(PluginSelfConfig{
		PluginID:       "telegram-bot",
		ApprovedScopes: []string{"mail:read", "mail:send", "ai:summarize"},
		ContentPolicy:  ContentPolicyNotifyOnly,
	})
	store.links[1] = PluginAccountLink{
		ID:              1,
		PluginID:        "telegram-bot",
		MailboxID:       7,
		ExternalSubject: "tg:1001",
		DelegatedScopes: []string{"mail:read", "ai:summarize"}, // note: mail:send NOT delegated
		ContentPolicy:   ContentPolicyAllowSend,                // plugin config notify_only is stricter!
	}

	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{
			tokens: map[string]PluginIdentity{
				"tok": {
					PluginID:       "telegram-bot",
					ApprovedScopes: []string{"mail:read", "mail:send", "ai:summarize"},
				},
			},
		},
		Store:     store,
		Mail:      &stubPluginMailProxy{},
		AI:        &stubPluginAI{},
		Approvals: &stubPluginApprovals{expectedToken: "otp-1", expectedSubject: "tg:1001"},
		Ops:       &stubPluginOps{},
	})

	// 1. Unlinked mailbox -> 403 DELEGATION_REQUIRED.
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/999/folders", "tok", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unlinked mailbox, got %d", w.Code)
	}

	// 2. notify_only allows folders & message metadata, but denies full body, attachments, and send.
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for folders under notify_only, got %d: %s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/messages", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for messages list under notify_only, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/messages/42", "tok", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for full body under notify_only, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/attachments/links", "tok", map[string]any{"uid": 42}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for attachments under notify_only, got %d", w.Code)
	}

	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/summarize", "tok", map[string]any{"folder": "INBOX"}); w.Code != http.StatusForbidden {
		t.Fatalf("summary under notify_only: %d", w.Code)
	}
	// 3. Summary policy can read the default summary and still denies full body.
	store.cfg.ContentPolicy = ContentPolicySummary
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/summarize", "tok", map[string]any{"folder": "INBOX"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Short summary") {
		t.Fatalf("authorized summary: %d %s", w.Code, w.Body)
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/messages/42", "tok", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for full body under summary policy, got %d", w.Code)
	}

	// 4. Upgrade plugin policy to full_body -> full body & attachments & actions & move allowed; send denied.
	store.cfg.ContentPolicy = ContentPolicyFullBody
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/messages/42", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for full body under full_body policy, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/attachments/links", "tok", map[string]any{"uid": 42}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for attachments under full_body policy, got %d", w.Code)
	}
	// Write operations require mail:write.
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/actions", "tok", map[string]any{"actions": []string{"mark_read"}}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for actions without mail:write, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/move", "tok", map[string]any{"target_folder": "Archive"}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for move without mail:write, got %d", w.Code)
	}
	// Grant mail:write on plugin config + link + token.
	store.cfg.ApprovedScopes = append(store.cfg.ApprovedScopes, "mail:write")
	lw := store.links[1]
	lw.DelegatedScopes = append(lw.DelegatedScopes, "mail:write")
	store.links[1] = lw
	tokIdent := PluginIdentity{
		PluginID:       "telegram-bot",
		ApprovedScopes: []string{"mail:read", "mail:write", "mail:send", "ai:summarize"},
	}
	r = newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": tokIdent}},
		Store:         store,
		Mail:          &stubPluginMailProxy{},
		AI:            &stubPluginAI{},
		Approvals:     &stubPluginApprovals{expectedToken: "otp-1", expectedSubject: "tg:1001"},
		Ops:           &stubPluginOps{},
	})
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/actions", "tok", map[string]any{"actions": []string{"mark_read"}}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for actions with mail:write, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/messages/42/move", "tok", map[string]any{"target_folder": "Archive"}); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for move with mail:write, got %d", w.Code)
	}

	// 5. Even with allow_send policy, missing mail:send in delegated_scopes denies send!
	store.cfg.ContentPolicy = ContentPolicyAllowSend
	sendReq := map[string]any{"to": []string{"bob@example.com"}, "subject": "Hi", "text_body": "Body"}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/send", "tok", sendReq); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when mail:send not delegated, got %d", w.Code)
	}

	// 6. Grant mail:send in delegated_scopes -> send succeeds (202).
	l := store.links[1]
	l.DelegatedScopes = append(l.DelegatedScopes, "mail:send")
	store.links[1] = l
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/send", "tok", sendReq); w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 when all 3 layers permit send, got %d: %s", w.Code, w.Body.String())
	}

	// 7. Ops/Alerts/Approvals denied without their platform scopes.
	if w := doPluginReq(r, http.MethodGet, "/ops/status", "tok", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ops/status without ops:read, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodGet, "/alerts", "tok", nil); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for alerts without alerts:read, got %d", w.Code)
	}
	if w := doPluginReq(r, http.MethodPost, "/approvals/ch-1/respond", "tok", map[string]string{
		"token": "otp-1", "external_subject": "tg:1001", "decision": "approve",
	}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for approvals without auth:challenge:respond, got %d", w.Code)
	}
}

func TestPluginHostAPI_ApprovalRespondVerification(t *testing.T) {
	approvals := &stubPluginApprovals{expectedToken: "otp-valid", expectedSubject: "tg:1001"}
	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{
			tokens: map[string]PluginIdentity{
				"tok-auth": {
					PluginID:       "telegram-bot",
					ApprovedScopes: []string{"auth:challenge:respond"},
				},
			},
		},
		Approvals: approvals,
	})

	// Wrong token -> 400.
	if w := doPluginReq(r, http.MethodPost, "/approvals/ch-1/respond", "tok-auth", map[string]string{
		"token": "otp-wrong", "external_subject": "tg:1001", "decision": "approve",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong challenge token, got %d", w.Code)
	}

	// Wrong owner -> 403.
	if w := doPluginReq(r, http.MethodPost, "/approvals/ch-1/respond", "tok-auth", map[string]string{
		"token": "otp-valid", "external_subject": "tg:9999", "decision": "approve",
	}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for owner mismatch, got %d", w.Code)
	}

	// Valid -> 200 and no session field in response.
	w := doPluginReq(r, http.MethodPost, "/approvals/ch-1/respond", "tok-auth", map[string]string{
		"token": "otp-valid", "external_subject": "tg:1001", "decision": "approve",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid approval, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "session") {
		t.Fatalf("approval response must never contain session tokens: %s", w.Body.String())
	}

	// Expired -> 400.
	approvals.expired = true
	if w := doPluginReq(r, http.MethodPost, "/approvals/ch-1/respond", "tok-auth", map[string]string{
		"token": "otp-valid", "external_subject": "tg:1001", "decision": "approve",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for expired challenge, got %d", w.Code)
	}
}

type stubPluginGovernanceStore struct {
	domainDenied    map[int64]bool
	autoGrant       bool
	visible         map[int64]bool
	grants          map[int64]plugin.MailboxPluginGrant
	accountLinking  bool
	delegatedScopes []string
}

func (g *stubPluginGovernanceStore) IsPluginAllowedForMailbox(_ context.Context, _ string, mailboxID int64) (bool, error) {
	return !g.domainDenied[mailboxID], nil
}

func (g *stubPluginGovernanceStore) IsPluginVisibleToMailbox(_ context.Context, _ string, mailboxID int64) (bool, error) {
	if g.visible == nil {
		return true, nil
	}
	return g.visible[mailboxID], nil
}

func (g *stubPluginGovernanceStore) GetMailboxPluginGrant(_ context.Context, _ string, mailboxID int64) (plugin.MailboxPluginGrant, bool, error) {
	if g.autoGrant {
		return plugin.MailboxPluginGrant{
			MailboxID:        mailboxID,
			AddedToWorkspace: true,
			GrantedScopes:    []string{"mail:read", "mail:write", "mail:send"},
		}, true, nil
	}
	if g.grants == nil {
		return plugin.MailboxPluginGrant{}, false, nil
	}
	gr, ok := g.grants[mailboxID]
	return gr, ok, nil
}

func (g *stubPluginGovernanceStore) GetPluginAccountLinkingPolicy(_ context.Context, _ string) (bool, []string, error) {
	return g.accountLinking, g.delegatedScopes, nil
}

func TestPluginHostGovernanceIntersection(t *testing.T) {
	store := newStubPluginHostStore(PluginSelfConfig{
		PluginID:       "ext-app",
		Version:        "1.0.0",
		ApprovedScopes: []string{"mail:read", "ai:summarize"},
		ContentPolicy:  ContentPolicySummary,
	})
	store.links[1] = PluginAccountLink{
		ID:              1,
		PluginID:        "ext-app",
		MailboxID:       7,
		ExternalSubject: "tg:7",
		DelegatedScopes: []string{"mail:read", "ai:summarize"},
		ContentPolicy:   ContentPolicySummary,
	}

	gov := &stubPluginGovernanceStore{
		visible:         map[int64]bool{7: true, 8: true, 9: false},
		grants:          make(map[int64]plugin.MailboxPluginGrant),
		accountLinking:  true,
		delegatedScopes: []string{"mail:read", "mail:send"},
	}

	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{
			tokens: map[string]PluginIdentity{
				"tok": {
					PluginID:       "ext-app",
					ApprovedScopes: []string{"mail:read", "mail:send"},
				},
			},
		},
		Store:      store,
		Governance: gov,
		Mail:       &stubPluginMailProxy{},
		AI:         &stubPluginAI{},
	})

	// 1. Not visible -> 403 PLUGIN_NOT_VISIBLE
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/9/folders", "tok", nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "PLUGIN_NOT_VISIBLE") {
		t.Fatalf("expected 403 PLUGIN_NOT_VISIBLE, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. account_linking=true: link without mailbox_plugin_grants row -> 403 PLUGIN_CONSENT_REQUIRED
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "PLUGIN_CONSENT_REQUIRED") {
		t.Fatalf("expected 403 PLUGIN_CONSENT_REQUIRED without grant row, got %d body=%s", w.Code, w.Body.String())
	}

	// 3. account_linking=true: when mailbox_plugin_grants row exists with subset of scopes, enforce intersection
	gov.grants[7] = plugin.MailboxPluginGrant{
		PluginID:         "ext-app",
		MailboxID:        7,
		AddedToWorkspace: true,
		GrantedScopes:    []string{"mail:read"},
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 with active grant for mail:read, got %d body=%s", w.Code, w.Body.String())
	}
	if w := doPluginReq(r, http.MethodPost, "/mailboxes/7/send", "tok", map[string]any{"to": []string{"bob@example.com"}, "subject": "hi"}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "DELEGATED_SCOPE_DENIED") {
		t.Fatalf("expected 403 DELEGATED_SCOPE_DENIED when grant lacks mail:send, got %d body=%s", w.Code, w.Body.String())
	}

	// 4. account_linking=false: no plugin_account_links required, only mailbox_plugin_grants
	gov.accountLinking = false
	gov.grants[8] = plugin.MailboxPluginGrant{
		PluginID:         "ext-app",
		MailboxID:        8,
		AddedToWorkspace: true,
		GrantedScopes:    []string{"mail:read"},
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/8/folders", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for non-linking plugin with active grant, got %d body=%s", w.Code, w.Body.String())
	}

	// 5. Revoked grant -> 403 PLUGIN_CONSENT_REVOKED
	now := time.Now().UTC()
	gov.grants[8] = plugin.MailboxPluginGrant{
		PluginID:         "ext-app",
		MailboxID:        8,
		AddedToWorkspace: false,
		RevokedAt:        &now,
	}
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/8/folders", "tok", nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "PLUGIN_CONSENT_REVOKED") {
		t.Fatalf("expected 403 PLUGIN_CONSENT_REVOKED, got %d body=%s", w.Code, w.Body.String())
	}
}

type stubCapResolver struct {
	providers []plugin.CapabilityProviderRecord
}

func (s *stubCapResolver) ListCapabilityProviders(_ context.Context, _ string, _ int64) ([]plugin.CapabilityProviderRecord, error) {
	return s.providers, nil
}

type capRoundTripFunc func(*http.Request) (*http.Response, error)

func (f capRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCallCapabilitySanitizesResponseHeaders(t *testing.T) {
	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{
			tokens: map[string]PluginIdentity{
				"tok": {PluginID: "caller-plug", ApprovedScopes: []string{"cap:call", "capability:ai.summarize"}},
			},
		},
		Store:             newStubPluginHostStore(PluginSelfConfig{}),
		PluginHostBaseURL: "http://plugin-host.invalid",
		Capabilities: &stubCapResolver{
			providers: []plugin.CapabilityProviderRecord{{PluginID: "prov-plug", Enabled: true}},
		},
		HTTPClient: &http.Client{
			Transport: capRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				payload, _ := json.Marshal(map[string]any{
					"status": 200,
					"headers": map[string]string{
						"Content-Type":                "text/html; charset=utf-8",
						"Set-Cookie":                  "sid=evil; Path=/",
						"Location":                    "https://evil.example/",
						"Access-Control-Allow-Origin": "*",
						"Cache-Control":               "no-store",
					},
					"body_b64": base64.StdEncoding.EncodeToString([]byte("<h1>hi</h1>")),
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader(payload)),
				}, nil
			}),
		},
	})

	w := doPluginReq(r, http.MethodGet, "/capabilities/ai.summarize/run", "tok", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("Set-Cookie must not be forwarded, got %q", got)
	}
	if got := w.Header().Get("Location"); got != "" {
		t.Fatalf("Location must not be forwarded, got %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin must not be forwarded, got %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected allowlisted Cache-Control=no-store, got %q", got)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", got)
	}
	if got := w.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("expected sandbox CSP, got %q", got)
	}
	if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("expected coerced Content-Type=application/octet-stream, got %q", got)
	}
	if got := w.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("expected Content-Disposition=attachment, got %q", got)
	}
}
