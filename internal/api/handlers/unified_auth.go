package handlers

import (
	"context"
	"crypto/md5" //nolint:gosec // Matches PostgreSQL md5(password_hash) password_version binding.
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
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
	AuthPolicy   *AuthPolicyHookHandler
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
		recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, 1, 0, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "APP_PASSWORD_NOT_ALLOWED"})
		authError(c, http.StatusUnauthorized, "APP_PASSWORD_NOT_ALLOWED")
		return
	}

	ipKey := "unified-ip|" + c.ClientIP()
	limiterKey := "unified|" + c.ClientIP() + "|" + email
	reservation, err := loginAttempts.BeginAttempt(limiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	defer reservation.Discard()

	ctx := c.Request.Context()
	authCtx := authScopeContext(c)

	// 1. Primary path: authenticate against public.mailboxes.
	if h.Mailbox != nil && h.Mailbox.Auth != nil {
		tenantID, mailboxID, canonical, hash, err := h.Mailbox.Auth.Lookup(ctx, email)
		if err == nil {
			var matches bool
			if strings.HasPrefix(hash, "{SHA512-CRYPT}") {
				var verifyErr error
				matches, verifyErr = domainMail.VerifyPasswordContext(ctx, password, hash)
				if verifyErr != nil {
					recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, 0, "unified_login", "auth", canonical, gin.H{"outcome": "failed", "reason": "RATE_LIMITED", "mailbox_id": mailboxID})
					authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
					return
				}
			} else {
				var available bool
				matches, available = panelPasswordMatches(c, password, hash)
				if !available {
					return
				}
				if matches {
					if upgradedHash, hErr := domainMail.HashPasswordContext(ctx, password); hErr == nil {
						hash = upgradedHash
						if h.PlatformPool != nil {
							_ = h.upgradeMailboxPasswordHash(ctx, tenantID, mailboxID, upgradedHash)
						}
					}
				}
			}
			if !matches {
				reservation.RecordFailure()
				recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, 0, "unified_login", "auth", canonical, gin.H{"outcome": "failed", "reason": "INVALID_CREDENTIALS", "mailbox_id": mailboxID})
				authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
				return
			}

			if brand, ok := c.Get(middleware.ContextBrandID); ok {
				bound, ok := h.Mailbox.Sessions.(interface {
					BrandTenantMatches(context.Context, int64, int64) bool
				})
				if !ok || !bound.BrandTenantMatches(c, tenantID, brand.(int64)) {
					reservation.RecordFailure()
					authError(c, http.StatusForbidden, "BRAND_HOST_TENANT_MISMATCH")
					return
				}
			}

			access, adminErr := h.resolveAdminForMailbox(authCtx, mailboxID, canonical)
			if adminErr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
			if !h.evaluateBeforeLoginPolicy(ctx, c, tenantID, mailboxID, canonical, access) {
				return
			}

			mfaState, mfaErr := h.lookupMailboxMFAState(ctx, tenantID, mailboxID)
			if mfaErr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}

			var adminUser store.GetUserByIDRow
			if access != nil {
				if h.Auth == nil || h.Auth.Store == nil {
					authError(c, http.StatusServiceUnavailable, "DB_ERROR")
					return
				}
				var userErr error
				adminUser, userErr = h.Auth.Store.GetUserByID(authCtx, access.UserID)
				if userErr != nil {
					authError(c, http.StatusServiceUnavailable, "DB_ERROR")
					return
				}
			}

			mailboxMFARequired := mfaState.MfaEnabled
			adminMFARequired := access != nil && adminUser.MfaEnabled
			mfaVerified := false
			if mailboxMFARequired || adminMFARequired {
				code := strings.TrimSpace(req.TOTPCode)
				if code == "" {
					var uid int64
					var credVer int64
					if access != nil {
						uid = adminUser.ID
						credVer = adminUser.CredentialVersion
					}
					mfaToken, tokErr := pendingMFATokens.issueUnifiedForRequest(c, pendingMFALogin{
						UserID:              uid,
						CredentialVersion:   credVer,
						MailboxID:           mailboxID,
						TenantID:            tenantID,
						CanonicalAddress:    canonical,
						MailboxPasswordHash: hash,
						LimiterKey:          "unified|" + c.ClientIP() + "|" + canonical,
					})
					if tokErr != nil {
						recordPlatformAudit(authCtx, h.PlatformPool, c, tenantID, uid, "unified_login", "auth", canonical, gin.H{"outcome": "failed", "reason": "AUTH_RATE_LIMITED", "mailbox_id": mailboxID})
						authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
						return
					}
					displayName := h.lookupMailboxDisplayName(authCtx, mailboxID)
					mailboxObj := gin.H{
						"id":           mailboxID,
						"address":      canonical,
						"display_name": displayName,
						"mfa_enabled":  mailboxMFARequired || adminMFARequired,
					}
					if access == nil {
						c.JSON(http.StatusOK, gin.H{
							"address":                 canonical,
							"user":                    gin.H{"id": mailboxID, "email": canonical, "display_name": displayName, "locale": "zh-CN"},
							"mailbox":                 mailboxObj,
							"is_admin":                false,
							"console_allowed":         false,
							"mfa_required":            true,
							"mfa_challenge_required":  true,
							"mfa_token":               mfaToken,
							"push_approval_available": false,
							"mfa_setup_required":      false,
							"needs_mailbox_binding":   false,
						})
						return
					}
					middleware.ClearAdminSessionCookie(c)
					pushApproval := h.Auth != nil && h.Auth.pushApprovalAvailable(authCtx, adminUser.ID)
					c.JSON(http.StatusOK, gin.H{
						"address": canonical,
						"user": gin.H{
							"id":           adminUser.ID,
							"email":        canonical,
							"display_name": adminUser.DisplayName.String,
							"locale":       adminUser.Locale,
						},
						"mailbox":                 mailboxObj,
						"is_admin":                true,
						"admin":                   access,
						"needs_mailbox_binding":   false,
						"console_allowed":         false,
						"mfa_required":            true,
						"mfa_challenge_required":  true,
						"mfa_token":               mfaToken,
						"push_approval_available": pushApproval,
						"mfa_setup_required":      false,
					})
					return
				}

				// Single TOTP secret per account: prefer mailboxes.mfa_secret when mailbox MFA is enabled,
				// falling back to users.mfa_secret if only users has it.
				var secret string
				var secOK bool
				switch {
				case mailboxMFARequired && mfaState.MfaSecret.Valid && mfaState.MfaSecret.String != "":
					secret, secOK = h.decryptMFASecret(c, mfaState.MfaSecret, h.Mailbox.Secrets)
				case adminMFARequired && adminUser.MfaSecret.Valid && adminUser.MfaSecret.String != "":
					var authSecrets SecretsBox
					if h.Auth != nil {
						authSecrets = h.Auth.Secrets
					}
					secret, secOK = h.decryptMFASecret(c, adminUser.MfaSecret, authSecrets)
				default:
					secOK = true
				}
				if !secOK {
					return
				}
				if !validateTOTP(code, secret) {
					reservation.RecordFailure()
					var uid int64
					if access != nil {
						uid = adminUser.ID
					}
					recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, uid, "unified_login", "auth", canonical, gin.H{"outcome": "failed", "reason": "MFA_INVALID_CODE", "mailbox_id": mailboxID})
					authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
					return
				}
				mfaVerified = true
			}

			reservation.CompleteSuccess()
			h.revokeInboundSessions(authCtx, c)
			mboxToken, csrfToken, issued := h.issueWorkspaceSession(c, tenantID, mailboxID, canonical, hash, password)
			if !issued {
				return
			}

			if access == nil {
				middleware.ClearAdminSessionCookie(c)
				clearSieveCookie(c)
				displayName := h.lookupMailboxDisplayName(authCtx, mailboxID)
				recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, 0, "unified_login", "auth", canonical, gin.H{"outcome": "succeeded", "is_admin": false, "mailbox_id": mailboxID})
				c.JSON(http.StatusOK, gin.H{
					"token":                  mboxToken,
					"mailbox_token":          mboxToken,
					"csrf_token":             csrfToken,
					"address":                canonical,
					"user":                   gin.H{"id": mailboxID, "email": canonical, "display_name": displayName, "locale": "zh-CN"},
					"mailbox":                gin.H{"id": mailboxID, "address": canonical, "display_name": displayName, "mfa_enabled": mailboxMFARequired},
					"is_admin":               false,
					"console_allowed":        false,
					"mfa_challenge_required": false,
					"mfa_setup_required":     false,
					"needs_mailbox_binding":  false,
				})
				return
			}

			h.completeAdminEvaluation(authCtx, c, access, req.TOTPCode, mboxToken, csrfToken, canonical, false, mfaVerified, gin.H{
				"id":           mailboxID,
				"address":      canonical,
				"display_name": h.lookupMailboxDisplayName(authCtx, mailboxID),
				"mfa_enabled":  mailboxMFARequired || adminMFARequired,
			})
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}

	// 2. Fallback path: legacy unmigrated admin in public.users without a mailbox.
	if h.Auth == nil || h.Auth.Store == nil {
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, 0, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "INVALID_CREDENTIALS"})
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	user, err := h.Auth.Store.GetUserByEmail(authCtx, email)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		_, _ = panelPasswordMatches(c, password, dummyPasswordHash)
		reservation.RecordFailure()
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, 0, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "INVALID_CREDENTIALS"})
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if user.Status != "active" {
		reservation.RecordFailure()
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "INVALID_CREDENTIALS"})
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	matches, available := panelPasswordMatches(c, password, user.PasswordHash)
	if !available {
		return
	}
	if !matches {
		reservation.RecordFailure()
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "INVALID_CREDENTIALS"})
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}

	adminStore := h.effectiveAdminStore()
	if adminStore == nil {
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "ADMIN_ACCESS_REQUIRED"})
		authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
		return
	}
	access, loadErr := adminStore.LoadAdminAccess(authCtx, user.ID)
	if loadErr != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if access == nil {
		recordPlatformAudit(ctx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", email, gin.H{"outcome": "failed", "reason": "ADMIN_ACCESS_REQUIRED"})
		authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
		return
	}
	if !h.evaluateBeforeLoginPolicy(ctx, c, 1, 0, user.Email, access) {
		return
	}

	h.revokeInboundSessions(authCtx, c)
	middleware.ClearMailboxSessionCookie(c)
	clearSieveCookie(c)
	reservation.CompleteSuccess()
	h.completeAdminEvaluation(authCtx, c, access, req.TOTPCode, "", "", user.Email, true, false, nil)
}

type mailboxMFAStateProvider interface {
	MailboxMFAState(context.Context, int64, int64) (store.PlatformGetMailboxMFAStateRow, error)
}

func (h *UnifiedAuthHandler) lookupMailboxMFAState(ctx context.Context, tenantID, mailboxID int64) (store.PlatformGetMailboxMFAStateRow, error) {
	if h == nil || h.Mailbox == nil {
		return store.PlatformGetMailboxMFAStateRow{}, nil
	}
	if provider, ok := h.Mailbox.Auth.(mailboxMFAStateProvider); ok {
		return provider.MailboxMFAState(ctx, tenantID, mailboxID)
	}
	if h.Mailbox.Pool != nil && mailboxID > 0 {
		return h.Mailbox.mailboxMFAState(ctx, tenantID, mailboxID)
	}
	return store.PlatformGetMailboxMFAStateRow{}, nil
}

func (h *UnifiedAuthHandler) decryptMFASecret(c *gin.Context, mfaSecret pgtype.Text, fallbackBox SecretsBox) (string, bool) {
	if !mfaSecret.Valid {
		return "", true
	}
	secret := mfaSecret.String
	secretsBox := h.Secrets
	if secretsBox == nil {
		secretsBox = fallbackBox
	}
	if secretsBox != nil {
		decrypted, decErr := secretsBox.DecryptString(mfaSecret.String)
		if decErr != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return "", false
		}
		secret = decrypted
	}
	return secret, true
}

func (h *UnifiedAuthHandler) evaluateBeforeLoginPolicy(
	ctx context.Context,
	c *gin.Context,
	tenantID, mailboxID int64,
	email string,
	access *middleware.AdminAccess,
) bool {
	if h == nil || h.AuthPolicy == nil {
		return true
	}
	// Super-Admin Anti-Lockout Redline (D-E06): never block super_admin accounts.
	if access != nil && access.IsSuperAdmin {
		return true
	}
	verdict := h.AuthPolicy.EvaluateBeforeLogin(ctx, AuthBeforeLoginInput{
		Login:       email,
		SourceIP:    c.ClientIP(),
		Service:     "workspace",
		Protocol:    "http",
		BypassToken: c.GetHeader("X-Urmail-Admin-Bypass"),
	})
	switch verdict.Action {
	case "deny":
		detail := gin.H{"outcome": "failed", "reason": "AUTH_POLICY_DENIED"}
		if mailboxID > 0 {
			detail["mailbox_id"] = mailboxID
		}
		recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, 0, "unified_login", "auth", email, detail)
		authError(c, http.StatusForbidden, "AUTH_POLICY_DENIED")
		return false
	case "require_challenge":
		detail := gin.H{"outcome": "failed", "reason": "AUTH_CHALLENGE_REQUIRED"}
		if mailboxID > 0 {
			detail["mailbox_id"] = mailboxID
		}
		recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, 0, "unified_login", "auth", email, detail)
		authError(c, http.StatusForbidden, "AUTH_CHALLENGE_REQUIRED")
		return false
	default:
		return true
	}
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
			access, err := adminStore.LoadAdminAccess(ctx, user.ID)
			if err != nil || access == nil {
				return access, err
			}
			if access.MailboxID == 0 && mailboxID > 0 && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
				_, _ = h.PlatformPool.Exec(ctx,
					`UPDATE identity.admin_profiles SET mailbox_id = $2, updated_at = now() WHERE user_id = $1 AND mailbox_id IS NULL`,
					user.ID, mailboxID,
				)
				access.MailboxID = mailboxID
			}
			return access, nil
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
	if secretsBox != nil && canSeal && password != "" {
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
	if h.Mailbox.Vault != nil && password != "" {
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
	csrfToken, _ := c.Cookie(middleware.CSRFCookieName)
	if strings.TrimSpace(csrfToken) == "" {
		csrfToken, _ = randomHexToken()
		if csrfToken != "" {
			middleware.SetCSRFCookie(c, csrfToken, maxAge)
		}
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
	mfaAlreadyVerified bool,
	mailboxObj gin.H,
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
		"address": address,
		"user": gin.H{
			"id":           user.ID,
			"email":        address,
			"display_name": user.DisplayName.String,
			"locale":       user.Locale,
		},
		"mailbox":                mailboxObj,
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

	if user.MfaEnabled || mfaAlreadyVerified {
		if !mfaAlreadyVerified {
			code := strings.TrimSpace(totpCode)
			if code == "" {
				middleware.ClearAdminSessionCookie(c)
				limiterKey := "unified|" + c.ClientIP() + "|" + strings.ToLower(user.Email)
				mfaToken, mfaErr := pendingMFATokens.issueForRequest(c, user.ID, limiterKey, user.CredentialVersion)
				if mfaErr != nil {
					recordPlatformAudit(authCtx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", address, gin.H{"outcome": "failed", "reason": "AUTH_RATE_LIMITED"})
					authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
					return
				}
				resp["mfa_required"] = true
				resp["mfa_challenge_required"] = true
				resp["mfa_token"] = mfaToken
				resp["push_approval_available"] = h.Auth != nil && h.Auth.pushApprovalAvailable(authCtx, user.ID)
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
				recordPlatformAudit(authCtx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", address, gin.H{"outcome": "failed", "reason": "MFA_INVALID_CODE"})
				authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
				return
			}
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
		recordPlatformAudit(authCtx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", address, gin.H{"outcome": "succeeded", "is_admin": true, "console_allowed": true, "mfa_verified": true})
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
	recordPlatformAudit(authCtx, h.PlatformPool, c, 1, user.ID, "unified_login", "auth", address, gin.H{"outcome": "succeeded", "is_admin": true, "mfa_setup_required": true})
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

func (h *UnifiedAuthHandler) revokeInboundSessions(authCtx context.Context, c *gin.Context) {
	if c == nil {
		return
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
	if adminToken, ok := middleware.ReadAdminSessionCookie(c); ok && adminToken != "" {
		if h.Auth != nil && h.Auth.Store != nil {
			_ = h.Auth.Store.DeleteSession(authCtx, middleware.HashSessionToken(adminToken))
		}
	}
}

func (h *UnifiedAuthHandler) lookupMailboxDisplayName(ctx context.Context, mailboxID int64) string {
	if h == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil || mailboxID <= 0 {
		return ""
	}
	var displayName string
	_ = h.PlatformPool.QueryRow(ctx, `SELECT COALESCE(display_name, '') FROM public.mailboxes WHERE id = $1`, mailboxID).Scan(&displayName)
	return displayName
}

func clearSieveCookie(c *gin.Context) {
	if c == nil {
		return
	}
	//nolint:gosec // G124: Secure tracks request TLS for local HTTP dev compatibility.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sieveCookie,
		Value:    "",
		Path:     sieveCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   middleware.IsHTTPSRequest(c),
		SameSite: http.SameSiteStrictMode,
	})
}

func recordPlatformAudit(ctx context.Context, pool *db.Pool, c *gin.Context, tenantID, actorUserID int64, action, targetType, targetID string, detailMap gin.H) {
	if pool == nil || pool.Pool == nil {
		return
	}
	auditCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	detail, _ := json.Marshal(detailMap)
	var actorIP *netip.Addr
	if c != nil {
		if ip, err := netip.ParseAddr(c.ClientIP()); err == nil {
			actorIP = &ip
		}
	}
	var tid pgtype.Int8
	if tenantID > 0 {
		tid = pgtype.Int8{Int64: tenantID, Valid: true}
	}
	var uid pgtype.Int8
	if actorUserID > 0 {
		uid = pgtype.Int8{Int64: actorUserID, Valid: true}
	}
	var tType, tID pgtype.Text
	if targetType != "" {
		tType = pgtype.Text{String: targetType, Valid: true}
	}
	if targetID != "" {
		tID = pgtype.Text{String: targetID, Valid: true}
	}
	if _, err := db.Queries(pool).CreateAuditLog(auditCtx, store.CreateAuditLogParams{
		TenantID:    tid,
		ActorUserID: uid,
		ActorIp:     actorIP,
		Action:      action,
		TargetType:  tType,
		TargetID:    tID,
		Detail:      detail,
	}); err != nil {
		middleware.RecordAuditFailure(false)
	}
}

func (h *UnifiedAuthHandler) upgradeMailboxPasswordHash(ctx context.Context, tenantID, mailboxID int64, newHash string) error {
	if h == nil || h.PlatformPool == nil || mailboxID <= 0 || !strings.HasPrefix(newHash, "{SHA512-CRYPT}") {
		return nil
	}
	if tenantID <= 0 {
		tenantID = 1
	}
	tx, err := h.PlatformPool.TenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`UPDATE public.mailboxes SET password_hash = $1, updated_at = now() WHERE id = $2 AND tenant_id = $3`,
		newHash, mailboxID, tenantID,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type bindMailboxRequest struct {
	MailboxID int64 `json:"mailbox_id"`
}

// BindMailbox binds an existing mailbox or creates an active mailbox on the
// primary domain for the authenticated admin, syncs MFA, and issues a
// companion workspace session cookie.
func (h *UnifiedAuthHandler) BindMailbox(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := middleware.GetUserID(c)
	if !ok || userID <= 0 {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	if h.Auth == nil || h.Auth.Store == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	authCtx := authScopeContext(c)
	user, err := h.Auth.Store.GetUserByID(authCtx, userID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "USER_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if adminStore := h.effectiveAdminStore(); adminStore != nil {
		access, loadErr := adminStore.LoadAdminAccess(authCtx, userID)
		if loadErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if access == nil {
			authError(c, http.StatusForbidden, "ADMIN_ACCESS_REQUIRED")
			return
		}
	}

	var req bindMailboxRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}

	ctx := c.Request.Context()
	tx, err := h.PlatformPool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		mailboxID        int64
		tenantID         int64
		canonicalAddress string
		displayName      string
		mboxHash         string
	)
	if req.MailboxID > 0 {
		qErr := tx.QueryRow(ctx,
			`SELECT id, tenant_id, address, COALESCE(display_name, ''), password_hash
			 FROM public.mailboxes
			 WHERE id = $1 AND status = 'active'`,
			req.MailboxID,
		).Scan(&mailboxID, &tenantID, &canonicalAddress, &displayName, &mboxHash)
		if errors.Is(qErr, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "NOT_FOUND")
			return
		}
		if qErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		var otherUserID int64
		if boundErr := tx.QueryRow(ctx,
			`SELECT user_id FROM identity.admin_profiles WHERE mailbox_id = $1 AND user_id <> $2 LIMIT 1`,
			mailboxID, userID,
		).Scan(&otherUserID); boundErr == nil {
			authError(c, http.StatusConflict, "MAILBOX_ALREADY_BOUND")
			return
		} else if !errors.Is(boundErr, pgx.ErrNoRows) {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	} else {
		qErr := tx.QueryRow(ctx,
			`SELECT id, tenant_id, address, COALESCE(display_name, ''), password_hash
			 FROM public.mailboxes
			 WHERE lower(address) = lower($1) AND status = 'active'
			 ORDER BY id ASC LIMIT 1`,
			user.Email,
		).Scan(&mailboxID, &tenantID, &canonicalAddress, &displayName, &mboxHash)
		if errors.Is(qErr, pgx.ErrNoRows) {
			localPart, domainFQDN, hasAt := strings.Cut(strings.ToLower(strings.TrimSpace(user.Email)), "@")
			if !hasAt || localPart == "" {
				localPart = "admin"
			}
			var domainID int64
			var domErr error
			if domainFQDN != "" {
				domErr = tx.QueryRow(ctx,
					`SELECT id, tenant_id, fqdn FROM public.domains WHERE lower(fqdn) = lower($1) AND status = 'active' ORDER BY id ASC LIMIT 1`,
					domainFQDN,
				).Scan(&domainID, &tenantID, &domainFQDN)
			}
			if domainID == 0 {
				domErr = tx.QueryRow(ctx,
					`SELECT id, tenant_id, fqdn FROM public.domains WHERE status = 'active' ORDER BY id ASC LIMIT 1`,
				).Scan(&domainID, &tenantID, &domainFQDN)
			}
			if errors.Is(domErr, pgx.ErrNoRows) {
				authError(c, http.StatusBadRequest, "NO_ACTIVE_DOMAIN")
				return
			}
			if domErr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
			if tenantID <= 0 {
				tenantID = 1
			}
			candidateAddr := localPart + "@" + strings.ToLower(domainFQDN)
			candErr := tx.QueryRow(ctx,
				`SELECT id, tenant_id, address, COALESCE(display_name, ''), password_hash
				 FROM public.mailboxes
				 WHERE lower(address) = lower($1) AND status = 'active'
				 ORDER BY id ASC LIMIT 1`,
				candidateAddr,
			).Scan(&mailboxID, &tenantID, &canonicalAddress, &displayName, &mboxHash)
			if errors.Is(candErr, pgx.ErrNoRows) {
				randSecret, tokErr := randomHexToken()
				if tokErr != nil {
					authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
					return
				}
				mboxHash, err = domainMail.HashPasswordContext(ctx, randSecret)
				if err != nil {
					authError(c, http.StatusInternalServerError, "HASH_FAILED")
					return
				}
				canonicalAddress = candidateAddr
				displayName = user.DisplayName.String
				if insErr := tx.QueryRow(ctx,
					`INSERT INTO public.mailboxes (tenant_id, domain_id, local_part, address, display_name, password_hash, quota_bytes, status, user_id, mfa_enabled, mfa_secret)
					 VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, 0, 'active', $7, $8, $9)
					 RETURNING id`,
					tenantID, domainID, localPart, canonicalAddress, displayName, mboxHash, userID, user.MfaEnabled, user.MfaSecret,
				).Scan(&mailboxID); insErr != nil {
					authError(c, http.StatusServiceUnavailable, "DB_ERROR")
					return
				}
			} else if candErr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
		} else if qErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}

	var recoveryCodesJSON []byte
	if rcErr := tx.QueryRow(ctx,
		`SELECT COALESCE(jsonb_agg(code_hash), '[]'::jsonb) FROM public.mfa_recovery_codes WHERE user_id = $1 AND used_at IS NULL`,
		userID,
	).Scan(&recoveryCodesJSON); rcErr != nil || len(recoveryCodesJSON) == 0 {
		recoveryCodesJSON = []byte("[]")
	}

	if _, err := tx.Exec(ctx,
		`UPDATE identity.admin_profiles SET mailbox_id = $2, updated_at = now() WHERE user_id = $1`,
		userID, mailboxID,
	); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if _, err := tx.Exec(ctx,
		`UPDATE public.mailboxes
		 SET user_id = COALESCE(user_id, $2),
		     mfa_enabled = $3,
		     mfa_secret = $4,
		     mfa_recovery_codes = $5::jsonb,
		     updated_at = now()
		 WHERE id = $1`,
		mailboxID, userID, user.MfaEnabled, user.MfaSecret, recoveryCodesJSON,
	); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	mboxToken, csrfToken, issued := h.issueWorkspaceSession(c, tenantID, mailboxID, canonicalAddress, mboxHash, "")
	if !issued {
		return
	}
	recordPlatformAudit(ctx, h.PlatformPool, c, tenantID, userID, "bind_mailbox", "mailbox", canonicalAddress, gin.H{"outcome": "succeeded", "mailbox_id": mailboxID})
	c.JSON(http.StatusOK, gin.H{
		"status":        "ok",
		"mailbox_token": mboxToken,
		"csrf_token":    csrfToken,
		"mailbox": gin.H{
			"id":           mailboxID,
			"address":      canonicalAddress,
			"display_name": displayName,
			"mfa_enabled":  user.MfaEnabled,
		},
		"needs_mailbox_binding": false,
	})
}
