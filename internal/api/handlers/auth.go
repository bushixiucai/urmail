package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/passwordwork"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/services/integration/approval"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// dummyPasswordHash is verified against whenever a login names an unknown
// user, so that both failure paths perform the same expensive hash
// computation and response timing cannot enumerate accounts.
var dummyPasswordHash = func() string {
	hash, err := panelpassword.Hash("urmail-dummy-password-for-timing")
	if err != nil {
		panic("password hash: " + err.Error())
	}
	return hash
}()

var dummyMailboxPasswordHash = func() string {
	hash, err := domainMail.HashPassword("urmail-dummy-password-for-timing")
	if err != nil {
		panic(err)
	}
	return hash
}()

func randomHexToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// AuthStore is the platform-scoped authentication persistence boundary.
type AuthStore interface {
	PlatformRotatePanelPassword(context.Context, store.PlatformRotatePanelPasswordParams) (int64, error)
	PlatformChangePanelMFA(context.Context, store.PlatformChangePanelMFAParams) (int64, error)
	PlatformRehashPanelPassword(context.Context, store.PlatformRehashPanelPasswordParams) (int64, error)
	GetUserByEmail(ctx context.Context, email string) (store.GetUserByEmailRow, error)
	GetUserByID(ctx context.Context, id int64) (store.GetUserByIDRow, error)
	GetUserTenants(ctx context.Context, userID int64) ([]store.GetUserTenantsRow, error)
	CheckPlatformAdmin(ctx context.Context, userID int64) (bool, error)
	GetSessionByID(ctx context.Context, id string) (store.Sessions, error)
	CreateSession(ctx context.Context, arg store.CreateSessionParams) (store.Sessions, error)
	DeleteSession(ctx context.Context, id string) error
	MarkSessionMFAVerified(ctx context.Context, id string) error
	UpdateSessionTenant(ctx context.Context, arg store.UpdateSessionTenantParams) error
	SetMFASecret(ctx context.Context, arg store.SetMFASecretParams) error
	EnableUserMFA(ctx context.Context, arg store.EnableUserMFAParams) error
	DisableUserMFA(ctx context.Context, id int64) error
	ConsumeRecoveryCode(ctx context.Context, arg store.ConsumeRecoveryCodeParams) (int64, error)
	UpdateUserPassword(ctx context.Context, arg store.UpdateUserPasswordParams) error
	DeleteOtherUserSessions(ctx context.Context, arg store.DeleteOtherUserSessionsParams) error
	ListSessionsForUser(ctx context.Context, userID int64) ([]store.ListSessionsForUserRow, error)
	DeleteUserSession(ctx context.Context, arg store.DeleteUserSessionParams) (int64, error)
}

// AuthHandler serves panel authentication and session management.
type AuthHandler struct {
	Store   AuthStore
	Secrets SecretsBox
	// PanelDomain is the primary domain the panel is served under. When it
	// is set, a successful login additionally issues the parent-domain
	// HttpOnly session cookie the Grafana AuthProxy chain consumes
	// (GRAFANA-DESIGN §4 option 1); empty keeps the historical localStorage
	// token-only behavior.
	PanelDomain string
	// Issuer overrides the TOTP authenticator issuer name (defaults to "urMail").
	Issuer string
	// Approval bridges generic plugin approval channels, Push MFA challenges, and anomaly outbox events.
	Approval *approval.Store
	// AdminStore loads single-platform RBAC permissions and primary workspace ID.
	AdminStore middleware.AdminAccessStore
	// Mailbox revokes companion workspace sessions on unified logout.
	Mailbox *MailboxNativeHandler
	// PlatformPool writes platform audit logs for auth lifecycle events.
	PlatformPool *db.Pool
}

// authError writes a structured i18n error JSON response.
func authError(c *gin.Context, status int, code string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": "error." + code}})
}

// authProxyCookie is the parent-domain HttpOnly session cookie issued on
// login so the Caddy forward_auth chain can authenticate the browser against
// /api/v1/auth/check without any JavaScript access to the credential.
const authProxyCookie = "urmail_panel_session"

// SecretsBox is the subset of secrets.Box used by the auth handler.
type SecretsBox interface {
	EncryptString(plain string) (string, error)
	DecryptString(value string) (string, error)
}

// NewAuthHandler wires authentication.
func NewAuthHandler(s AuthStore) *AuthHandler {
	return &AuthHandler{Store: s}
}

func authScopeContext(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	if sc, ok := isolation.ScopeFromContext(ctx); ok && sc.Scope == isolation.ScopePlatform {
		return ctx
	}
	actorID, _ := middleware.GetUserID(c)
	return isolation.WithScope(ctx, isolation.ScopeContext{
		Scope:   isolation.ScopePlatform,
		ActorID: actorID,
	})
}

func (h *AuthHandler) decryptMFA(value string) (string, error) {
	if h.Secrets == nil {
		return value, nil
	}
	return h.Secrets.DecryptString(value)
}

// LoginRequest supplies the first authentication factor.
type LoginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

// LoginResponse returns a session or a pending second-factor challenge.
type LoginResponse struct {
	Token     string `json:"token"`
	CSRFToken string `json:"csrf_token"`
	User      struct {
		ID          int64  `json:"id"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Locale      string `json:"locale"`
	} `json:"user"`
	Tenants []store.GetUserTenantsRow `json:"tenants"`
	IsAdmin bool                      `json:"is_admin"`
	Admin   *middleware.AdminAccess   `json:"admin,omitempty"`

	// CurrentTenantID is the tenant the new session is bound to. The browser
	// must use this value instead of assuming tenants[0].
	CurrentTenantID *int64 `json:"current_tenant_id,omitempty"`

	// Set on the first login leg when the user has MFA enabled: no session
	// is created until the second factor is verified via /auth/mfa/verify.
	MfaRequired         bool   `json:"mfa_required,omitempty"`
	MfaToken            string `json:"mfa_token,omitempty"`
	AdminToken          string `json:"admin_token,omitempty"`
	MailboxToken        string `json:"mailbox_token,omitempty"`
	Mailbox             gin.H  `json:"mailbox,omitempty"`
	ConsoleAllowed      bool   `json:"console_allowed"`
	NeedsMailboxBinding bool   `json:"needs_mailbox_binding"`
}

// Login verifies the password and requires a second factor when enabled.
func (h *AuthHandler) Login(c *gin.Context) {
	var req LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil || !passwordwork.ValidVerification(req.Password) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_PARAMS", "message": "common.invalid_params"},
		})
		return
	}

	limiterKey := c.ClientIP() + "|" + req.Email
	ipKey := ipKeyFromLimiterKey(limiterKey)
	reservation, err := loginAttempts.BeginAttempt(limiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	defer reservation.Discard()

	authCtx := authScopeContext(c)
	user, err := h.Store.GetUserByEmail(authCtx, req.Email)
	if err != nil {
		// Unknown user: burn the same hash cost as the verify path so the
		// response time does not reveal whether the account exists.
		if _, available := panelPasswordMatches(c, req.Password, dummyPasswordHash); !available {
			return
		}
		reservation.RecordFailure()
		h.recordFailedLoginAnomaly(c, req.Email, user.ID)
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
		})
		return
	}
	// The mailbox credential is the only password that is verified; users.password_hash
	// is a derived copy refreshed here when it has drifted (see verifyAdminPassword).
	matches, available, healed := h.verifyAdminPassword(c, user.ID, user.Email, user.PasswordHash, req.Password)
	if !available {
		return
	}
	if healed {
		fresh, readErr := h.Store.GetUserByEmail(authCtx, req.Email)
		if readErr != nil {
			authError(c, 503, "DB_ERROR")
			return
		}
		user = fresh
	}
	if !matches {
		if panelpassword.NeedsUpgrade(user.PasswordHash) {
			if _, available := panelPasswordMatches(c, req.Password, dummyPasswordHash); !available {
				return
			}
		}
		reservation.RecordFailure()
		h.recordFailedLoginAnomaly(c, req.Email, user.ID)
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
		})
		return
	}
	if panelpassword.NeedsUpgrade(user.PasswordHash) {
		upgraded, hashErr := panelpassword.Rehash(c.Request.Context(), req.Password)
		if hashErr != nil {
			authError(c, 429, "AUTH_RATE_LIMITED")
			return
		}
		n, upgradeErr := h.Store.PlatformRehashPanelPassword(authCtx, store.PlatformRehashPanelPasswordParams{UserID: user.ID, ExpectedHash: user.PasswordHash, PasswordHash: upgraded})
		if upgradeErr != nil {
			authError(c, 503, "DB_ERROR")
			return
		}
		if n != 1 {
			fresh, readErr := h.Store.GetUserByEmail(authCtx, req.Email)
			if readErr != nil || fresh.CredentialVersion != user.CredentialVersion {
				reservation.RecordFailure()
				authError(c, 401, "INVALID_CREDENTIALS")
				return
			}
			matches, available := panelPasswordMatches(c, req.Password, fresh.PasswordHash)
			if !available {
				return
			}
			if !matches {
				reservation.RecordFailure()
				authError(c, 401, "INVALID_CREDENTIALS")
				return
			}
			user = fresh
		} else {
			// 引擎语义差异：SQLite（S5 current_setting 恒 NULL）凭据代触发器在
			// rehash 时必自增，PG/测试替身语义则不自增。两类语义下会话都必须绑定
			// 「重读后的当前行」：CAS 成功后服务端重读现行值并要求该行仍以同一口令
			// 通过验证，不一致即 401（并发改写/半写状态 fail-closed）；旧代随引擎
			// 语义自然失效（SQLite）或保留（PG）。
			fresh, readErr := h.Store.GetUserByEmail(authCtx, req.Email)
			if readErr != nil {
				reservation.RecordFailure()
				authError(c, 401, "INVALID_CREDENTIALS")
				return
			}
			matches, available := panelPasswordMatches(c, req.Password, fresh.PasswordHash)
			if !available {
				return
			}
			if !matches {
				reservation.RecordFailure()
				authError(c, 401, "INVALID_CREDENTIALS")
				return
			}
			user = fresh
		}
	}
	if user.MfaEnabled {
		// MFA 首腿通过仅释放 pending 状态，不提前重置 identity 历史；第二腿独立进行预留。
		mfaToken, err := pendingMFATokens.issueForRequest(c, user.ID, limiterKey, user.CredentialVersion)
		if err != nil {
			authError(c, 429, "AUTH_RATE_LIMITED")
			return
		}
		reservation.Discard()
		c.JSON(http.StatusOK, gin.H{
			"mfa_required":            true,
			"mfa_token":               mfaToken,
			"push_approval_available": h.pushApprovalAvailable(c.Request.Context(), user.ID),
		})
		return
	}

	reservation.CompleteSuccess()
	h.establishSession(c, user.ID, user.Email, user.DisplayName, user.Locale, false, user.PasswordHash, user.CredentialVersion)
}

// establishSession creates the session row and writes the full login
// response. It is shared by the single-factor login path and the second
// MFA leg.
func (h *AuthHandler) establishSession(c *gin.Context, userID int64, email string, displayName pgtype.Text, locale string, mfaVerified bool, expectedHash string, expectedVersion int64) {
	h.establishSessionWithMailbox(c, userID, email, displayName, locale, mfaVerified, expectedHash, expectedVersion, "", nil)
}

func (h *AuthHandler) establishSessionWithMailbox(c *gin.Context, userID int64, email string, displayName pgtype.Text, locale string, mfaVerified bool, expectedHash string, expectedVersion int64, mboxToken string, mailboxInfo gin.H) {
	c.Header("Cache-Control", "no-store")
	token, err := randomHexToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{"code": "INTERNAL_ERROR"},
		})
		return
	}

	csrfToken, err := randomHexToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{"code": "INTERNAL_ERROR"},
		})
		return
	}

	authCtx := authScopeContext(c)
	tenants, _ := h.Store.GetUserTenants(authCtx, userID)
	isAdmin, _ := h.Store.CheckPlatformAdmin(authCtx, userID)
	var adminAccess *middleware.AdminAccess
	if h.AdminStore != nil {
		loaded, loadErr := h.AdminStore.LoadAdminAccess(authCtx, userID)
		if loadErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if loaded == nil {
			authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
			return
		}
		adminAccess = loaded
		isAdmin = loaded.IsSuperAdmin
	}
	if brand, ok := c.Get(middleware.ContextBrandID); ok {
		filtered := make([]store.GetUserTenantsRow, 0, len(tenants))
		for _, tenant := range tenants {
			if tenant.BrandID == brand.(int64) {
				filtered = append(filtered, tenant)
			}
		}
		tenants = filtered
		isAdmin = false
		if len(tenants) == 0 && adminAccess == nil {
			authError(c, 403, "BRAND_HOST_TENANT_MISMATCH")
			return
		}
	}

	var defaultTenantID pgtype.Int8
	if len(tenants) > 0 {
		defaultTenantID = pgtype.Int8{Int64: tenants[0].ID, Valid: true}
	} else if h.AdminStore != nil {
		if tid, tErr := h.AdminStore.PrimaryTenantID(authCtx); tErr == nil && tid > 0 {
			defaultTenantID = pgtype.Int8{Int64: tid, Valid: true}
		}
	}

	session, err := h.Store.CreateSession(authCtx, store.CreateSessionParams{
		ID:           middleware.HashSessionToken(token),
		OriginHost:   middleware.OriginHost(c.Request.Host),
		UserID:       userID,
		ExpectedHash: expectedHash, ExpectedVersion: expectedVersion,
		TenantID:  defaultTenantID,
		CsrfToken: csrfToken,
		UserAgent: pgtype.Text{String: c.Request.UserAgent(), Valid: true},
		ExpiresAt: timeutil.Micro(time.Now().Add(7 * 24 * time.Hour)),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{"code": "SESSION_CREATE_FAILED", "message": "auth.session_failed"},
		})
		return
	}

	if mfaVerified {
		if err := h.Store.MarkSessionMFAVerified(authCtx, session.ID); err != nil {
			if err := h.Store.DeleteSession(authCtx, session.ID); err != nil {
				authError(c, 503, "DB_ERROR")
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SESSION_CREATE_FAILED"}})
			return
		}
	}

	resp := LoginResponse{
		Token:               token,
		AdminToken:          token,
		MailboxToken:        mboxToken,
		Mailbox:             mailboxInfo,
		CSRFToken:           session.CsrfToken,
		Tenants:             tenants,
		IsAdmin:             isAdmin,
		Admin:               adminAccess,
		ConsoleAllowed:      adminAccess != nil || isAdmin,
		NeedsMailboxBinding: mailboxInfo == nil,
	}
	resp.User.ID = userID
	resp.User.Email = email
	if displayName.Valid {
		resp.User.DisplayName = displayName.String
	}
	resp.User.Locale = locale
	if defaultTenantID.Valid {
		tenantID := defaultTenantID.Int64
		resp.CurrentTenantID = &tenantID
	}

	maxAge := int((session.ExpiresAt - timeutil.NowMicro()) / 1_000_000)
	if maxAge < 0 {
		maxAge = 0
	}
	middleware.SetAdminSessionCookie(c, token, maxAge)
	middleware.SetCSRFCookie(c, session.CsrfToken, maxAge)

	// GRAFANA-DESIGN §4 option 1: issue the parent-domain HttpOnly session
	// cookie for the Caddy forward_auth → /api/v1/auth/check chain. The
	// JavaScript-readable bearer token in the response body stays unchanged;
	// this cookie is HttpOnly, so the panel credential surface does not
	// grow. SameSite=Lax keeps the cookie attached to same-site navigations
	// (the Grafana entry) without cross-site exposure.
	if h.PanelDomain != "" {
		secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie(authProxyCookie, token, maxAge, "/", "."+h.PanelDomain, secure, true)
	}

	c.JSON(http.StatusOK, resp)
}

func readAuthProxyCookie(c *gin.Context) string {
	if token, ok := middleware.ReadAdminSessionCookie(c); ok && token != "" {
		return token
	}
	if token, err := c.Cookie(authProxyCookie); err == nil && token != "" {
		return token
	}
	return ""
}

// CheckAuthProxy validates the AuthProxy chain credential (GRAFANA-DESIGN
// §4): the parent-domain HttpOnly cookie issued at login, or the standard
// bearer token Caddy copies through. Only a live platform-admin session
// earns a 200 with the mailbox and role headers Grafana's auth.proxy maps
// to its Admin role; every other request is rejected fail-closed with 403,
// so no Viewer role can ever exist on the monitoring plane.
func (h *AuthHandler) CheckAuthProxy(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	token := readAuthProxyCookie(c)
	if token == "" {
		if supplied := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "); supplied != "" && supplied != c.GetHeader("Authorization") {
			token = supplied
		}
	}
	email, status := h.dashboardAdmin(c, token)
	if status != http.StatusOK {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Header("X-URMAIL-Mailbox", email)
	c.Header("X-WEBAUTH-ROLE", "Admin")
	c.Status(http.StatusOK)
}

// DashboardAccess reports whether a document navigation can authenticate as
// the current panel user. The bearer selects the panel identity when both
// credentials exist. The navigation itself can only present the cookie.
func (h *AuthHandler) DashboardAccess(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	cookie := readAuthProxyCookie(c)
	token := cookie
	if header := c.GetHeader("Authorization"); header != "" {
		var ok bool
		token, ok = strings.CutPrefix(header, "Bearer ")
		if !ok {
			c.Status(http.StatusUnauthorized)
			return
		}
	}
	_, status := h.dashboardAdmin(c, token)
	if status != http.StatusOK {
		c.Status(status)
		return
	}
	c.JSON(http.StatusOK, gin.H{"browser_session_ready": cookie == token})
}

// Preflight and proxy authorization must agree on the session origin and role.
func (h *AuthHandler) dashboardAdmin(c *gin.Context, token string) (string, int) {
	if token == "" {
		return "", http.StatusUnauthorized
	}
	if _, branded := c.Get(middleware.ContextBrandID); branded {
		return "", http.StatusForbidden
	}
	if h.Store == nil {
		return "", http.StatusServiceUnavailable
	}
	ctx := authScopeContext(c)
	session, err := h.Store.GetSessionByID(ctx, middleware.HashSessionToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return "", http.StatusUnauthorized
	}
	if err != nil {
		return "", http.StatusServiceUnavailable
	}
	if session.ExpiresAt != 0 && session.ExpiresAt <= timeutil.NowMicro() ||
		!middleware.SessionOriginAllowed(c, session.OriginHost) {
		return "", http.StatusUnauthorized
	}
	if h.AdminStore != nil {
		access, loadErr := h.AdminStore.LoadAdminAccess(ctx, session.UserID)
		if loadErr != nil {
			return "", http.StatusServiceUnavailable
		}
		if access == nil || !rbac.HasPermission(access.IsSuperAdmin, access.Permissions, rbac.PermMonitoringRead) {
			return "", http.StatusForbidden
		}
	} else {
		admin, err := h.Store.CheckPlatformAdmin(ctx, session.UserID)
		if err != nil {
			return "", http.StatusServiceUnavailable
		}
		if !admin {
			return "", http.StatusForbidden
		}
	}
	user, err := h.Store.GetUserByID(ctx, session.UserID)
	if err != nil || user.Email == "" {
		return "", http.StatusServiceUnavailable
	}
	return user.Email, http.StatusOK
}

// Logout revokes the authenticated session and expires the AuthProxy
// cookie, so the browser stops replaying a dead credential to the Caddy
// forward_auth chain (QA PR150 P1-3).
func (h *AuthHandler) Logout(c *gin.Context) {
	var sessionID string
	var userID int64
	val, exists := c.Get(middleware.ContextSession)
	if exists {
		if session, ok := val.(store.Sessions); ok {
			sessionID = session.ID
			userID = session.UserID
			if err := h.Store.DeleteSession(authScopeContext(c), session.ID); err != nil {
				authError(c, 503, "DB_ERROR")
				return
			}
		}
	}
	if mboxToken, ok := middleware.ReadMailboxSessionCookie(c); ok && mboxToken != "" {
		hash := mailboxprincipal.HashToken(mboxToken)
		if h.Mailbox != nil {
			if h.Mailbox.Vault != nil {
				h.Mailbox.Vault.Delete(hash)
			}
			if h.Mailbox.Sessions != nil {
				_ = h.Mailbox.Sessions.Revoke(c.Request.Context(), hash)
			}
		}
	}
	middleware.ClearAdminSessionCookie(c)
	middleware.ClearMailboxSessionCookie(c)
	clearSieveCookie(c)
	middleware.ClearCSRFCookie(c)
	if h.PanelDomain != "" {
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie(authProxyCookie, "", -1, "/", "."+h.PanelDomain, true, true)
		// Tidy-up only (QA pathfix P3②): Grafana itself clears its session
		// on /dashboard/logout; this just stops the browser carrying a dead
		// grafana_session around. It does NOT revoke anything server-side —
		// the AuthProxy check rejects every non-panel credential anyway.
		c.SetCookie("grafana_session", "", -1, "/dashboard", "", true, true)
	}
	recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, 1, userID, "auth.logout", "session", sessionID, gin.H{"outcome": "succeeded"})
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Me returns the authenticated identity, mailbox, and console/RBAC state.
// It accepts either an admin session (cookie or Bearer) or a mailbox session cookie.
func (h *AuthHandler) Me(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	authCtx := authScopeContext(c)

	var (
		userID       int64
		adminSession *store.Sessions
	)
	if uid, ok := middleware.GetUserID(c); ok && uid > 0 {
		userID = uid
		if val, exists := c.Get(middleware.ContextSession); exists {
			if sess, ok := val.(store.Sessions); ok {
				adminSession = &sess
			}
		}
	} else if h.Store != nil {
		var adminToken string
		var explicitBearer bool
		if authHeader := c.GetHeader("Authorization"); authHeader != "" {
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
				c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
				return
			}
			adminToken = strings.TrimSpace(parts[1])
			explicitBearer = true
		} else if cookieToken, ok := middleware.ReadAdminSessionCookie(c); ok && cookieToken != "" {
			adminToken = cookieToken
		}
		if adminToken != "" {
			sess, err := h.Store.GetSessionByID(authCtx, middleware.HashSessionToken(adminToken))
			if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, pgx.ErrNoRows) {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
			if err == nil && middleware.SessionOriginAllowed(c, sess.OriginHost) {
				brandAllowed := true
				if brandID, branded := c.Get(middleware.ContextBrandID); branded {
					brandAllowed = false
					if checker, ok := h.Store.(interface {
						PlatformTenantBrandMatches(context.Context, store.PlatformTenantBrandMatchesParams) (bool, error)
					}); ok && sess.TenantID.Valid {
						if matched, bErr := checker.PlatformTenantBrandMatches(authCtx, store.PlatformTenantBrandMatchesParams{ID: sess.TenantID.Int64, BrandID: brandID.(int64)}); bErr == nil {
							brandAllowed = matched
						}
					}
				}
				if brandAllowed {
					userID = sess.UserID
					adminSession = &sess
				}
			} else if explicitBearer {
				c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
				return
			}
		}
	}

	var validMailboxSession *webmail.Session
	if h.Mailbox != nil && h.Mailbox.Sessions != nil {
		if mboxToken, ok := middleware.ReadMailboxSessionCookie(c); ok && mboxToken != "" {
			mboxSess, mErr := h.Mailbox.Sessions.Get(ctx, mailboxprincipal.HashToken(mboxToken))
			if webmail.ClassifySessionLookup(mboxSess, mErr, time.Now()) == webmail.Valid &&
				mboxSess.Address != "" &&
				middleware.SessionOriginAllowed(c, mboxSess.OriginHost) {
				validMailboxSession = &mboxSess
			}
		}
	}

	if userID == 0 && validMailboxSession == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	if userID == 0 && validMailboxSession != nil {
		_, _, displayName, _, mboxMFAEnabled := h.lookupMailboxMeta(ctx, validMailboxSession.MailboxID)
		if mboxState, mErr := h.lookupMailboxMFAState(ctx, validMailboxSession.TenantID, validMailboxSession.MailboxID); mErr == nil && mboxState.ID > 0 {
			mboxMFAEnabled = mboxState.MfaEnabled
		}
		csrfToken, _ := c.Cookie(middleware.CSRFCookieName)
		if strings.TrimSpace(csrfToken) == "" {
			if tok, tokErr := randomHexToken(); tokErr == nil && tok != "" {
				csrfToken = tok
				maxAge := int(time.Until(validMailboxSession.ExpiresAt).Seconds())
				if maxAge < 60 {
					maxAge = 30 * 60
				}
				middleware.SetCSRFCookie(c, csrfToken, maxAge)
			}
		}
		resp := gin.H{
			"user": gin.H{
				"id":           validMailboxSession.MailboxID,
				"email":        validMailboxSession.Address,
				"display_name": displayName,
				"locale":       "zh-CN",
			},
			"mailbox": gin.H{
				"id":           validMailboxSession.MailboxID,
				"address":      validMailboxSession.Address,
				"display_name": displayName,
				"mfa_enabled":  mboxMFAEnabled,
			},
			"tenants":               []store.GetUserTenantsRow{},
			"is_admin":              false,
			"admin":                 nil,
			"console_allowed":       false,
			"mfa_setup_required":    false,
			"needs_mailbox_binding": false,
		}
		if csrfToken != "" {
			resp["csrf_token"] = csrfToken
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	user, err := h.Store.GetUserByID(authCtx, userID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "USER_NOT_FOUND"}})
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	tenants, err := h.Store.GetUserTenants(authCtx, userID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	isAdmin, err := h.Store.CheckPlatformAdmin(authCtx, userID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if brand, branded := c.Get(middleware.ContextBrandID); branded {
		visible := make([]store.GetUserTenantsRow, 0, len(tenants))
		for _, tenant := range tenants {
			if tenant.BrandID == brand.(int64) {
				visible = append(visible, tenant)
			}
		}
		tenants = visible
		isAdmin = false
	}

	var adminAccess *middleware.AdminAccess
	if h.AdminStore != nil {
		loaded, loadErr := h.AdminStore.LoadAdminAccess(authCtx, userID)
		if loadErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if loaded == nil {
			authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
			return
		}
		adminAccess = loaded
		isAdmin = loaded.IsSuperAdmin
	}

	var (
		currentTenantID *int64
		csrfToken       string
	)
	if adminSession != nil {
		if adminSession.TenantID.Valid {
			id := adminSession.TenantID.Int64
			currentTenantID = &id
		}
		if adminSession.CsrfToken != "" {
			csrfToken = adminSession.CsrfToken
			if cookieVal, cErr := c.Cookie(middleware.CSRFCookieName); cErr != nil || cookieVal != adminSession.CsrfToken {
				maxAge := int(time.Until(time.Unix(adminSession.ExpiresAt, 0)).Seconds())
				if maxAge < 60 {
					maxAge = 30 * 60
				}
				middleware.SetCSRFCookie(c, adminSession.CsrfToken, maxAge)
			}
		}
	}
	if currentTenantID == nil && h.AdminStore != nil {
		if tid, tErr := h.AdminStore.PrimaryTenantID(authCtx); tErr == nil && tid > 0 {
			currentTenantID = &tid
		}
	}

	mfaSetupRequired := !user.MfaEnabled
	consoleAllowed := false
	if user.MfaEnabled {
		consoleAllowed = adminSession == nil || adminSession.MfaVerifiedAt > 0
	}

	var (
		mailboxID       int64
		mboxTenantID    int64
		mboxAddr        string
		mboxDisplayName string
		mboxHash        string
		mboxMFAEnabled  bool
	)
	switch {
	case validMailboxSession != nil:
		mailboxID = validMailboxSession.MailboxID
		mboxTenantID = validMailboxSession.TenantID
		mboxAddr = validMailboxSession.Address
	case adminAccess != nil && adminAccess.MailboxID > 0:
		mailboxID = adminAccess.MailboxID
	case h.Mailbox != nil && h.Mailbox.Auth != nil:
		if tID, mID, canonical, hash, lErr := h.Mailbox.Auth.Lookup(ctx, user.Email); lErr == nil && mID > 0 {
			mailboxID = mID
			mboxTenantID = tID
			mboxAddr = canonical
			mboxHash = hash
		}
	case h.PlatformPool != nil && h.PlatformPool.Pool != nil:
		_ = h.PlatformPool.QueryRow(ctx,
			`SELECT id, tenant_id, address, COALESCE(display_name, ''), password_hash, mfa_enabled
			 FROM public.mailboxes
			 WHERE lower(address) = lower($1) AND status = 'active'
			 ORDER BY id ASC LIMIT 1`,
			user.Email,
		).Scan(&mailboxID, &mboxTenantID, &mboxAddr, &mboxDisplayName, &mboxHash, &mboxMFAEnabled)
	}

	if mailboxID > 0 {
		tID, addr, dName, hash, mfaEn := h.lookupMailboxMeta(ctx, mailboxID)
		if mboxTenantID == 0 {
			mboxTenantID = tID
		}
		if mboxAddr == "" {
			mboxAddr = addr
		}
		if mboxDisplayName == "" {
			mboxDisplayName = dName
		}
		if mboxHash == "" {
			mboxHash = hash
		}
		mboxMFAEnabled = mboxMFAEnabled || mfaEn
		if mboxAddr == "" {
			mboxAddr = user.Email
		}
		if mboxTenantID == 0 && currentTenantID != nil {
			mboxTenantID = *currentTenantID
		}
		if mboxTenantID == 0 {
			mboxTenantID = 1
		}
	}

	var mailboxObj any
	needsMailboxBinding := true
	if mailboxID > 0 {
		needsMailboxBinding = false
		mailboxObj = gin.H{
			"id":           mailboxID,
			"address":      mboxAddr,
			"display_name": mboxDisplayName,
			"mfa_enabled":  mboxMFAEnabled || user.MfaEnabled,
		}
		if validMailboxSession == nil && h.Mailbox != nil && h.Mailbox.Sessions != nil && (!user.MfaEnabled || consoleAllowed) {
			_, _, _ = h.issueMasterWorkspaceSession(c, mboxTenantID, mailboxID, mboxAddr, mboxHash)
		}
	}

	resp := gin.H{
		"user": gin.H{
			"id":           user.ID,
			"email":        user.Email,
			"display_name": user.DisplayName.String,
			"locale":       user.Locale,
		},
		"mailbox":               mailboxObj,
		"tenants":               tenants,
		"is_admin":              isAdmin,
		"admin":                 adminAccess,
		"current_tenant_id":     currentTenantID,
		"console_allowed":       consoleAllowed,
		"mfa_setup_required":    mfaSetupRequired,
		"needs_mailbox_binding": needsMailboxBinding,
	}
	if csrfToken != "" {
		resp["csrf_token"] = csrfToken
	}
	c.JSON(http.StatusOK, resp)
}

// SwitchTenantRequest identifies an authorized destination tenant.
type SwitchTenantRequest struct {
	TenantID int64 `json:"tenant_id" binding:"required"`
}

// SwitchTenant moves the current session to another tenant the user is a
// member of. Membership is checked against user_tenant_roles, so a session
// can never be pointed at an unrelated tenant.
func (h *AuthHandler) SwitchTenant(c *gin.Context) {
	if h.AdminStore != nil {
		authError(c, http.StatusGone, "SINGLE_PLATFORM_MODE")
		return
	}
	var req SwitchTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_PARAMS", "message": "common.invalid_params"},
		})
		return
	}

	session, ok := c.Get(middleware.ContextSession)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	s, ok := session.(store.Sessions)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	authCtx := authScopeContext(c)
	tenants, err := h.Store.GetUserTenants(authCtx, s.UserID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	member := false
	for _, t := range tenants {
		if t.ID == req.TenantID {
			if brand, ok := c.Get(middleware.ContextBrandID); ok && t.BrandID != brand.(int64) {
				continue
			}
			member = true
			break
		}
	}
	if !member {
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{"code": "FORBIDDEN", "message": "error.FORBIDDEN"},
		})
		return
	}

	if err := h.Store.UpdateSessionTenant(authCtx, store.UpdateSessionTenantParams{
		ID:       s.ID,
		TenantID: pgtype.Int8{Int64: req.TenantID, Valid: true},
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok", "tenant_id": req.TenantID})
}

// keepSessionID identifies only the already authenticated current session.
func keepSessionID(c *gin.Context) string {
	if value, exists := c.Get(middleware.ContextSession); exists {
		if session, ok := value.(store.Sessions); ok {
			return session.ID
		}
	}
	return ""
}

func panelPasswordMatches(c *gin.Context, password, hash string) (bool, bool) {
	matches, err := panelpassword.VerifyContext(c.Request.Context(), password, hash)
	if err != nil {
		authError(c, 429, "AUTH_RATE_LIMITED")
		return false, false
	}
	return matches, true
}

func (h *AuthHandler) pushApprovalAvailable(ctx context.Context, userID int64) bool {
	if h == nil || h.Approval == nil || userID <= 0 {
		return false
	}
	ok, err := h.Approval.HasApprovalChannel(ctx, userID)
	return err == nil && ok
}

type loginAnomalyBucket struct {
	count       int
	windowStart time.Time
	lastAlerted time.Time
}

var (
	loginAnomalyMu      sync.Mutex
	loginAnomalyBuckets = make(map[string]*loginAnomalyBucket)
)

const (
	loginAnomalyThreshold = 3
	loginAnomalyWindow    = 10 * time.Minute
)

func (h *AuthHandler) recordFailedLoginAnomaly(c *gin.Context, email string, userID int64) {
	if h == nil || h.Approval == nil {
		return
	}
	now := time.Now().UTC()
	key := c.ClientIP() + "|" + strings.ToLower(strings.TrimSpace(email))

	loginAnomalyMu.Lock()
	b, ok := loginAnomalyBuckets[key]
	if !ok || now.Sub(b.windowStart) > loginAnomalyWindow {
		b = &loginAnomalyBucket{windowStart: now}
		loginAnomalyBuckets[key] = b
	}
	b.count++
	shouldEmit := b.count >= loginAnomalyThreshold && (b.lastAlerted.IsZero() || now.Sub(b.lastAlerted) > loginAnomalyWindow)
	if shouldEmit {
		b.lastAlerted = now
	}
	if len(loginAnomalyBuckets) > 4096 {
		for k, v := range loginAnomalyBuckets {
			if now.Sub(v.windowStart) > loginAnomalyWindow {
				delete(loginAnomalyBuckets, k)
			}
		}
	}
	count := b.count
	loginAnomalyMu.Unlock()

	if !shouldEmit {
		return
	}

	ctx := authScopeContext(c)
	payload := map[string]any{
		"email":       strings.ToLower(strings.TrimSpace(email)),
		"user_id":     userID,
		"ip":          c.ClientIP(),
		"user_agent":  c.Request.UserAgent(),
		"attempts":    count,
		"occurred_at": now.Format(time.RFC3339),
	}
	if userID > 0 && h.Store != nil {
		if tenants, err := h.Store.GetUserTenants(ctx, userID); err == nil && len(tenants) > 0 {
			for _, t := range tenants {
				p := make(map[string]any, len(payload)+1)
				for k, v := range payload {
					p[k] = v
				}
				p["tenant_id"] = t.ID
				_ = h.Approval.EmitOutboxEvent(ctx, t.ID, "auth.login_failed_anomaly.v1", p)
			}
			return
		}
	}
	_ = h.Approval.EmitOutboxEvent(ctx, 0, "auth.login_failed_anomaly.v1", payload)
}
