package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
)

var (
	// ErrDeviceCodeNotFound is returned when a device authorization code does not exist.
	ErrDeviceCodeNotFound = errors.New("gateway: device code not found")
	// ErrDeviceCodeExpired is returned when a device authorization code has expired.
	ErrDeviceCodeExpired = errors.New("gateway: device code expired")
)

// DeviceCodeRecord stores an RFC 8628 device authorization session.
type DeviceCodeRecord struct {
	DeviceCode              string    `json:"device_code"`
	UserCode                string    `json:"user_code"`
	ClientID                string    `json:"client_id"`
	Scope                   string    `json:"scope,omitempty"`
	VerificationURI         string    `json:"verification_uri"`
	VerificationURIComplete string    `json:"verification_uri_complete"`
	ExpiresAt               time.Time `json:"expires_at"`
	Interval                int       `json:"interval"`
	Status                  string    `json:"status"` // pending, approved, denied
	TenantID                int64     `json:"tenant_id,omitempty"`
	UserID                  int64     `json:"user_id,omitempty"`
	MailboxID               int64     `json:"mailbox_id,omitempty"`
	SubType                 string    `json:"sub_type,omitempty"`
}

// DeviceCodeStore persists RFC 8628 device authorization codes.
type DeviceCodeStore interface {
	CreateDeviceCode(ctx context.Context, rec *DeviceCodeRecord) error
	GetByUserCode(ctx context.Context, userCode string) (*DeviceCodeRecord, error)
	UpdateDeviceCodeDecision(ctx context.Context, userCode string, approved bool, p principal.Principal) (*DeviceCodeRecord, error)
}

// MemoryDeviceCodeStore is an in-memory DeviceCodeStore for tests and dev mode.
type MemoryDeviceCodeStore struct {
	mu         sync.RWMutex
	byUserCode map[string]*DeviceCodeRecord
}

// NewMemoryDeviceCodeStore creates a new MemoryDeviceCodeStore.
func NewMemoryDeviceCodeStore() *MemoryDeviceCodeStore {
	return &MemoryDeviceCodeStore{
		byUserCode: make(map[string]*DeviceCodeRecord),
	}
}

// CreateDeviceCode stores a new device code record.
func (m *MemoryDeviceCodeStore) CreateDeviceCode(_ context.Context, rec *DeviceCodeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	m.byUserCode[strings.ToUpper(strings.TrimSpace(rec.UserCode))] = &cp
	return nil
}

// GetByUserCode retrieves a device code record by user code.
func (m *MemoryDeviceCodeStore) GetByUserCode(_ context.Context, userCode string) (*DeviceCodeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.byUserCode[strings.ToUpper(strings.TrimSpace(userCode))]
	if !ok {
		return nil, ErrDeviceCodeNotFound
	}
	cp := *rec
	return &cp, nil
}

// UpdateDeviceCodeDecision records an approval or denial for userCode.
func (m *MemoryDeviceCodeStore) UpdateDeviceCodeDecision(_ context.Context, userCode string, approved bool, p principal.Principal) (*DeviceCodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToUpper(strings.TrimSpace(userCode))
	rec, ok := m.byUserCode[key]
	if !ok {
		return nil, ErrDeviceCodeNotFound
	}
	if time.Now().After(rec.ExpiresAt) {
		return nil, ErrDeviceCodeExpired
	}
	if approved {
		rec.Status = "approved"
	} else {
		rec.Status = "denied"
	}
	rec.TenantID = p.TenantID
	rec.UserID = p.UserID
	rec.MailboxID = p.MailboxID
	rec.SubType = p.SubType
	cp := *rec
	return &cp, nil
}

// OAuthBrowserOptions configures OAuthBrowserHandler.
type OAuthBrowserOptions struct {
	Issuer          string
	DeviceStore     DeviceCodeStore
	SessionResolver func(ctx context.Context, r *http.Request) (*principal.Principal, error)
	Now             func() time.Time
}

// OAuthBrowserHandler implements browser-facing OAuth endpoints, RFC 8414/9728
// discovery metadata, and RFC 8628 device authorization flow skeletons.
type OAuthBrowserHandler struct {
	issuer          string
	deviceStore     DeviceCodeStore
	sessionResolver func(ctx context.Context, r *http.Request) (*principal.Principal, error)
	now             func() time.Time
}

// NewOAuthBrowserHandler constructs an OAuthBrowserHandler.
func NewOAuthBrowserHandler(opts OAuthBrowserOptions) *OAuthBrowserHandler {
	store := opts.DeviceStore
	if store == nil {
		store = NewMemoryDeviceCodeStore()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &OAuthBrowserHandler{
		issuer:          strings.TrimRight(strings.TrimSpace(opts.Issuer), "/"),
		deviceStore:     store,
		sessionResolver: opts.SessionResolver,
		now:             now,
	}
}

// HandleAuthorize handles GET /oauth/authorize by validating standard OAuth 2.1
// authorization parameters and redirecting to either /console/oauth/authorize
// or /webmail/oauth/authorize consent UI.
func (h *OAuthBrowserHandler) HandleAuthorize(c *gin.Context) {
	q := c.Request.URL.Query()
	respType := strings.TrimSpace(q.Get("response_type"))
	if respType != "code" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "unsupported_response_type",
			"error_description": "response_type must be code",
		})
		return
	}
	clientID := strings.TrimSpace(q.Get("client_id"))
	if clientID == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "client_id is required",
		})
		return
	}
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	if redirectURI == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "redirect_uri is required",
		})
		return
	}
	parsedRedirect, err := url.Parse(redirectURI)
	if err != nil || !parsedRedirect.IsAbs() || parsedRedirect.Fragment != "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "redirect_uri must be a valid absolute URI without fragment",
		})
		return
	}
	if method := strings.TrimSpace(q.Get("code_challenge_method")); method != "" && method != "S256" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "code_challenge_method must be S256",
		})
		return
	}

	targetPath := "/console/oauth/authorize"
	if h.isMailboxConsentTarget(c, q) {
		targetPath = "/webmail/oauth/authorize"
	}
	if rawQuery := c.Request.URL.RawQuery; rawQuery != "" {
		targetPath += "?" + rawQuery
	}
	c.Redirect(http.StatusFound, targetPath)
}

func (h *OAuthBrowserHandler) isMailboxConsentTarget(c *gin.Context, q url.Values) bool {
	subjectType := strings.ToLower(strings.TrimSpace(q.Get("subject_type")))
	actor := strings.ToLower(strings.TrimSpace(q.Get("actor")))
	if subjectType == principal.SubTypeMailbox || actor == principal.SubTypeMailbox {
		return true
	}
	if subjectType == principal.SubTypeAdmin || actor == principal.SubTypeAdmin {
		return false
	}
	hasAdmin := extractCookieToken(c.Request, CookieAdminSIDHost, CookieAdminSID) != ""
	hasMail := extractCookieToken(c.Request, CookieMailSIDHost, CookieMailSID) != ""
	return hasMail && !hasAdmin
}

// HandleAuthorizationServerMetadata serves RFC 8414
// GET /.well-known/oauth-authorization-server.
func (h *OAuthBrowserHandler) HandleAuthorizationServerMetadata(c *gin.Context) {
	issuer := h.resolveIssuer(c)
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/oauth/authorize",
		"token_endpoint":                        issuer + "/api/open/v1/oauth/token",
		"revocation_endpoint":                   issuer + "/api/open/v1/oauth/revoke",
		"registration_endpoint":                 issuer + "/api/open/v1/oauth/register",
		"device_authorization_endpoint":         issuer + "/api/open/v1/oauth/device/code",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "client_credentials", "refresh_token", "urn:ietf:params:oauth:grant-type:device_code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"},
		"scopes_supported":                      defaultOAuthScopes(),
	})
}

// HandleProtectedResourceMetadata serves RFC 9728
// GET /.well-known/oauth-protected-resource.
func (h *OAuthBrowserHandler) HandleProtectedResourceMetadata(c *gin.Context) {
	issuer := h.resolveIssuer(c)
	c.JSON(http.StatusOK, gin.H{
		"resource":                 issuer + "/api/open/v1",
		"authorization_servers":    []string{issuer},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         defaultOAuthScopes(),
	})
}

// HandleDeviceCode handles RFC 8628 POST /api/open/v1/oauth/device/code.
func (h *OAuthBrowserHandler) HandleDeviceCode(c *gin.Context) {
	var body struct {
		ClientID string `json:"client_id" form:"client_id"`
		Scope    string `json:"scope" form:"scope"`
	}
	if err := c.ShouldBind(&body); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Invalid Request", "invalid device authorization payload"))
		return
	}
	clientID := strings.TrimSpace(body.ClientID)
	if clientID == "" {
		problem.Write(c, problem.BadRequest("INVALID_CLIENT", "Invalid Client", "client_id is required"))
		return
	}

	deviceCode, err := randomHex(24)
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", "failed to generate device code"))
		return
	}
	userCode, err := randomUserCode()
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", "failed to generate user code"))
		return
	}

	issuer := h.resolveIssuer(c)
	verificationURI := issuer + "/oauth/device"
	expiresIn := 600
	interval := 5
	rec := &DeviceCodeRecord{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		ClientID:                clientID,
		Scope:                   strings.TrimSpace(body.Scope),
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?user_code=" + url.QueryEscape(userCode),
		ExpiresAt:               h.now().UTC().Add(time.Duration(expiresIn) * time.Second),
		Interval:                interval,
		Status:                  "pending",
	}
	if err := h.deviceStore.CreateDeviceCode(c.Request.Context(), rec); err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", "failed to persist device code"))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"device_code":               rec.DeviceCode,
		"user_code":                 rec.UserCode,
		"verification_uri":          rec.VerificationURI,
		"verification_uri_complete": rec.VerificationURIComplete,
		"expires_in":                expiresIn,
		"interval":                  interval,
	})
}

// HandleDeviceApprove handles RFC 8628 POST /api/open/v1/oauth/device/approve.
func (h *OAuthBrowserHandler) HandleDeviceApprove(c *gin.Context) {
	p, ok := h.resolveActorPrincipal(c)
	if !ok {
		problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "authentication required"))
		return
	}

	var body struct {
		UserCode string `json:"user_code"`
		Approved *bool  `json:"approved"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Invalid Request", "invalid JSON payload"))
		return
	}
	userCode := strings.TrimSpace(body.UserCode)
	if userCode == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Invalid Request", "user_code is required"))
		return
	}
	approved := true
	if body.Approved != nil {
		approved = *body.Approved
	}

	rec, err := h.deviceStore.UpdateDeviceCodeDecision(c.Request.Context(), userCode, approved, p)
	if err != nil {
		switch {
		case errors.Is(err, ErrDeviceCodeNotFound):
			problem.Write(c, problem.NotFound("DEVICE_CODE_NOT_FOUND", "Not Found", "device code not found"))
		case errors.Is(err, ErrDeviceCodeExpired):
			problem.Write(c, problem.BadRequest("DEVICE_CODE_EXPIRED", "Expired", "device code expired"))
		default:
			problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", "failed to update device code"))
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"status":    rec.Status,
		"user_code": rec.UserCode,
		"client_id": rec.ClientID,
	})
}

func (h *OAuthBrowserHandler) resolveActorPrincipal(c *gin.Context) (principal.Principal, bool) {
	if p, ok := principal.FromContext(c.Request.Context()); ok {
		return p, true
	}
	if h.sessionResolver != nil {
		if p, err := h.sessionResolver(c.Request.Context(), c.Request); err == nil && p != nil {
			return *p, true
		}
	}
	return principal.Principal{}, false
}

func (h *OAuthBrowserHandler) resolveIssuer(c *gin.Context) string {
	if h.issuer != "" {
		return h.issuer
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(c.Request.Host)
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func defaultOAuthScopes() []string {
	return []string{
		"domains:read", "domains:write",
		"mailboxes:read", "mailboxes:write",
		"aliases:read", "aliases:write",
		"pats:read", "pats:write",
		"oauth:read", "oauth:write",
		"openmail:read", "openmail:send",
	}
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomUserCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, 9)
	for i := 0; i < 4; i++ {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	out[4] = '-'
	for i := 0; i < 4; i++ {
		out[5+i] = alphabet[int(buf[4+i])%len(alphabet)]
	}
	return string(out), nil
}
