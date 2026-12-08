package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/principal"
)

const (
	// CookieAdminSIDHost is the __Host- prefixed admin session cookie name.
	CookieAdminSIDHost = "__Host-urmail_admin_sid"
	// CookieAdminSID is the fallback admin session cookie name (HTTP dev).
	CookieAdminSID = "urmail_admin_sid"
	// CookieMailSIDHost is the __Host- prefixed mailbox session cookie name.
	CookieMailSIDHost = "__Host-urmail_mail_sid"
	// CookieMailSID is the fallback mailbox session cookie name (HTTP dev).
	CookieMailSID = "urmail_mail_sid"
)

var (
	// ErrMissingSessionCredentials is returned when no session cookie or bearer token is present.
	ErrMissingSessionCredentials = errors.New("gateway: missing session credentials")
	// ErrSessionNotFound is returned when the session ID cannot be found in storage.
	ErrSessionNotFound = errors.New("gateway: session not found")
	// ErrSessionExpired is returned when the session has expired or been revoked.
	ErrSessionExpired = errors.New("gateway: session expired or revoked")
	// ErrSessionOriginMismatch is returned when the request origin host does not match the session.
	ErrSessionOriginMismatch = errors.New("gateway: session origin host mismatch")
	// ErrSessionMFARequired is returned when console MFA is enforced and the admin session has not completed MFA.
	ErrSessionMFARequired = errors.New("gateway: admin session mfa verification required")
)

// AdminSessionRecord represents a locally-resolved panel admin session.
type AdminSessionRecord struct {
	TenantID         int64
	UserID           int64
	AccountProfileID int64
	IsSuperAdmin     bool
	Permissions      []string
	DomainScope      string
	AllowedDomainIDs []int64
	OriginHost       string
	MfaVerifiedAt    int64
	ExpiresAt        time.Time
	Revoked          bool
}

// MailboxSessionRecord represents a locally-resolved webmail session.
type MailboxSessionRecord struct {
	TenantID         int64
	MailboxID        int64
	Address          string
	AccountProfileID int64
	OriginHost       string
	ExpiresAt        time.Time
	Revoked          bool
}

// SessionLookup resolves hashed session tokens directly from local storage
// (PostgreSQL / cache) without making per-request HTTP callbacks to urmaild.
type SessionLookup interface {
	LookupAdminSession(ctx context.Context, tokenHash string) (*AdminSessionRecord, error)
	LookupMailboxSession(ctx context.Context, tokenHash string) (*MailboxSessionRecord, error)
}

// LocalSessionOption configures LocalSessionResolver.
type LocalSessionOption func(*LocalSessionResolver)

// WithSessionClock overrides the clock used for session expiration checks.
func WithSessionClock(now func() time.Time) LocalSessionOption {
	return func(r *LocalSessionResolver) {
		if now != nil {
			r.now = now
		}
	}
}

// WithEnforceConsoleMFA configures whether unverified admin sessions are rejected.
func WithEnforceConsoleMFA(enforce bool) LocalSessionOption {
	return func(r *LocalSessionResolver) {
		r.enforceConsoleMFA = enforce
	}
}

// LocalSessionResolver resolves admin and mailbox sessions locally from
// SessionLookup and produces signed internal Principal tokens.
type LocalSessionResolver struct {
	lookup            SessionLookup
	signer            principal.Signer
	now               func() time.Time
	enforceConsoleMFA bool
}

// NewLocalSessionResolver constructs a LocalSessionResolver.
func NewLocalSessionResolver(lookup SessionLookup, signer principal.Signer, opts ...LocalSessionOption) *LocalSessionResolver {
	r := &LocalSessionResolver{
		lookup: lookup,
		signer: signer,
		now:    time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// HashSessionToken returns the lowercase SHA-256 hex digest of a raw session token.
func HashSessionToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// Resolve implements the OpenAPIDeps.SessionResolver signature. It inspects
// admin cookies, mailbox cookies, or Authorization Bearer tokens and returns a
// populated Principal without calling urmaild over HTTP.
func (r *LocalSessionResolver) Resolve(ctx context.Context, req *http.Request) (*principal.Principal, error) {
	if r == nil || r.lookup == nil {
		return nil, ErrSessionNotFound
	}
	if req == nil {
		return nil, ErrMissingSessionCredentials
	}

	if adminToken := extractCookieToken(req, CookieAdminSIDHost, CookieAdminSID); adminToken != "" {
		return r.resolveAdmin(ctx, req, HashSessionToken(adminToken))
	}

	if mailToken := extractCookieToken(req, CookieMailSIDHost, CookieMailSID); mailToken != "" {
		return r.resolveMailbox(ctx, req, HashSessionToken(mailToken))
	}

	if bearer := extractBearerToken(req); bearer != "" {
		hash := HashSessionToken(bearer)
		p, err := r.resolveAdmin(ctx, req, hash)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, ErrSessionNotFound) {
			return nil, err
		}
		return r.resolveMailbox(ctx, req, hash)
	}

	return nil, ErrMissingSessionCredentials
}

// ResolveAndSign resolves the request session and signs an internal Principal
// token using the configured Signer.
func (r *LocalSessionResolver) ResolveAndSign(ctx context.Context, req *http.Request) (principal.Principal, string, error) {
	p, err := r.Resolve(ctx, req)
	if err != nil {
		return principal.Principal{}, "", err
	}
	if r.signer == nil {
		return *p, "", principal.ErrInvalidSigner
	}
	tok, err := r.signer.Sign(*p)
	if err != nil {
		return principal.Principal{}, "", err
	}
	return *p, tok, nil
}

func (r *LocalSessionResolver) resolveAdmin(ctx context.Context, req *http.Request, tokenHash string) (*principal.Principal, error) {
	rec, err := r.lookup.LookupAdminSession(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.UserID <= 0 {
		return nil, ErrSessionNotFound
	}
	if rec.Revoked || (!rec.ExpiresAt.IsZero() && !r.now().Before(rec.ExpiresAt)) {
		return nil, ErrSessionExpired
	}
	if !originHostAllowed(req, rec.OriginHost) {
		return nil, ErrSessionOriginMismatch
	}
	if r.enforceConsoleMFA && rec.MfaVerifiedAt == 0 {
		return nil, ErrSessionMFARequired
	}

	tenantID := rec.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	role := "admin"
	if rec.IsSuperAdmin {
		role = principal.RolePlatformAdmin
	}
	domainScope := strings.TrimSpace(rec.DomainScope)
	if domainScope == "" && rec.IsSuperAdmin {
		domainScope = "all"
	}

	return &principal.Principal{
		TenantID:         tenantID,
		UserID:           rec.UserID,
		SubType:          principal.SubTypeAdmin,
		AccountProfileID: rec.AccountProfileID,
		IsSuperAdmin:     rec.IsSuperAdmin,
		DomainScope:      domainScope,
		AllowedDomainIDs: slices.Clone(rec.AllowedDomainIDs),
		Role:             role,
		AuthType:         principal.AuthTypeSession,
		Scopes:           rbac.AllowedOpenAPIScopes(rec.IsSuperAdmin, rec.Permissions),
	}, nil
}

func (r *LocalSessionResolver) resolveMailbox(ctx context.Context, req *http.Request, tokenHash string) (*principal.Principal, error) {
	rec, err := r.lookup.LookupMailboxSession(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.MailboxID <= 0 {
		return nil, ErrSessionNotFound
	}
	if rec.Revoked || (!rec.ExpiresAt.IsZero() && !r.now().Before(rec.ExpiresAt)) {
		return nil, ErrSessionExpired
	}
	if !originHostAllowed(req, rec.OriginHost) {
		return nil, ErrSessionOriginMismatch
	}

	tenantID := rec.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}

	return &principal.Principal{
		TenantID:         tenantID,
		MailboxID:        rec.MailboxID,
		SubType:          principal.SubTypeMailbox,
		AccountProfileID: rec.AccountProfileID,
		Role:             "mailbox_user",
		AuthType:         principal.AuthTypeSession,
		Scopes: []string{
			"pats:read", "pats:write",
			"oauth:read", "oauth:write",
		},
	}, nil
}

func extractCookieToken(req *http.Request, names ...string) string {
	https := isHTTPSRequest(req)
	for _, name := range names {
		if strings.HasPrefix(name, "__Host-") && !https {
			continue
		}
		c, err := req.Cookie(name)
		if err == nil && strings.TrimSpace(c.Value) != "" {
			return strings.TrimSpace(c.Value)
		}
	}
	return ""
}

func isHTTPSRequest(req *http.Request) bool {
	if req == nil {
		return false
	}
	if req.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(req.Header.Get("X-Forwarded-Proto"))
	if idx := strings.Index(proto, ","); idx >= 0 {
		proto = strings.TrimSpace(proto[:idx])
	}
	return strings.EqualFold(proto, "https")
}

func extractBearerToken(req *http.Request) string {
	auth := strings.TrimSpace(req.Header.Get("Authorization"))
	if auth == "" {
		return ""
	}
	parts := strings.SplitN(auth, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func originHostAllowed(req *http.Request, originHost string) bool {
	originHost = normalizeHost(originHost)
	if originHost == "" {
		return true
	}
	reqHost := normalizeHost(req.Header.Get("X-Forwarded-Host"))
	if reqHost == "" {
		reqHost = normalizeHost(req.Host)
	}
	if reqHost == "" {
		return false
	}
	return strings.EqualFold(reqHost, originHost)
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if h == "" {
		return ""
	}
	if idx := strings.Index(h, ","); idx >= 0 {
		h = strings.TrimSpace(h[:idx])
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.ToLower(host)
	}
	return strings.ToLower(h)
}
