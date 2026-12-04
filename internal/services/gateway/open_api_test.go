package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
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
	return nil, nil
}
func (m memOpenMailStore) GetThread(_ context.Context, _, _, _ int64) (*openmail.Thread, error) {
	return nil, errors.New("not found")
}
func (m memOpenMailStore) ListMessages(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.Message, error) {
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
	return nil, nil
}
func (m memOpenMailStore) CreateContact(_ context.Context, _, _ int64, c openmail.Contact) (openmail.Contact, error) {
	return c, nil
}
func (m memOpenMailStore) ListCalendarEvents(_ context.Context, _, _ int64, _ openmail.ListOptions) ([]openmail.CalendarEvent, error) {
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
		Scopes:          []string{"tenants:read", "compliance:read"},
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
		Scopes:          []string{"tenants:read"},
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
		req := httptest.NewRequest(method, path, &buf)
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
	reqBad := httptest.NewRequest(http.MethodGet, "/api/open/v1/api-keys", nil)
	reqBad.Header.Set("Cookie", "urmail_session=expired")
	recBad := httptest.NewRecorder()
	svc.Router().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid session, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 2. Valid session cookie -> 200 on GET /api-keys.
	reqList := httptest.NewRequest(http.MethodGet, "/api/open/v1/api-keys", nil)
	reqList.Header.Set("Cookie", "urmail_session=valid")
	recList := httptest.NewRecorder()
	svc.Router().ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid session, got %d: %s", recList.Code, recList.Body.String())
	}

	// 3. POST /api-keys with session cookie -> 201 + plaintext token.
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/open/v1/api-keys", strings.NewReader(`{"name":"web-ui-key","scope_level":"platform","scopes":["tenants:read"]}`))
	reqCreate.Header.Set("Cookie", "urmail_session=valid")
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
