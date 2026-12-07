package handlers

import (
	"context"
	"crypto/md5" //nolint:gosec // Matches PostgreSQL md5(password_hash) password_version binding.
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// UnifiedAuthHandler serves the unified mailbox-first login endpoint
// (POST /api/v1/auth/unified-login) for workspace and console access.
type UnifiedAuthHandler struct {
	PlatformPool *db.Pool
	Auth         *AuthHandler
	Mailbox      *MailboxNativeHandler
	AdminStore   middleware.AdminAccessStore
	Secrets      SecretsBox
	Issuer       string
}

// RegisterRoutes mounts the unified authentication endpoints onto r.
func (h *UnifiedAuthHandler) RegisterRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.POST("/auth/unified-login", h.UnifiedLogin)
}

type unifiedLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

// UnifiedLogin authenticates a mailbox (or legacy unmigrated admin user),
// issues a workspace mailbox session when a mailbox exists, and evaluates
// administrator RBAC + MFA status for console access.
func (h *UnifiedAuthHandler) UnifiedLogin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var req unifiedLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	password := req.Password
	if email == "" || len(email) > 320 || password == "" || len(password) > 4096 || !utf8.ValidString(password) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	// Reject IMAP/SMTP app-specific passwords on the web control plane.
	if strings.HasPrefix(password, "urma_") {
		authError(c, http.StatusUnauthorized, "APP_PASSWORD_NOT_ALLOWED")
		return
	}

	ctx := c.Request.Context()
	authCtx := authScopeContext(c)

	// 1. Primary path: authenticate against public.mailboxes.
	if h.Mailbox != nil && h.Mailbox.Auth != nil {
		tenantID, mailboxID, canonical, hash, err := h.Mailbox.Auth.Lookup(ctx, email)
		if err == nil {
			matches, verifyErr := domainMail.VerifyPasswordContext(ctx, password, hash)
			if verifyErr != nil {
				authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
				return
			}
			if !matches {
				authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
				return
			}
			mboxToken, csrfToken, issued := h.issueWorkspaceSession(c, tenantID, mailboxID, canonical, hash, password)
			if !issued {
				return
			}

			access, adminErr := h.resolveAdminForMailbox(authCtx, mailboxID, canonical)
			if adminErr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
			if access == nil {
				c.JSON(http.StatusOK, gin.H{
					"token":                  mboxToken,
					"mailbox_token":          mboxToken,
					"csrf_token":             csrfToken,
					"address":                canonical,
					"is_admin":               false,
					"console_allowed":        false,
					"mfa_challenge_required": false,
					"mfa_setup_required":     false,
					"needs_mailbox_binding":  false,
				})
				return
			}

			h.completeAdminEvaluation(authCtx, c, access, req.TOTPCode, mboxToken, csrfToken, canonical, false)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}

	// 2. Fallback path: legacy unmigrated admin in public.users without a mailbox.
	if h.Auth == nil || h.Auth.Store == nil {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	user, err := h.Auth.Store.GetUserByEmail(authCtx, email)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		_, _ = panelPasswordMatches(c, password, dummyPasswordHash)
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if user.Status != "active" {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	matches, available := panelPasswordMatches(c, password, user.PasswordHash)
	if !available {
		return
	}
	if !matches {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}

	adminStore := h.effectiveAdminStore()
	if adminStore == nil {
		authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
		return
	}
	access, loadErr := adminStore.LoadAdminAccess(authCtx, user.ID)
	if loadErr != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if access == nil {
		authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
		return
	}

	h.completeAdminEvaluation(authCtx, c, access, req.TOTPCode, "", "", user.Email, true)
}

func (h *UnifiedAuthHandler) effectiveAdminStore() middleware.AdminAccessStore {
	if h.AdminStore != nil {
		return h.AdminStore
	}
	if h.Auth != nil && h.Auth.AdminStore != nil {
		return h.Auth.AdminStore
	}
	return nil
}

func (h *UnifiedAuthHandler) resolveAdminForMailbox(ctx context.Context, mailboxID int64, email string) (*middleware.AdminAccess, error) {
	adminStore := h.effectiveAdminStore()
	if adminStore == nil {
		return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
	}
	if mailboxID > 0 {
		access, err := adminStore.LoadAdminAccessByMailboxID(ctx, mailboxID)
		if err != nil {
			return nil, err
		}
		if access != nil {
			return access, nil
		}
	}
	if h.Auth != nil && h.Auth.Store != nil {
		user, err := h.Auth.Store.GetUserByEmail(ctx, email)
		if err == nil && user.Status == "active" {
			return adminStore.LoadAdminAccess(ctx, user.ID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
}

func (h *UnifiedAuthHandler) issueWorkspaceSession(c *gin.Context, tenantID, mailboxID int64, canonical, hash, password string) (string, string, bool) {
	if h.Mailbox == nil || h.Mailbox.Sessions == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return "", "", false
	}
	token, tokenHash, err := mailboxprincipal.NewToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return "", "", false
	}

	var imapSecret string
	sealedStore, canSeal := h.Mailbox.Sessions.(MailboxNativeSealedSessions)
	secretsBox := h.Secrets
	if secretsBox == nil {
		secretsBox = h.Mailbox.Secrets
	}
	if secretsBox != nil && canSeal {
		pwSum := md5.Sum([]byte(hash)) //nolint:gosec // Matches PostgreSQL md5(password_hash) password_version binding.
		env := sealedSessionCredential{
			TokenHash:       tokenHash,
			TenantID:        tenantID,
			MailboxID:       mailboxID,
			PasswordVersion: fmt.Sprintf("%x", pwSum),
			Password:        password,
		}
		if rawEnv, marshalErr := json.Marshal(env); marshalErr == nil { //nolint:gosec // G117: env is immediately AEAD-sealed via SecretsBox before storage.
			if sealed, encErr := secretsBox.EncryptString(string(rawEnv)); encErr == nil {
				imapSecret = sealed
			}
		}
	}

	var session webmail.Session
	if canSeal {
		session, err = sealedStore.CreateWithSecret(c.Request.Context(), tokenHash, canonical, hash, false, imapSecret)
	} else {
		session, err = h.Mailbox.Sessions.Create(c.Request.Context(), tokenHash, canonical, hash, false)
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return "", "", false
	}
	if session.TenantID == 0 {
		session.TenantID = tenantID
	}
	if session.MailboxID == 0 {
		session.MailboxID = mailboxID
	}
	if session.Address == "" {
		session.Address = canonical
	}
	if h.Mailbox.Vault != nil {
		if bounded, ok := h.Mailbox.Vault.(webmail.SessionVault); ok {
			if bounded.PutSession(session, password) != nil {
				_ = h.Mailbox.Sessions.Revoke(c.Request.Context(), tokenHash)
				authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
				return "", "", false
			}
		} else {
			h.Mailbox.Vault.Put(tokenHash, password)
		}
	}
	maxAge := int(time.Until(session.ExpiresAt).Seconds())
	if maxAge <= 0 {
		maxAge = 30 * 60
	}
	middleware.SetMailboxSessionCookie(c, token, maxAge)
	csrfToken, _ := randomHexToken()
	if csrfToken != "" {
		middleware.SetCSRFCookie(c, csrfToken, maxAge)
	}
	return token, csrfToken, true
}

func (h *UnifiedAuthHandler) completeAdminEvaluation(
	authCtx context.Context,
	c *gin.Context,
	access *middleware.AdminAccess,
	totpCode string,
	mboxToken string,
	csrfToken string,
	address string,
	needsMailboxBinding bool,
) {
	if h.Auth == nil || h.Auth.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	user, err := h.Auth.Store.GetUserByID(authCtx, access.UserID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	resp := gin.H{
		"address":                address,
		"is_admin":               true,
		"admin":                  access,
		"needs_mailbox_binding":  needsMailboxBinding,
		"console_allowed":        false,
		"mfa_challenge_required": false,
		"mfa_setup_required":     false,
	}
	if mboxToken != "" {
		resp["token"] = mboxToken
		resp["mailbox_token"] = mboxToken
	}
	if csrfToken != "" {
		resp["csrf_token"] = csrfToken
	}

	if user.MfaEnabled {
		code := strings.TrimSpace(totpCode)
		if code == "" {
			limiterKey := "unified|" + c.ClientIP() + "|" + strings.ToLower(user.Email)
			mfaToken, mfaErr := pendingMFATokens.issueForRequest(c, user.ID, limiterKey, user.CredentialVersion)
			if mfaErr != nil {
				authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
				return
			}
			resp["mfa_challenge_required"] = true
			resp["mfa_token"] = mfaToken
			c.JSON(http.StatusOK, resp)
			return
		}

		secret := user.MfaSecret.String
		secretsBox := h.Secrets
		if secretsBox == nil && h.Auth != nil {
			secretsBox = h.Auth.Secrets
		}
		if secretsBox != nil && user.MfaSecret.Valid {
			decrypted, decErr := secretsBox.DecryptString(user.MfaSecret.String)
			if decErr != nil {
				authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
				return
			}
			secret = decrypted
		}
		if !validateTOTP(code, secret) {
			authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
			return
		}

		adminToken, adminCSRF, ok := h.issueAdminSession(authCtx, c, user, true)
		if !ok {
			return
		}
		resp["console_allowed"] = true
		resp["admin_token"] = adminToken
		if mboxToken == "" {
			resp["token"] = adminToken
			resp["csrf_token"] = adminCSRF
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	// Admin has not yet enrolled MFA: issue unverified admin session (allowed only
	// on /auth/me, /auth/mfa/*, /auth/logout, /auth/step-up by RequireConsoleMFA).
	adminToken, adminCSRF, ok := h.issueAdminSession(authCtx, c, user, false)
	if !ok {
		return
	}
	resp["mfa_setup_required"] = true
	resp["admin_token"] = adminToken
	if mboxToken == "" {
		resp["token"] = adminToken
		resp["csrf_token"] = adminCSRF
	}
	c.JSON(http.StatusOK, resp)
}

func (h *UnifiedAuthHandler) issueAdminSession(authCtx context.Context, c *gin.Context, user store.GetUserByIDRow, mfaVerified bool) (string, string, bool) {
	token, err := randomHexToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return "", "", false
	}
	csrfToken, err := randomHexToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return "", "", false
	}

	var defaultTenantID pgtype.Int8
	if adminStore := h.effectiveAdminStore(); adminStore != nil {
		if tid, tErr := adminStore.PrimaryTenantID(authCtx); tErr == nil && tid > 0 {
			defaultTenantID = pgtype.Int8{Int64: tid, Valid: true}
		}
	}

	session, err := h.Auth.Store.CreateSession(isolation.WithScope(authCtx, isolation.ScopeContext{Scope: isolation.ScopePlatform}), store.CreateSessionParams{
		ID:              middleware.HashSessionToken(token),
		OriginHost:      middleware.OriginHost(c.Request.Host),
		UserID:          user.ID,
		ExpectedHash:    user.PasswordHash,
		ExpectedVersion: user.CredentialVersion,
		TenantID:        defaultTenantID,
		CsrfToken:       csrfToken,
		UserAgent:       pgtype.Text{String: c.Request.UserAgent(), Valid: true},
		ExpiresAt:       timeutil.Micro(time.Now().Add(7 * 24 * time.Hour)),
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return "", "", false
	}
	if mfaVerified {
		if err := h.Auth.Store.MarkSessionMFAVerified(authCtx, session.ID); err != nil {
			_ = h.Auth.Store.DeleteSession(authCtx, session.ID)
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return "", "", false
		}
	}

	maxAge := int((session.ExpiresAt - timeutil.NowMicro()) / 1_000_000)
	if maxAge < 0 {
		maxAge = 0
	}
	middleware.SetAdminSessionCookie(c, token, maxAge)
	middleware.SetCSRFCookie(c, session.CsrfToken, maxAge)
	return token, session.CsrfToken, true
}
