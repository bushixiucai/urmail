package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
)

type memAPIKeyStore struct {
	mu   sync.Mutex
	next int64
	keys map[int64]*apikey.Record
}

func newMemAPIKeyStore() *memAPIKeyStore {
	return &memAPIKeyStore{keys: make(map[int64]*apikey.Record)}
}

func (s *memAPIKeyStore) Create(_ context.Context, rec *apikey.Record) (*apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	cp := *rec
	cp.ID = s.next
	cp.CreatedAt = time.Now().UTC()
	s.keys[cp.ID] = &cp
	return &cp, nil
}

func (s *memAPIKeyStore) GetByPrefix(_ context.Context, prefix string) (*apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.keys {
		if k.Prefix == prefix {
			cp := *k
			return &cp, nil
		}
	}
	return nil, apikey.ErrNotFound
}

func (s *memAPIKeyStore) Revoke(_ context.Context, id int64, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return apikey.ErrNotFound
	}
	k.RevokedAt = &revokedAt
	return nil
}

func (s *memAPIKeyStore) TouchLastUsed(_ context.Context, id int64, usedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.keys[id]; ok {
		k.LastUsedAt = &usedAt
	}
	return nil
}

func (s *memAPIKeyStore) List(_ context.Context, tenantID *int64) ([]*apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*apikey.Record
	for _, k := range s.keys {
		if tenantID != nil && (k.TenantID == nil || *k.TenantID != *tenantID) {
			continue
		}
		cp := *k
		out = append(out, &cp)
	}
	return out, nil
}

type memPATStore struct {
	mu   sync.Mutex
	next int64
	pats map[int64]*pat.Record
}

func newMemPATStore() *memPATStore {
	return &memPATStore{pats: make(map[int64]*pat.Record)}
}

func (s *memPATStore) Create(_ context.Context, rec *pat.Record) (*pat.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	cp := *rec
	cp.ID = s.next
	cp.CreatedAt = time.Now().UTC()
	s.pats[cp.ID] = &cp
	return &cp, nil
}

func (s *memPATStore) GetByPrefix(_ context.Context, prefix string) (*pat.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.pats {
		if p.Prefix == prefix {
			cp := *p
			return &cp, nil
		}
	}
	return nil, pat.ErrNotFound
}

func (s *memPATStore) Revoke(_ context.Context, id int64, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pats[id]
	if !ok {
		return pat.ErrNotFound
	}
	p.RevokedAt = &revokedAt
	return nil
}

func (s *memPATStore) TouchLastUsed(_ context.Context, id int64, usedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.pats[id]; ok {
		p.LastUsedAt = &usedAt
	}
	return nil
}

func (s *memPATStore) List(_ context.Context, tenantID int64) ([]*pat.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*pat.Record
	for _, p := range s.pats {
		if tenantID > 0 && p.TenantID != tenantID {
			continue
		}
		cp := *p
		out = append(out, &cp)
	}
	return out, nil
}

type memGrantStore struct {
	mu     sync.Mutex
	next   int64
	grants map[int64]grants.Grant
	audits int
}

func newMemGrantStore() *memGrantStore {
	return &memGrantStore{grants: make(map[int64]grants.Grant)}
}

func (s *memGrantStore) CreateGrant(_ context.Context, g grants.Grant) (grants.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	g.ID = s.next
	g.CreatedAt = time.Now().UTC()
	s.grants[g.ID] = g
	return g, nil
}

func (s *memGrantStore) GetGrant(_ context.Context, tenantID, grantID int64) (grants.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[grantID]
	if !ok || g.TenantID != tenantID {
		return grants.Grant{}, grants.ErrGrantNotFound
	}
	return g, nil
}

func (s *memGrantStore) FindActiveGrant(_ context.Context, tenantID, targetMailboxID, grantedToUserID int64, now time.Time) (*grants.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.grants {
		if g.TenantID == tenantID && g.TargetMailboxID == targetMailboxID && g.GrantedToUserID == grantedToUserID && g.RevokedAt == nil && g.ExpiresAt.After(now) {
			cp := g
			return &cp, nil
		}
	}
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}

func (s *memGrantStore) RevokeGrant(_ context.Context, tenantID, grantID int64, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[grantID]
	if !ok || g.TenantID != tenantID {
		return grants.ErrGrantNotFound
	}
	g.RevokedAt = &revokedAt
	s.grants[grantID] = g
	return nil
}

func (s *memGrantStore) AppendAudit(_ context.Context, _ grants.AuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audits++
	return nil
}

type memOpenMailStore struct{}

func (m memOpenMailStore) ListFolders(_ context.Context, tenantID, mailboxID int64) ([]openmail.Folder, error) {
	return []openmail.Folder{{Name: "INBOX", UnreadCount: 1, TotalCount: 1}}, nil
}
func (m memOpenMailStore) ListThreads(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.Thread, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m memOpenMailStore) GetThread(_ context.Context, _, _, _ int64) (*openmail.Thread, error) {
	return nil, errors.New("not found")
}
func (m memOpenMailStore) ListMessages(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.Message, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m memOpenMailStore) GetMessage(_ context.Context, tenantID, mailboxID, messageID int64) (*openmail.Message, error) {
	if mailboxID == 100 && messageID == 1 {
		return &openmail.Message{ID: 1, TenantID: tenantID, MailboxID: mailboxID, Subject: "Confidential", TextBody: "Secret body"}, nil
	}
	return nil, openmail.ErrNotFound
}
func (m memOpenMailStore) GetAttachment(_ context.Context, _, _, _, _ int64) (*openmail.Attachment, error) {
	return nil, openmail.ErrNotFound
}
func (m memOpenMailStore) UpdateMessageFlags(_ context.Context, _, _, _ int64, _ openmail.FlagsUpdate) (*openmail.Message, error) {
	return nil, openmail.ErrNotFound
}
func (m memOpenMailStore) ListContacts(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.Contact, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m memOpenMailStore) CreateContact(_ context.Context, _, _ int64, c openmail.Contact) (openmail.Contact, error) {
	return c, nil
}
func (m memOpenMailStore) ListCalendarEvents(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.CalendarEvent, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m memOpenMailStore) CreateCalendarEvent(_ context.Context, _, _ int64, ev openmail.CalendarEvent) (openmail.CalendarEvent, error) {
	return ev, nil
}

func TestOpenAPIAuthIsolationAndCompliance(t *testing.T) {
	ctx := context.Background()
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}
	grantStore := newMemGrantStore()
	grantSvc, err := grants.New(grantStore, time.Now)
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}
	openMailSvc, err := openmail.New(openmail.Options{
		Store:      memOpenMailStore{},
		Authorizer: grantSvc,
	})
	if err != nil {
		t.Fatalf("openmail.New: %v", err)
	}
	limiter := ratelimit.NewDualLimiter(ratelimit.Config{
		CredentialLimit: 5,
		TenantLimit:     10,
		Window:          time.Minute,
	})

	tenant10 := int64(10)
	adminKeyRes, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &tenant10,
		CreatedByUserID: 500,
		Name:            "tenant-admin",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"compliance:write"},
	})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	patRes, err := pats.Create(ctx, pat.CreateParams{
		TenantID:  10,
		MailboxID: 100,
		UserID:    200,
		Name:      "my-pat",
		Scopes:    []string{"mail:read"},
	})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}

	revokedKeyRes, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &tenant10,
		CreatedByUserID: 501,
		Name:            "revoked",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"domains:read"},
	})
	if err != nil {
		t.Fatalf("create revoked key: %v", err)
	}
	if err := apiKeys.Revoke(ctx, revokedKeyRes.Key.ID); err != nil {
		t.Fatalf("revoke key: %v", err)
	}

	secret := sha256.Sum256([]byte("gateway-principal-secret"))
	svc, err := New(Options{
		PrincipalSecret: string(secret[:]),
		OpenAPI: &OpenAPIDeps{
			APIKeys:     apiKeys,
			PATs:        pats,
			OpenMail:    openMailSvc,
			Grants:      grantSvc,
			RateLimiter: limiter,
		},
	})
	if err != nil {
		t.Fatalf("New gateway: %v", err)
	}
	r := svc.Router()

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequestWithContext(context.Background(), method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Missing token -> 401 RFC 9457
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/folders", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", w.Code)
	}

	// 2. Revoked API key -> 401
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/folders", revokedKeyRes.Plaintext, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", w.Code)
	}

	// 3. PAT reading own mailbox -> 200
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/messages/1", patRes.Plaintext, nil); w.Code != http.StatusOK {
		t.Fatalf("PAT own mailbox status = %d, want 200, body=%s", w.Code, w.Body.String())
	}

	// 4. PAT reading another mailbox (101 != 100) -> 403
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/101/messages/1", patRes.Plaintext, nil); w.Code != http.StatusForbidden {
		t.Fatalf("PAT cross-mailbox status = %d, want 403", w.Code)
	}

	// 5. Admin API key denied reading mailbox body without compliance grant -> 403
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/messages/1", adminKeyRes.Plaintext, nil); w.Code != http.StatusForbidden {
		t.Fatalf("admin key without grant status = %d, want 403, body=%s", w.Code, w.Body.String())
	}

	// 6. Grant compliance read access -> admin key now succeeds (200) and records audit
	wGrant := doReq(http.MethodPost, "/api/open/v1/compliance/grants", adminKeyRes.Plaintext, grants.RequestAndApproveParams{
		TenantID:         10,
		TargetMailboxID:  100,
		GrantedToUserID:  500,
		ApprovedByUserID: 999,
		Reason:           "legal discovery",
		ExpiresAt:        time.Now().UTC().Add(time.Hour),
	})
	if wGrant.Code != http.StatusCreated {
		t.Fatalf("create compliance grant status = %d, want 201, body=%s", wGrant.Code, wGrant.Body.String())
	}
	if w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/messages/1", adminKeyRes.Plaintext, nil); w.Code != http.StatusOK {
		t.Fatalf("admin key with grant status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if grantStore.audits < 2 {
		t.Fatalf("expected audit records for denied + allowed compliance checks, got %d", grantStore.audits)
	}

	// 7. Rate limiter triggers 429 with RateLimit headers after capacity exhausted
	var got429 bool
	for i := 0; i < 6; i++ {
		w := doReq(http.MethodGet, "/api/open/v1/mailboxes/100/folders", patRes.Plaintext, nil)
		if w.Code == http.StatusTooManyRequests {
			got429 = true
			if w.Header().Get("Retry-After") == "" || w.Header().Get("RateLimit-Limit") == "" {
				t.Fatalf("429 response missing rate limit headers: %v", w.Header())
			}
			break
		}
	}
	if !got429 {
		t.Fatal("expected 429 Too Many Requests when credential rate limit exhausted")
	}
}

func TestOpenAPISessionBridgeAndCRUDRoutes(t *testing.T) {
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}

	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			PATs:    pats,
			SessionResolver: func(_ context.Context, r *http.Request) (*principal.Principal, error) {
				if !strings.Contains(r.Header.Get("Cookie"), "urmail_session=valid") {
					return nil, errors.New("invalid session")
				}
				return &principal.Principal{
					TenantID: 1,
					UserID:   42,
					Role:     "platform_admin",
					AuthType: principal.AuthTypeSession,
					Scopes:   []string{"api_keys:read", "api_keys:write", "pats:read", "pats:write"},
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Invalid session cookie -> 401.
	reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/api-keys", nil)
	reqBad.Header.Set("Cookie", "urmail_session=expired")
	recBad := httptest.NewRecorder()
	svc.Router().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid session, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 2. Valid session cookie -> 200 on GET /api-keys.
	reqList := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/api-keys", nil)
	reqList.Header.Set("Cookie", "urmail_session=valid")
	recList := httptest.NewRecorder()
	svc.Router().ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid session, got %d: %s", recList.Code, recList.Body.String())
	}

	// 3. POST /api-keys with session cookie -> 201 + plaintext token.
	reqCreate := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"web-ui-key","scope_level":"platform","scopes":["api_keys:read"]}`))
	reqCreate.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqCreate.Header.Set("X-CSRF-Token", "csrf123")
	reqCreate.Header.Set("Content-Type", "application/json")
	recCreate := httptest.NewRecorder()
	svc.Router().ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 for POST /api-keys, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	if !strings.Contains(recCreate.Body.String(), `"urk_`) {
		t.Fatalf("expected plaintext urk_ token in response, got %s", recCreate.Body.String())
	}
}

func TestOpenAPISessionBearerAndRoleIsolation(t *testing.T) {
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}
	grantSvc, err := grants.New(newMemGrantStore(), time.Now)
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}

	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			PATs:    pats,
			Grants:  grantSvc,
			SessionResolver: func(_ context.Context, r *http.Request) (*principal.Principal, error) {
				auth := r.Header.Get("Authorization")
				switch auth {
				case "Bearer session-member":
					return &principal.Principal{
						TenantID: 10,
						UserID:   77,
						Role:     "member",
						AuthType: principal.AuthTypeSession,
						Scopes:   []string{"domains:read", "mailboxes:read", "aliases:read"},
					}, nil
				case "Bearer session-admin":
					return &principal.Principal{
						TenantID: 10,
						UserID:   88,
						Role:     "admin",
						AuthType: principal.AuthTypeSession,
						Scopes:   []string{"api_keys:read", "api_keys:write", "compliance:write"},
					}, nil
				default:
					return nil, errors.New("invalid session")
				}
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// Member session via Authorization: Bearer cannot access admin endpoints -> 403.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/open/v1/api-keys", ""},
		{http.MethodPost, "/api/open/v1/api-keys", `{"name":"x","scopes":["domains:read"]}`},
		{http.MethodDelete, "/api/open/v1/api-keys/1", ""},
		{http.MethodPost, "/api/open/v1/compliance/grants", `{"target_mailbox_id":1,"reason":"test","expires_at":"2099-01-01T00:00:00Z"}`},
	} {
		req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer session-member")
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s with member bearer: got %d, want 403 (body=%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// Admin session via Authorization: Bearer succeeds on GET /api-keys -> 200.
	reqAdmin := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/api-keys", nil)
	reqAdmin.Header.Set("Authorization", "Bearer session-admin")
	wAdmin := httptest.NewRecorder()
	svc.Router().ServeHTTP(wAdmin, reqAdmin)
	if wAdmin.Code != http.StatusOK {
		t.Fatalf("GET /api-keys with admin bearer: got %d, want 200 (body=%s)", wAdmin.Code, wAdmin.Body.String())
	}

	// POST /compliance/grants forces ApprovedByUserID and GrantedToUserID to p.UserID (88).
	reqGrant := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/compliance/grants", strings.NewReader(`{
		"tenant_id": 999,
		"target_mailbox_id": 100,
		"granted_to_user_id": 1,
		"approved_by_user_id": 2,
		"reason": "audit",
		"expires_at": "2099-01-01T00:00:00Z"
	}`))
	reqGrant.Header.Set("Authorization", "Bearer session-admin")
	reqGrant.Header.Set("Content-Type", "application/json")
	wGrant := httptest.NewRecorder()
	svc.Router().ServeHTTP(wGrant, reqGrant)
	if wGrant.Code != http.StatusCreated {
		t.Fatalf("POST /compliance/grants: got %d, want 201 (body=%s)", wGrant.Code, wGrant.Body.String())
	}
	var createdGrant grants.Grant
	if err := json.Unmarshal(wGrant.Body.Bytes(), &createdGrant); err != nil {
		t.Fatalf("unmarshal grant: %v", err)
	}
	if createdGrant.TenantID != 10 || createdGrant.ApprovedByUserID != 88 || createdGrant.GrantedToUserID != 88 {
		t.Fatalf("unexpected grant IDs (IDOR/spoof): %+v", createdGrant)
	}
}

func TestOpenAPICrossTenantIDORRejection(t *testing.T) {
	ctx := context.Background()
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}

	t10 := int64(10)
	t20 := int64(20)
	key10, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &t10,
		CreatedByUserID: 1,
		Name:            "t10-key",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"api_keys:read", "api_keys:write"},
	})
	if err != nil {
		t.Fatalf("create key10: %v", err)
	}
	key20, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &t20,
		CreatedByUserID: 2,
		Name:            "t20-key",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"api_keys:read"},
	})
	if err != nil {
		t.Fatalf("create key20: %v", err)
	}

	pat100, err := pats.Create(ctx, pat.CreateParams{
		TenantID:  10,
		MailboxID: 100,
		UserID:    50,
		Name:      "mb100",
		Scopes:    []string{"pats:read", "pats:write"},
	})
	if err != nil {
		t.Fatalf("create pat100: %v", err)
	}
	pat101, err := pats.Create(ctx, pat.CreateParams{
		TenantID:  10,
		MailboxID: 101,
		UserID:    51,
		Name:      "mb101",
		Scopes:    []string{"pats:read"},
	})
	if err != nil {
		t.Fatalf("create pat101: %v", err)
	}

	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			PATs:    pats,
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// Tenant 10 admin cannot delete Tenant 20 API key -> 404.
	reqDelKey := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/open/v1/api-keys/"+strconv.FormatInt(key20.Key.ID, 10), nil)
	reqDelKey.Header.Set("Authorization", "Bearer "+key10.Plaintext)
	wDelKey := httptest.NewRecorder()
	svc.Router().ServeHTTP(wDelKey, reqDelKey)
	if wDelKey.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE /api-keys: got %d, want 404 (body=%s)", wDelKey.Code, wDelKey.Body.String())
	}

	// Mailbox 100 PAT cannot delete Mailbox 101 PAT -> 404.
	reqDelPAT := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/open/v1/pats/"+strconv.FormatInt(pat101.Token.ID, 10), nil)
	reqDelPAT.Header.Set("Authorization", "Bearer "+pat100.Plaintext)
	wDelPAT := httptest.NewRecorder()
	svc.Router().ServeHTTP(wDelPAT, reqDelPAT)
	if wDelPAT.Code != http.StatusNotFound {
		t.Fatalf("cross-mailbox DELETE /pats: got %d, want 404 (body=%s)", wDelPAT.Code, wDelPAT.Body.String())
	}

	// Mailbox 100 PAT GET /pats only sees mailbox 100's PAT.
	reqListPAT := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/pats", nil)
	reqListPAT.Header.Set("Authorization", "Bearer "+pat100.Plaintext)
	wListPAT := httptest.NewRecorder()
	svc.Router().ServeHTTP(wListPAT, reqListPAT)
	if wListPAT.Code != http.StatusOK {
		t.Fatalf("GET /pats: got %d, want 200", wListPAT.Code)
	}
	if strings.Contains(wListPAT.Body.String(), `"mb101"`) {
		t.Fatalf("mailbox 100 PAT leaked mailbox 101 PAT: %s", wListPAT.Body.String())
	}
}

type memWebhookStore struct {
	mu        sync.Mutex
	endpoints map[int64]webhook.Endpoint
}

func (m *memWebhookStore) ListEnabledEndpoints(_ context.Context, _ int64, _ string) ([]webhook.Endpoint, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m *memWebhookStore) GetEndpoint(_ context.Context, tenantID, endpointID int64) (webhook.Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep, ok := m.endpoints[endpointID]
	if !ok || ep.TenantID != tenantID {
		return webhook.Endpoint{}, webhook.ErrEndpointNotFound
	}
	return ep, nil
}
func (m *memWebhookStore) CreateDelivery(_ context.Context, _ webhook.Delivery) (int64, error) {
	return 1, nil
}
func (m *memWebhookStore) GetDelivery(_ context.Context, _, _ int64) (webhook.Delivery, []byte, error) {
	return webhook.Delivery{}, nil, webhook.ErrDeliveryNotFound
}
func (m *memWebhookStore) MarkDeliverySucceeded(_ context.Context, _, _, _ int64, _ int, _ time.Time) error {
	return nil
}
func (m *memWebhookStore) MarkDeliveryFailed(_ context.Context, _, _, _ int64, _ int, _ *int, _ string, _ *time.Time, _ time.Time, _ bool, _ string) error {
	return nil
}
func (m *memWebhookStore) UpdateEndpointEnabled(_ context.Context, tenantID, endpointID int64, enabled bool) (webhook.Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep, ok := m.endpoints[endpointID]
	if !ok || ep.TenantID != tenantID {
		return webhook.Endpoint{}, webhook.ErrEndpointNotFound
	}
	ep.Enabled = enabled
	m.endpoints[endpointID] = ep
	return ep, nil
}

type memPluginStore struct {
	mu      sync.Mutex
	plugins map[string]plugin.PluginRecord
	tenants map[string]plugin.TenantPluginRecord
}

func (m *memPluginStore) UpsertPlugin(_ context.Context, rec plugin.PluginRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins[rec.ID] = rec
	return nil
}
func (m *memPluginStore) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return p, nil
}
func (m *memPluginStore) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]plugin.PluginRecord, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p)
	}
	return out, nil
}
func (m *memPluginStore) ApprovePlugin(_ context.Context, pluginID string, approved, enabled bool) (plugin.PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	p.ApprovedByOperator = approved
	p.Enabled = enabled
	m.plugins[pluginID] = p
	return p, nil
}
func (m *memPluginStore) DeletePlugin(_ context.Context, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.plugins, pluginID)
	return nil
}
func (m *memPluginStore) UpsertTenantPlugin(_ context.Context, rec plugin.TenantPluginRecord) (plugin.TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.ID = 1
	m.tenants[strconv.FormatInt(rec.TenantID, 10)+":"+rec.PluginID] = rec
	return rec, nil
}
func (m *memPluginStore) GetTenantPlugin(_ context.Context, tenantID int64, pluginID string) (plugin.TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.tenants[strconv.FormatInt(tenantID, 10)+":"+pluginID]
	if !ok {
		return plugin.TenantPluginRecord{}, plugin.ErrPluginNotFound
	}
	return r, nil
}
func (m *memPluginStore) ListTenantPlugins(_ context.Context, tenantID int64) ([]plugin.TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []plugin.TenantPluginRecord
	for _, r := range m.tenants {
		if r.TenantID == tenantID {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memPluginStore) SetTenantPluginEnabled(_ context.Context, tenantID int64, pluginID string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := strconv.FormatInt(tenantID, 10) + ":" + pluginID
	r, ok := m.tenants[k]
	if !ok {
		return plugin.ErrPluginNotFound
	}
	r.Enabled = enabled
	m.tenants[k] = r
	return nil
}
func (m *memPluginStore) UpdateTenantPluginConfig(_ context.Context, tenantID int64, pluginID string, config json.RawMessage) (plugin.TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := strconv.FormatInt(tenantID, 10) + ":" + pluginID
	r, ok := m.tenants[k]
	if !ok {
		return plugin.TenantPluginRecord{}, plugin.ErrTenantNotEnabled
	}
	r.Config = config
	m.tenants[k] = r
	return r, nil
}
func (m *memPluginStore) ListEnabledHooksByStage(_ context.Context, _ string) ([]plugin.HookRecord, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}

type memPluginBinder struct{}

func (memPluginBinder) BindClient(_ context.Context, _ int64, pluginID string, _ []string) (string, string, error) {
	return "urc_" + pluginID, "urs_" + pluginID, nil
}

type memAdminStore struct {
	nextAlias   int64
	nextDomain  int64
	nextMailbox int64
	domains     []admin.Domain
	mailboxes   []admin.Mailbox
}

func (m *memAdminStore) CreateTenant(_ context.Context, t admin.Tenant) (admin.Tenant, error) {
	return t, nil
}
func (m *memAdminStore) GetTenant(_ context.Context, _ int64) (admin.Tenant, error) {
	return admin.Tenant{}, admin.ErrNotFound
}
func (m *memAdminStore) ListTenants(_ context.Context, _ int64, _ int) ([]admin.Tenant, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m *memAdminStore) UpdateTenant(_ context.Context, t admin.Tenant, _ string) (admin.Tenant, error) {
	return t, nil
}
func (m *memAdminStore) CreateDomain(_ context.Context, d admin.Domain) (admin.Domain, error) {
	m.nextDomain++
	d.ID = m.nextDomain
	m.domains = append(m.domains, d)
	return d, nil
}
func (m *memAdminStore) GetDomain(_ context.Context, tenantID, domainID int64) (admin.Domain, error) {
	for _, d := range m.domains {
		if d.ID == domainID && d.TenantID == tenantID {
			return d, nil
		}
	}
	return admin.Domain{ID: domainID, TenantID: tenantID, FQDN: "example.com", Status: admin.DomainStatusActive}, nil
}
func (m *memAdminStore) ListDomains(_ context.Context, tenantID, afterID int64, limit int) ([]admin.Domain, error) {
	var out []admin.Domain
	for _, d := range m.domains {
		if d.TenantID == tenantID && d.ID > afterID {
			out = append(out, d)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}
func (m *memAdminStore) UpdateDomain(_ context.Context, d admin.Domain, _ string) (admin.Domain, error) {
	return d, nil
}
func (m *memAdminStore) CreateMailbox(_ context.Context, mb admin.Mailbox) (admin.Mailbox, error) {
	m.nextMailbox++
	mb.ID = m.nextMailbox
	m.mailboxes = append(m.mailboxes, mb)
	return mb, nil
}
func (m *memAdminStore) GetMailbox(_ context.Context, tenantID, mailboxID int64) (admin.Mailbox, error) {
	for _, mb := range m.mailboxes {
		if mb.TenantID == tenantID && mb.ID == mailboxID {
			return mb, nil
		}
	}
	return admin.Mailbox{}, admin.ErrNotFound
}
func (m *memAdminStore) ListMailboxes(_ context.Context, tenantID, afterID int64, limit int) ([]admin.Mailbox, error) {
	var out []admin.Mailbox
	for _, mb := range m.mailboxes {
		if mb.TenantID == tenantID && mb.ID > afterID {
			out = append(out, mb)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}
func (m *memAdminStore) UpdateMailbox(_ context.Context, mb admin.Mailbox, _ string) (admin.Mailbox, error) {
	return mb, nil
}
func (m *memAdminStore) DeleteMailbox(_ context.Context, _, _ int64) error { return nil }
func (m *memAdminStore) CreateAlias(_ context.Context, a admin.Alias) (admin.Alias, error) {
	m.nextAlias++
	a.ID = m.nextAlias
	return a, nil
}
func (m *memAdminStore) ListAliases(_ context.Context, _, _ int64, _ int) ([]admin.Alias, error) {
	//nolint:nilnil // nil grant and nil error indicates no active grant found
	return nil, nil
}
func (m *memAdminStore) DeleteAlias(_ context.Context, _, _ int64) error { return nil }

func TestOpenAPINewRoutesAndGlobalMarketplace(t *testing.T) {
	whStore := &memWebhookStore{
		endpoints: map[int64]webhook.Endpoint{
			1: {ID: 1, TenantID: 10, URL: "https://example.com/hook", Enabled: true},
		},
	}
	whDispatcher, err := webhook.NewDispatcher(whStore, webhook.Config{})
	if err != nil {
		t.Fatalf("webhook.NewDispatcher: %v", err)
	}
	plugSvc, err := plugin.NewService(&memPluginStore{
		plugins: make(map[string]plugin.PluginRecord),
		tenants: make(map[string]plugin.TenantPluginRecord),
	}, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	mktSvc, err := marketplace.New(marketplace.Options{
		LocalCatalog: []marketplace.IndexEntry{
			{ID: "spam-filter", Kind: marketplace.KindPlugin, Name: "Spam Filter"},
		},
	})
	if err != nil {
		t.Fatalf("marketplace.New: %v", err)
	}
	adminSvc, err := admin.New(&memAdminStore{})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// Verify RegisterInternalClient works even when DynamicRegistrationEnabled is false.
	oauthSvc, err := oauth.NewService(&noopOAuthStore{}, "test-pepper")
	if err != nil {
		t.Fatalf("oauth.NewService: %v", err)
	}
	if _, err := oauthSvc.RegisterDynamicClient(context.Background(), oauth.DynamicClientRegistrationRequest{ClientName: "x"}); !errors.Is(err, oauth.ErrDynamicRegistrationDisabled) {
		t.Fatalf("expected ErrDynamicRegistrationDisabled, got %v", err)
	}
	tid := int64(10)
	if resp, err := oauthSvc.RegisterInternalClient(context.Background(), oauth.DynamicClientRegistrationRequest{
		TenantID:                &tid,
		ClientName:              "plugin:test",
		GrantTypes:              []string{oauth.GrantClientCredentials},
		TokenEndpointAuthMethod: oauth.TokenAuthMethodClientSecretBasic,
	}); err != nil || resp.Client == nil || !resp.Client.Approved {
		t.Fatalf("RegisterInternalClient failed: resp=%+v err=%v", resp, err)
	}

	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			Admin:       adminSvc,
			Webhooks:    whDispatcher,
			Plugins:     plugSvc,
			Marketplace: mktSvc,
			SessionResolver: func(_ context.Context, r *http.Request) (*principal.Principal, error) {
				tid := int64(0)
				if r.Header.Get("Authorization") == "Bearer tenant-admin-tok" {
					tid = 10
				}
				return &principal.Principal{
					TenantID:     tid,
					UserID:       1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"webhooks:write", "plugins:read", "plugins:write", "aliases:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. PATCH /webhooks/:id
	reqPatchWH := httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/open/v1/webhooks/1?tenant_id=10", strings.NewReader(`{"enabled":false}`))
	reqPatchWH.Header.Set("Authorization", "Bearer admin-tok")
	reqPatchWH.Header.Set("Content-Type", "application/json")
	wPatchWH := httptest.NewRecorder()
	svc.Router().ServeHTTP(wPatchWH, reqPatchWH)
	if wPatchWH.Code != http.StatusOK || !strings.Contains(wPatchWH.Body.String(), `"enabled":false`) {
		t.Fatalf("PATCH /webhooks/1: code=%d body=%s", wPatchWH.Code, wPatchWH.Body.String())
	}

	// 2. POST /plugins without package_b64 returns 400 PACKAGE_REQUIRED, and approve works for installed plugins.
	digest := "sha256:" + strings.Repeat("a", 64)
	reqInstall := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{"manifest":{"id":"spam-filter","version":"1.0.0","scopes":["mail:read"],"events":[]},"image_digest":"`+digest+`"}`))
	reqInstall.Header.Set("Authorization", "Bearer admin-tok")
	reqInstall.Header.Set("Content-Type", "application/json")
	reqInstall.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	wInstall := httptest.NewRecorder()
	svc.Router().ServeHTTP(wInstall, reqInstall)
	if wInstall.Code != http.StatusBadRequest || !strings.Contains(wInstall.Body.String(), "PACKAGE_REQUIRED") {
		t.Fatalf("POST /plugins without package_b64: code=%d body=%s", wInstall.Code, wInstall.Body.String())
	}
	if _, err := plugSvc.InstallPlugin(context.Background(), plugin.Manifest{
		ID:      "spam-filter",
		Version: "1.0.0",
		Scopes:  []string{"mail:read"},
	}, digest); err != nil {
		t.Fatalf("plugSvc.InstallPlugin: %v", err)
	}

	reqApprove := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/spam-filter/approve", strings.NewReader(`{"enabled":true,"approved_scopes":["mail:read"]}`))
	reqApprove.Header.Set("Authorization", "Bearer admin-tok")
	reqApprove.Header.Set("Content-Type", "application/json")
	reqApprove.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	wApprove := httptest.NewRecorder()
	svc.Router().ServeHTTP(wApprove, reqApprove)
	if wApprove.Code != http.StatusOK || !strings.Contains(wApprove.Body.String(), `"approved_by_operator":true`) {
		t.Fatalf("POST /plugins/spam-filter/approve: code=%d body=%s", wApprove.Code, wApprove.Body.String())
	}

	// 3. GET /marketplace/catalog with TenantID=0
	reqMkt := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/marketplace/catalog", nil)
	reqMkt.Header.Set("Authorization", "Bearer admin-tok")
	wMkt := httptest.NewRecorder()
	svc.Router().ServeHTTP(wMkt, reqMkt)
	if wMkt.Code != http.StatusOK || !strings.Contains(wMkt.Body.String(), `"spam-filter"`) {
		t.Fatalf("GET /marketplace/catalog: code=%d body=%s", wMkt.Code, wMkt.Body.String())
	}

	// 4. POST /aliases
	reqAlias := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/aliases", strings.NewReader(`{"tenant_id":10,"domain_id":1,"local_part":"sales","target":"team@example.com","kind":"alias","active":true}`))
	reqAlias.Header.Set("Authorization", "Bearer tenant-admin-tok")
	reqAlias.Header.Set("Content-Type", "application/json")
	wAlias := httptest.NewRecorder()
	svc.Router().ServeHTTP(wAlias, reqAlias)
	if wAlias.Code != http.StatusCreated || !strings.Contains(wAlias.Body.String(), `"local_part":"sales"`) {
		t.Fatalf("POST /aliases: code=%d body=%s", wAlias.Code, wAlias.Body.String())
	}
}

type noopOAuthStore struct{}

func (noopOAuthStore) CreateClient(_ context.Context, rec *oauth.ClientRecord) (*oauth.ClientRecord, error) {
	return rec, nil
}
func (noopOAuthStore) GetClientByID(_ context.Context, _ string) (*oauth.ClientRecord, error) {
	return nil, oauth.ErrNotFound
}
func (noopOAuthStore) CreateAuthCode(_ context.Context, _ *oauth.AuthCodeRecord) error { return nil }
func (noopOAuthStore) ConsumeAuthCode(_ context.Context, _ string, _ time.Time) (*oauth.AuthCodeRecord, error) {
	return nil, oauth.ErrInvalidGrant
}
func (noopOAuthStore) CreateToken(_ context.Context, rec *oauth.TokenRecord) (*oauth.TokenRecord, error) {
	return rec, nil
}
func (noopOAuthStore) GetTokenByAccessHash(_ context.Context, _ string) (*oauth.TokenRecord, error) {
	return nil, oauth.ErrNotFound
}
func (noopOAuthStore) GetTokenByRefreshHash(_ context.Context, _ string) (*oauth.TokenRecord, error) {
	return nil, oauth.ErrNotFound
}
func (noopOAuthStore) MarkTokenRotated(_ context.Context, _ int64, _ time.Time) error { return nil }
func (noopOAuthStore) RevokeTokenByHash(_ context.Context, _ string, _ time.Time) error {
	return nil
}
func (noopOAuthStore) RevokeTokenFamily(_ context.Context, _ string, _ time.Time) error {
	return nil
}

func TestSessionResolverPreservesHost(t *testing.T) {
	var seenHost string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"user":{"id":1},"is_admin":true,"current_tenant_id":null,"tenants":[]}`))
	}))
	defer srv.Close()

	resolver := newUrmaildSessionResolver(srv.URL)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/api-keys", nil)
	req.Host = "mail.example.com"
	req.Header.Set("Authorization", "Bearer session-tok")

	p, err := resolver(context.Background(), req)
	if err != nil {
		t.Fatalf("resolver failed: %v", err)
	}
	if seenHost != "mail.example.com" {
		t.Fatalf("expected forwarded Host mail.example.com, got %q", seenHost)
	}
	if p.Role != "platform_admin" {
		t.Fatalf("expected platform_admin, got %q", p.Role)
	}
}

func TestAPIKeyAntiEscalation(t *testing.T) {
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	callerScopes := append(make([]string, 0, 4), "api_keys:read", "api_keys:write", "domains:read")
	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					TenantID: 1,
					UserID:   42,
					Role:     "admin",
					AuthType: principal.AuthTypeSession,
					Scopes:   callerScopes,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Requesting a scope the caller does not hold -> 403.
	reqEscalate := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"bad-key","scopes":["domains:write"]}`))
	reqEscalate.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqEscalate.Header.Set("X-CSRF-Token", "csrf123")
	reqEscalate.Header.Set("Content-Type", "application/json")
	recEscalate := httptest.NewRecorder()
	svc.Router().ServeHTTP(recEscalate, reqEscalate)
	if recEscalate.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unheld scope, got %d: %s", recEscalate.Code, recEscalate.Body.String())
	}

	// 2. Requesting removed multi-tenant scope -> 403 even if held.
	callerScopes = append(callerScopes, "tenants:read")
	reqTenant := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"tenant-scope-key","scopes":["tenants:read"]}`))
	reqTenant.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqTenant.Header.Set("X-CSRF-Token", "csrf123")
	reqTenant.Header.Set("Content-Type", "application/json")
	recTenant := httptest.NewRecorder()
	svc.Router().ServeHTTP(recTenant, reqTenant)
	if recTenant.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for tenants:read scope, got %d: %s", recTenant.Code, recTenant.Body.String())
	}

	// 3. Requesting held non-tenant scope -> 201.
	reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"ok-key","scopes":["domains:read"]}`))
	reqOK.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqOK.Header.Set("X-CSRF-Token", "csrf123")
	reqOK.Header.Set("Content-Type", "application/json")
	recOK := httptest.NewRecorder()
	svc.Router().ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 for held scope, got %d: %s", recOK.Code, recOK.Body.String())
	}
}

func TestSessionResolverRBACAdminObject(t *testing.T) {
	var payload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	resolver := newUrmaildSessionResolver(srv.URL)

	// 1. Sub-admin with granular permissions -> role "admin", tenantID defaults to 1.
	payload = `{"user":{"id":7},"is_admin":false,"current_tenant_id":null,"tenants":[],"admin":{"role_preset":"mail_admin","is_super_admin":false,"permissions":["domains:read","mailboxes:read"],"domain_scope":"all","allowed_domain_ids":[]}}`
	req1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/domains", nil)
	req1.Header.Set("Authorization", "Bearer tok")
	p1, err := resolver(context.Background(), req1)
	if err != nil {
		t.Fatalf("sub-admin resolver failed: %v", err)
	}
	if p1.Role != "admin" || p1.TenantID != 1 {
		t.Fatalf("unexpected sub-admin principal: %+v", p1)
	}
	if !p1.HasScope("domains:read") || !p1.HasScope("mailboxes:read") || p1.HasScope("domains:write") {
		t.Fatalf("unexpected sub-admin scopes: %v", p1.Scopes)
	}

	// 2. Super admin -> role "platform_admin", no tenants:read/write scopes.
	payload = `{"user":{"id":1},"is_admin":true,"current_tenant_id":null,"tenants":[],"admin":{"role_preset":"super_admin","is_super_admin":true,"permissions":[],"domain_scope":"all","allowed_domain_ids":[]}}`
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/domains", nil)
	req2.Header.Set("Authorization", "Bearer tok")
	p2, err := resolver(context.Background(), req2)
	if err != nil {
		t.Fatalf("super-admin resolver failed: %v", err)
	}
	if p2.Role != "platform_admin" || p2.TenantID != 1 {
		t.Fatalf("unexpected super-admin principal: %+v", p2)
	}
	if !p2.HasScope("plugins:write") || p2.HasScope("tenants:read") || p2.HasScope("tenants:write") {
		t.Fatalf("unexpected super-admin scopes: %v", p2.Scopes)
	}
}

func TestOpenAPIPluginConfigLegacyCiphertextFallback(t *testing.T) {
	ctx := context.Background()
	plugStore := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			plugins: make(map[string]plugin.PluginRecord),
			tenants: make(map[string]plugin.TenantPluginRecord),
		},
		packages:       make(map[string][]plugin.PackageRecord),
		publishers:     make(map[string]plugin.TrustedPublisherRecord),
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
		capabilities:   make(map[string][]plugin.CapabilityProviderRecord),
	}
	plugSvc, err := plugin.NewService(plugStore, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	mRaw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "legacy-cfg",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0", "urmail_version": ">=1.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {
			"type": "object",
			"properties": {
				"api_key": {"type": "string", "format": "password"},
				"mode": {"type": "string"}
			}
		}
	}`)
	archive, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: mRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := plugSvc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	// Seal config with old pepper so decryption with new pepper fails.
	if _, _, err := plugSvc.UpdatePluginConfig(ctx, "legacy-cfg", "old-pepper", json.RawMessage(`{"api_key":"old-secret","mode":"polling"}`)); err != nil {
		t.Fatalf("seed UpdatePluginConfig: %v", err)
	}

	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			Plugins:            plugSvc,
			PluginConfigPepper: "new-pepper",
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					TenantID: 1,
					UserID:   1,
					Role:     "platform_admin",
					AuthType: principal.AuthTypeSession,
					Scopes:   []string{"plugins:read", "plugins:write"},
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// GET /plugins/:id/config should return 200 with decryption_reset_required: true instead of 500.
	reqGet := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/plugins/legacy-cfg/config", nil)
	reqGet.Header.Set("Authorization", "Bearer admin-tok")
	wGet := httptest.NewRecorder()
	svc.Router().ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET /plugins/legacy-cfg/config: expected 200, got %d: %s", wGet.Code, wGet.Body.String())
	}
	var getResp map[string]any
	if err := json.Unmarshal(wGet.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("unmarshal GET response: %v", err)
	}
	if getResp["decryption_reset_required"] != true {
		t.Fatalf("expected decryption_reset_required=true, got %v", getResp)
	}

	// PUT /plugins/:id/config should succeed and re-seal under new pepper.
	reqPut := httptest.NewRequestWithContext(ctx, http.MethodPut, "/api/open/v1/plugins/legacy-cfg/config", strings.NewReader(`{"api_key":"new-secret","mode":"webhook"}`))
	reqPut.Header.Set("Authorization", "Bearer admin-tok")
	reqPut.Header.Set("Content-Type", "application/json")
	wPut := httptest.NewRecorder()
	svc.Router().ServeHTTP(wPut, reqPut)
	if wPut.Code != http.StatusOK {
		t.Fatalf("PUT /plugins/legacy-cfg/config: expected 200, got %d: %s", wPut.Code, wPut.Body.String())
	}

	// Subsequent GET should return 200 without decryption_reset_required.
	reqGet2 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/plugins/legacy-cfg/config", nil)
	reqGet2.Header.Set("Authorization", "Bearer admin-tok")
	wGet2 := httptest.NewRecorder()
	svc.Router().ServeHTTP(wGet2, reqGet2)
	if wGet2.Code != http.StatusOK {
		t.Fatalf("second GET /plugins/legacy-cfg/config: expected 200, got %d: %s", wGet2.Code, wGet2.Body.String())
	}
	var getResp2 map[string]any
	if err := json.Unmarshal(wGet2.Body.Bytes(), &getResp2); err != nil {
		t.Fatalf("unmarshal second GET response: %v", err)
	}
	if _, hasReset := getResp2["decryption_reset_required"]; hasReset {
		t.Fatalf("expected decryption_reset_required to be absent after re-save, got %v", getResp2)
	}
}

func TestOpenAPIPATScopeValidationAndDomainScopeEnforcement(t *testing.T) {
	ctx := context.Background()
	apiKeyStore := newMemAPIKeyStore()
	apiKeySvc, err := apikey.NewService(apiKeyStore, "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	patStore := newMemPATStore()
	patSvc, err := pat.NewService(patStore, "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}
	adminSvc, err := admin.New(&memAdminStore{})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// Seed domains 1 and 2 via platform admin.
	plat := principal.Principal{TenantID: 1, Role: "platform_admin", IsSuperAdmin: true, Scopes: []string{"domains:write", "domains:read"}}
	d1, err := adminSvc.CreateDomain(ctx, plat, admin.CreateDomainInput{TenantID: 1, FQDN: "allowed.example"})
	if err != nil {
		t.Fatalf("CreateDomain d1: %v", err)
	}
	d2, err := adminSvc.CreateDomain(ctx, plat, admin.CreateDomainInput{TenantID: 1, FQDN: "blocked.example"})
	if err != nil {
		t.Fatalf("CreateDomain d2: %v", err)
	}

	// Create an API key owned by user 77 (who has domain_scope=selected, allowed=[d1.ID]).
	tid := int64(1)
	createdKey, err := apiKeySvc.Create(ctx, apikey.CreateParams{
		TenantID:        &tid,
		ScopeLevel:      apikey.ScopeLevelTenant,
		CreatedByUserID: 77,
		Name:            "scoped-admin-key",
		Scopes:          []string{"domains:read", "domains:write", "mailboxes:read", "mailboxes:write"},
	})
	if err != nil {
		t.Fatalf("apiKeySvc.Create: %v", err)
	}

	var callerRole string
	var callerScopes []string
	svc, err := New(Options{
		PrincipalSecret: "test-principal-secret-32-bytes-ok",
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeySvc,
			PATs:    patSvc,
			Admin:   adminSvc,
			AdminScopeResolver: func(_ context.Context, userID int64) (bool, string, []int64, error) {
				if userID == 77 {
					return false, "selected", []int64{d1.ID}, nil
				}
				return true, "all", nil, nil
			},
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					TenantID:  1,
					UserID:    10,
					MailboxID: 20,
					Role:      callerRole,
					AuthType:  principal.AuthTypeSession,
					Scopes:    callerScopes,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. POST /pats: empty scopes -> 400 INVALID_SCOPES.
	callerRole = "mailbox_user"
	callerScopes = []string{"pats:write", "mail:read", "domains:write"}
	reqEmpty := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"name":"empty","scopes":[]}`))
	reqEmpty.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqEmpty.Header.Set("X-CSRF-Token", "csrf123")
	reqEmpty.Header.Set("Content-Type", "application/json")
	wEmpty := httptest.NewRecorder()
	svc.Router().ServeHTTP(wEmpty, reqEmpty)
	if wEmpty.Code != http.StatusBadRequest {
		t.Fatalf("empty scopes: expected 400, got %d: %s", wEmpty.Code, wEmpty.Body.String())
	}

	// 2. POST /pats: wildcard "*" -> 400 INVALID_SCOPES.
	reqWild := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"name":"wild","scopes":["*"]}`))
	reqWild.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqWild.Header.Set("X-CSRF-Token", "csrf123")
	reqWild.Header.Set("Content-Type", "application/json")
	wWild := httptest.NewRecorder()
	svc.Router().ServeHTTP(wWild, reqWild)
	if wWild.Code != http.StatusBadRequest {
		t.Fatalf("wildcard scope: expected 400, got %d: %s", wWild.Code, wWild.Body.String())
	}

	// 3. POST /pats: unheld scope -> 403 FORBIDDEN_SCOPE.
	reqUnheld := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"name":"unheld","scopes":["mail:send"]}`))
	reqUnheld.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqUnheld.Header.Set("X-CSRF-Token", "csrf123")
	reqUnheld.Header.Set("Content-Type", "application/json")
	wUnheld := httptest.NewRecorder()
	svc.Router().ServeHTTP(wUnheld, reqUnheld)
	if wUnheld.Code != http.StatusForbidden {
		t.Fatalf("unheld scope: expected 403, got %d: %s", wUnheld.Code, wUnheld.Body.String())
	}

	// 4. POST /pats: mailbox_user requesting admin scope even if held -> 403 FORBIDDEN_SCOPE.
	reqAdminScope := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"name":"admin-esc","scopes":["domains:write"]}`))
	reqAdminScope.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqAdminScope.Header.Set("X-CSRF-Token", "csrf123")
	reqAdminScope.Header.Set("Content-Type", "application/json")
	wAdminScope := httptest.NewRecorder()
	svc.Router().ServeHTTP(wAdminScope, reqAdminScope)
	if wAdminScope.Code != http.StatusForbidden {
		t.Fatalf("mailbox_user admin scope: expected 403, got %d: %s", wAdminScope.Code, wAdminScope.Body.String())
	}

	// 5. POST /pats: mailbox_user requesting held mailbox-safe scope -> 201.
	reqOK := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"name":"ok-pat","scopes":["mail:read"]}`))
	reqOK.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=csrf123")
	reqOK.Header.Set("X-CSRF-Token", "csrf123")
	reqOK.Header.Set("Content-Type", "application/json")
	wOK := httptest.NewRecorder()
	svc.Router().ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusCreated {
		t.Fatalf("valid mailbox_user pat: expected 201, got %d: %s", wOK.Code, wOK.Body.String())
	}

	// 6. urk_ API key with domain_scope=selected: GET /domains only returns d1.
	reqDoms := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/domains", nil)
	reqDoms.Header.Set("Authorization", "Bearer "+createdKey.Plaintext)
	wDoms := httptest.NewRecorder()
	svc.Router().ServeHTTP(wDoms, reqDoms)
	if wDoms.Code != http.StatusOK {
		t.Fatalf("GET /domains with scoped urk_: expected 200, got %d: %s", wDoms.Code, wDoms.Body.String())
	}
	if !strings.Contains(wDoms.Body.String(), "allowed.example") || strings.Contains(wDoms.Body.String(), "blocked.example") {
		t.Fatalf("GET /domains should only return allowed.example, got: %s", wDoms.Body.String())
	}

	// 7. urk_ API key with domain_scope=selected: POST /mailboxes on d2 -> 403.
	reqMB := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/mailboxes", strings.NewReader(`{"domain_id":`+strconv.FormatInt(d2.ID, 10)+`,"local_part":"bob"}`))
	reqMB.Header.Set("Authorization", "Bearer "+createdKey.Plaintext)
	reqMB.Header.Set("Content-Type", "application/json")
	wMB := httptest.NewRecorder()
	svc.Router().ServeHTTP(wMB, reqMB)
	if wMB.Code != http.StatusForbidden {
		t.Fatalf("POST /mailboxes out-of-scope domain: expected 403, got %d: %s", wMB.Code, wMB.Body.String())
	}
}

func TestOpenAPIGatewayCSRF(t *testing.T) {
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	adminKey, err := apiKeys.Create(context.Background(), apikey.CreateParams{
		CreatedByUserID: 1,
		Name:            "csrf-bypass-key",
		ScopeLevel:      apikey.ScopeLevelPlatform,
		Scopes:          []string{"api_keys:read", "api_keys:write"},
	})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					TenantID:     1,
					UserID:       1,
					IsSuperAdmin: true,
					Role:         "platform_admin",
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"api_keys:read", "api_keys:write"},
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Cookie POST without CSRF cookie -> 403 CSRF_ERROR.
	reqNoCSRF := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k1","scopes":["api_keys:read"]}`))
	reqNoCSRF.Header.Set("Cookie", "urmail_session=valid")
	reqNoCSRF.Header.Set("Content-Type", "application/json")
	wNoCSRF := httptest.NewRecorder()
	svc.Router().ServeHTTP(wNoCSRF, reqNoCSRF)
	if wNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing csrf cookie: got %d, want 403 (%s)", wNoCSRF.Code, wNoCSRF.Body.String())
	}

	// 2. Cookie POST with mismatched X-CSRF-Token -> 403 CSRF_INVALID.
	reqMismatch := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k1","scopes":["api_keys:read"]}`))
	reqMismatch.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=expected")
	reqMismatch.Header.Set("X-CSRF-Token", "wrong")
	reqMismatch.Header.Set("Content-Type", "application/json")
	wMismatch := httptest.NewRecorder()
	svc.Router().ServeHTTP(wMismatch, reqMismatch)
	if wMismatch.Code != http.StatusForbidden {
		t.Fatalf("mismatched csrf token: got %d, want 403 (%s)", wMismatch.Code, wMismatch.Body.String())
	}

	// 3. Cookie POST with Sec-Fetch-Site: cross-site -> 403 CSRF_CROSS_SITE_DENIED.
	reqCross := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k1","scopes":["api_keys:read"]}`))
	reqCross.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=expected")
	reqCross.Header.Set("X-CSRF-Token", "expected")
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCross.Header.Set("Content-Type", "application/json")
	wCross := httptest.NewRecorder()
	svc.Router().ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site sec-fetch-site: got %d, want 403 (%s)", wCross.Code, wCross.Body.String())
	}

	// 4. Cookie POST with mismatched Origin -> 403 CSRF_INVALID_ORIGIN.
	reqOrigin := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k1","scopes":["api_keys:read"]}`))
	reqOrigin.Host = "mail.example.com"
	reqOrigin.Header.Set("Origin", "https://evil.example.com")
	reqOrigin.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=expected")
	reqOrigin.Header.Set("X-CSRF-Token", "expected")
	reqOrigin.Header.Set("Content-Type", "application/json")
	wOrigin := httptest.NewRecorder()
	svc.Router().ServeHTTP(wOrigin, reqOrigin)
	if wOrigin.Code != http.StatusForbidden {
		t.Fatalf("mismatched origin: got %d, want 403 (%s)", wOrigin.Code, wOrigin.Body.String())
	}

	// 5. Cookie POST with valid double-submit CSRF and same-origin -> 201.
	reqValid := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k1","scopes":["api_keys:read"]}`))
	reqValid.Host = "mail.example.com"
	reqValid.Header.Set("Origin", "https://mail.example.com")
	reqValid.Header.Set("Sec-Fetch-Site", "same-origin")
	reqValid.Header.Set("Cookie", "urmail_session=valid; urmail_csrf=expected")
	reqValid.Header.Set("X-CSRF-Token", "expected")
	reqValid.Header.Set("Content-Type", "application/json")
	wValid := httptest.NewRecorder()
	svc.Router().ServeHTTP(wValid, reqValid)
	if wValid.Code != http.StatusCreated {
		t.Fatalf("valid csrf: got %d, want 201 (%s)", wValid.Code, wValid.Body.String())
	}

	// 6. Bearer API key POST without CSRF passes through -> 201.
	reqBearer := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"k2","scopes":["api_keys:read"]}`))
	reqBearer.Header.Set("Authorization", "Bearer "+adminKey.Plaintext)
	reqBearer.Header.Set("Content-Type", "application/json")
	wBearer := httptest.NewRecorder()
	svc.Router().ServeHTTP(wBearer, reqBearer)
	if wBearer.Code != http.StatusCreated {
		t.Fatalf("bearer csrf bypass: got %d, want 201 (%s)", wBearer.Code, wBearer.Body.String())
	}
}

func TestOpenAPIPATSelectedDomainScope(t *testing.T) {
	ctx := context.Background()
	adminSvc, err := admin.New(&memAdminStore{})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	plat := principal.Principal{TenantID: 1, IsSuperAdmin: true, Role: "platform_admin", Scopes: []string{admin.ScopeDomainsWrite, admin.ScopeMailboxesWrite}}
	ten := admin.Tenant{ID: 1}
	d1, err := adminSvc.CreateDomain(ctx, plat, admin.CreateDomainInput{TenantID: ten.ID, FQDN: "d1.example"})
	if err != nil {
		t.Fatalf("CreateDomain d1: %v", err)
	}
	d2, err := adminSvc.CreateDomain(ctx, plat, admin.CreateDomainInput{TenantID: ten.ID, FQDN: "d2.example"})
	if err != nil {
		t.Fatalf("CreateDomain d2: %v", err)
	}
	m1, err := adminSvc.CreateMailbox(ctx, plat, admin.CreateMailboxInput{TenantID: ten.ID, DomainID: d1.ID, LocalPart: "a1", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateMailbox m1: %v", err)
	}
	m2, err := adminSvc.CreateMailbox(ctx, plat, admin.CreateMailboxInput{TenantID: ten.ID, DomainID: d2.ID, LocalPart: "a2", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateMailbox m2: %v", err)
	}

	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}
	p1, err := pats.Create(ctx, pat.CreateParams{TenantID: ten.ID, MailboxID: m1.ID, UserID: 1, Name: "pat-d1", Scopes: []string{"mail:read"}})
	if err != nil {
		t.Fatalf("pats.Create p1: %v", err)
	}
	p2, err := pats.Create(ctx, pat.CreateParams{TenantID: ten.ID, MailboxID: m2.ID, UserID: 1, Name: "pat-d2", Scopes: []string{"mail:read"}})
	if err != nil {
		t.Fatalf("pats.Create p2: %v", err)
	}

	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	scopedKey, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &ten.ID,
		CreatedByUserID: 77,
		Name:            "scoped-pat-admin",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"pats:read", "pats:write", "domains:read"},
	})
	if err != nil {
		t.Fatalf("apiKeys.Create: %v", err)
	}

	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			PATs:    pats,
			Admin:   adminSvc,
			AdminScopeResolver: func(_ context.Context, userID int64) (bool, string, []int64, error) {
				if userID == 77 {
					return false, "selected", []int64{d1.ID}, nil
				}
				return true, "all", nil, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// GET /pats only returns pat-d1.
	reqList := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/pats", nil)
	reqList.Header.Set("Authorization", "Bearer "+scopedKey.Plaintext)
	wList := httptest.NewRecorder()
	svc.Router().ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("GET /pats: got %d, want 200 (%s)", wList.Code, wList.Body.String())
	}
	if !strings.Contains(wList.Body.String(), "pat-d1") || strings.Contains(wList.Body.String(), "pat-d2") {
		t.Fatalf("GET /pats should only return pat-d1, got: %s", wList.Body.String())
	}

	// POST /pats for m2 (out-of-scope) -> 403.
	reqPostOut := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"mailbox_id":`+strconv.FormatInt(m2.ID, 10)+`,"name":"bad","scopes":["domains:read"]}`))
	reqPostOut.Header.Set("Authorization", "Bearer "+scopedKey.Plaintext)
	reqPostOut.Header.Set("Content-Type", "application/json")
	wPostOut := httptest.NewRecorder()
	svc.Router().ServeHTTP(wPostOut, reqPostOut)
	if wPostOut.Code != http.StatusForbidden {
		t.Fatalf("POST /pats out-of-scope: got %d, want 403 (%s)", wPostOut.Code, wPostOut.Body.String())
	}

	// POST /pats for m1 (in-scope) -> 201.
	reqPostIn := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/pats", strings.NewReader(`{"mailbox_id":`+strconv.FormatInt(m1.ID, 10)+`,"name":"good","scopes":["domains:read"]}`))
	reqPostIn.Header.Set("Authorization", "Bearer "+scopedKey.Plaintext)
	reqPostIn.Header.Set("Content-Type", "application/json")
	wPostIn := httptest.NewRecorder()
	svc.Router().ServeHTTP(wPostIn, reqPostIn)
	if wPostIn.Code != http.StatusCreated {
		t.Fatalf("POST /pats in-scope: got %d, want 201 (%s)", wPostIn.Code, wPostIn.Body.String())
	}

	// DELETE /pats/:id for p2 (out-of-scope) -> 403.
	reqDelOut := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/open/v1/pats/"+strconv.FormatInt(p2.Token.ID, 10), nil)
	reqDelOut.Header.Set("Authorization", "Bearer "+scopedKey.Plaintext)
	wDelOut := httptest.NewRecorder()
	svc.Router().ServeHTTP(wDelOut, reqDelOut)
	if wDelOut.Code != http.StatusForbidden {
		t.Fatalf("DELETE /pats out-of-scope: got %d, want 403 (%s)", wDelOut.Code, wDelOut.Body.String())
	}

	// DELETE /pats/:id for p1 (in-scope) -> 204.
	reqDelIn := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/open/v1/pats/"+strconv.FormatInt(p1.Token.ID, 10), nil)
	reqDelIn.Header.Set("Authorization", "Bearer "+scopedKey.Plaintext)
	wDelIn := httptest.NewRecorder()
	svc.Router().ServeHTTP(wDelIn, reqDelIn)
	if wDelIn.Code != http.StatusNoContent {
		t.Fatalf("DELETE /pats in-scope: got %d, want 204 (%s)", wDelIn.Code, wDelIn.Body.String())
	}
}

func TestTryResolvePrincipalUnified(t *testing.T) {
	ctx := context.Background()
	apiKeys, err := apikey.NewService(newMemAPIKeyStore(), "test-pepper")
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	tenant10 := int64(10)
	keyRes, err := apiKeys.Create(ctx, apikey.CreateParams{
		TenantID:        &tenant10,
		CreatedByUserID: 77,
		Name:            "ip-restricted",
		ScopeLevel:      apikey.ScopeLevelTenant,
		Scopes:          []string{"domains:read"},
		IPAllowlist:     []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	})
	if err != nil {
		t.Fatalf("apiKeys.Create: %v", err)
	}

	pats, err := pat.NewService(newMemPATStore(), "test-pepper")
	if err != nil {
		t.Fatalf("pat.NewService: %v", err)
	}
	patRes, err := pats.Create(ctx, pat.CreateParams{
		TenantID:  10,
		MailboxID: 100,
		UserID:    200,
		Name:      "scoped-pat",
		Scopes:    []string{"mail:read"},
	})
	if err != nil {
		t.Fatalf("pats.Create: %v", err)
	}

	adminActive := true
	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			APIKeys: apiKeys,
			PATs:    pats,
			AdminScopeResolver: func(_ context.Context, _ int64) (bool, string, []int64, error) {
				if !adminActive {
					return false, "", nil, errors.New("inactive")
				}
				return false, "selected", []int64{42}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// Disallowed IP -> rejected.
	reqBadIP := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/meta", nil)
	reqBadIP.RemoteAddr = "192.168.1.10:1234"
	reqBadIP.Header.Set("Authorization", "Bearer "+keyRes.Plaintext)
	gcBadIP, _ := gin.CreateTestContext(httptest.NewRecorder())
	gcBadIP.Request = reqBadIP
	if _, ok := svc.tryResolvePrincipal(gcBadIP); ok {
		t.Fatalf("expected tryResolvePrincipal to reject disallowed IP")
	}

	// Allowed IP + active admin -> succeeds with Scopes and DomainScope.
	reqOK := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/meta", nil)
	reqOK.RemoteAddr = "10.1.2.3:1234"
	reqOK.Header.Set("Authorization", "Bearer "+keyRes.Plaintext)
	gcOK, _ := gin.CreateTestContext(httptest.NewRecorder())
	gcOK.Request = reqOK
	p, ok := svc.tryResolvePrincipal(gcOK)
	if !ok || !p.HasScope("domains:read") || p.DomainScope != "selected" || len(p.AllowedDomainIDs) != 1 || p.AllowedDomainIDs[0] != 42 {
		t.Fatalf("unexpected resolved api_key principal: ok=%v p=%+v", ok, p)
	}

	// Inactive admin -> rejected.
	adminActive = false
	if _, ok := svc.tryResolvePrincipal(gcOK); ok {
		t.Fatalf("expected tryResolvePrincipal to reject inactive admin")
	}

	// PAT includes Scopes.
	reqPAT := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/meta", nil)
	reqPAT.Header.Set("Authorization", "Bearer "+patRes.Plaintext)
	gcPAT, _ := gin.CreateTestContext(httptest.NewRecorder())
	gcPAT.Request = reqPAT
	pPAT, ok := svc.tryResolvePrincipal(gcPAT)
	if !ok || !pPAT.HasScope("mail:read") {
		t.Fatalf("expected PAT principal with mail:read scope, got ok=%v p=%+v", ok, pPAT)
	}
}
