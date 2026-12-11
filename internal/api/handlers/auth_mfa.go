package handlers

// MFA (TOTP) second factor, design section 18 M4.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/services/integration/approval"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	// mfaIssuer is the fallback issuer shown in authenticator apps.
	mfaIssuer = "urMail"
	// mfaTokenTTL bounds how long a first-factor-approved login may wait
	// for its second factor.
	mfaTokenTTL = 5 * time.Minute
	// mfaMaxVerifyAttempts invalidates the pending token after repeated
	// wrong codes, bounding online guessing even under the shared limiter.
	mfaMaxVerifyAttempts = 3
	// mfaRecoveryCodeCount is how many one-time recovery codes are issued
	// when MFA is enabled.
	mfaRecoveryCodeCount = 10
	// mfaPushMaxCount caps push MFA initiations per pending mfa_token.
	mfaPushMaxCount = 3
	// mfaPushMinInterval enforces a minimum cooldown between push MFA requests.
	mfaPushMinInterval = 15 * time.Second
)

var stepUpAttempts = newLoginLimiter()
var stepUpPushAttempts = newLoginLimiter()

func stepUpKey(userID int64) string {
	return "stepup|" + strconv.FormatInt(userID, 10)
}

// pendingMFALogin is a first-factor-authenticated login awaiting its second
// factor.
type pendingMFALogin struct {
	OriginHost          string
	BrandID             int64
	OriginBound         bool
	CredentialVersion   int64
	UserID              int64
	MailboxID           int64
	TenantID            int64
	CanonicalAddress    string
	MailboxPasswordHash string
	LimiterKey          string
	ExpiresAt           time.Time
	Attempts            int
	PushCount           int
	LastPushAt          time.Time
}

// mfaTokenStore holds pending MFA logins in memory, keyed by a one-time
// random token. SECURITY LIMITATION: this is per-process state, so it only
// works while urmaild runs as a single instance; a multi-instance deployment
// must move it to PostgreSQL or Redis.
type mfaTokenStore struct {
	mu         sync.Mutex
	entries    map[string]pendingMFALogin
	now        func() time.Time
	maxEntries int
	maxPerUser int
}

var pendingMFATokens = newMFATokenStore()

var mfaCapacityRejections = promauto.NewCounter(prometheus.CounterOpts{
	Name: "urmail_auth_mfa_capacity_rejections_total",
	Help: "Pending MFA challenges rejected because a process or per-user capacity limit was reached.",
})

func newMFATokenStore() *mfaTokenStore {
	return &mfaTokenStore{entries: make(map[string]pendingMFALogin), now: time.Now, maxEntries: 10000, maxPerUser: 3}
}

// issue registers a pending second-factor login and returns its token.
func (s *mfaTokenStore) issue(userID int64, limiterKey string, versions ...int64) (string, error) {
	version := int64(0)
	if len(versions) > 0 {
		version = versions[0]
	}
	return s.issueAtOrigin(userID, limiterKey, version, "", 0, false)
}

// issueForRequest binds both MFA legs to the same actual HTTP host and brand.
func (s *mfaTokenStore) issueForRequest(c *gin.Context, userID int64, limiterKey string, version int64) (string, error) {
	return s.issueUnifiedForRequest(c, pendingMFALogin{
		UserID:            userID,
		LimiterKey:        limiterKey,
		CredentialVersion: version,
	})
}

// issueUnifiedForRequest binds a pending admin and/or mailbox MFA challenge to the current host and brand.
func (s *mfaTokenStore) issueUnifiedForRequest(c *gin.Context, p pendingMFALogin) (string, error) {
	brand, _ := c.Get(middleware.ContextBrandID)
	brandID, _ := brand.(int64)
	p.OriginHost = middleware.OriginHost(c.Request.Host)
	p.BrandID = brandID
	p.OriginBound = true
	return s.issuePending(p)
}

func (s *mfaTokenStore) issueAtOrigin(userID int64, limiterKey string, version int64, origin string, brandID int64, bound bool) (string, error) {
	return s.issuePending(pendingMFALogin{
		OriginHost:        origin,
		BrandID:           brandID,
		OriginBound:       bound,
		CredentialVersion: version,
		UserID:            userID,
		LimiterKey:        limiterKey,
	})
}

func (s *mfaTokenStore) issuePending(p pendingMFALogin) (string, error) {
	token, err := randomHexToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	count := 0
	for _, entry := range s.entries {
		if p.UserID > 0 {
			if entry.UserID == p.UserID {
				count++
			}
		} else if p.MailboxID > 0 && entry.UserID == 0 && entry.MailboxID == p.MailboxID {
			count++
		}
	}
	if len(s.entries) >= s.maxEntries || count >= s.maxPerUser {
		mfaCapacityRejections.Inc()
		return "", errors.New("MFA challenge capacity exhausted")
	}
	p.Attempts = 0
	p.PushCount = 0
	p.LastPushAt = time.Time{}
	p.ExpiresAt = s.now().Add(mfaTokenTTL)
	s.entries[token] = p
	return token, nil
}

// check validates the token and records a failed verification attempt. After
// mfaMaxVerifyAttempts wrong codes the token is invalidated. The token is
// not consumed: take does that once the second factor is proven.
func (s *mfaTokenStore) check(token string) (pendingMFALogin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.entries[token]
	if !ok || !s.now().Before(p.ExpiresAt) {
		delete(s.entries, token)
		return pendingMFALogin{}, false
	}
	if p.Attempts >= mfaMaxVerifyAttempts {
		return pendingMFALogin{}, false
	}
	p.Attempts++
	s.entries[token] = p
	return p, true
}

// peek validates the token without consuming an attempt or invalidating it.
func (s *mfaTokenStore) peek(token string) (pendingMFALogin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.entries[token]
	if !ok || !s.now().Before(p.ExpiresAt) || p.Attempts >= mfaMaxVerifyAttempts {
		return pendingMFALogin{}, false
	}
	return p, true
}

// allowPush enforces per-token push initiation count and frequency caps.
func (s *mfaTokenStore) allowPush(token string, maxCount int, minInterval time.Duration) (ok bool, rateLimited bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, exists := s.entries[token]
	now := s.now()
	if !exists || !now.Before(p.ExpiresAt) || p.Attempts >= mfaMaxVerifyAttempts {
		return false, false
	}
	if maxCount > 0 && p.PushCount >= maxCount {
		return false, true
	}
	if minInterval > 0 && !p.LastPushAt.IsZero() && now.Before(p.LastPushAt.Add(minInterval)) {
		return false, true
	}
	p.PushCount++
	p.LastPushAt = now
	s.entries[token] = p
	return true, false
}

// take atomically consumes the token. Every token grants at most one session.
func (s *mfaTokenStore) take(token string) (pendingMFALogin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.entries[token]
	delete(s.entries, token)
	if !ok || !s.now().Before(p.ExpiresAt) {
		return pendingMFALogin{}, false
	}
	return p, true
}

// generateRecoveryCodes returns n one-time recovery codes formatted as
// xxxxxx-xxxxxx. Only their SHA-256 hashes are persisted.
func generateRecoveryCodes(n int) ([]string, error) {
	codes := make([]string, n)
	for i := range codes {
		b := make([]byte, 6)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		codes[i] = hex.EncodeToString(b[:3]) + "-" + hex.EncodeToString(b[3:])
	}
	return codes, nil
}

// hashRecoveryCode normalises and hashes a recovery code the way it is
// stored in users.mfa_recovery_codes.
func hashRecoveryCode(code string) string {
	normalised := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	sum := sha256.Sum256([]byte(normalised))
	return hex.EncodeToString(sum[:])
}

// validateTOTP checks a 6-digit code against the user's secret, allowing one
// period of clock drift.
func validateTOTP(code, secret string) bool {
	if secret == "" {
		return false
	}
	ok, err := totp.ValidateCustom(strings.TrimSpace(code), secret, time.Now(), totp.ValidateOpts{
		Period:    30,
		Skew:      1,
		Digits:    otp.DigitsSix,
		Algorithm: otp.AlgorithmSHA1,
	})
	return err == nil && ok
}

// MFACodeRequest supplies a TOTP or a one-time recovery code.
type MFACodeRequest struct {
	Code string `json:"code" binding:"required"`
}

// MFASetup generates a TOTP secret for the logged-in user, stores it without
// enabling MFA, and returns the secret plus its otpauth:// URL.
func (h *AuthHandler) MFASetup(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.Secrets == nil {
		authError(c, 503, "INTERNAL_ERROR")
		return
	}
	userID, ok := middleware.GetUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	authCtx := authScopeContext(c)
	user, err := h.Store.GetUserByID(authCtx, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "USER_NOT_FOUND"}})
		return
	}
	if user.MfaEnabled {
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "MFA_ALREADY_ENABLED", "message": "auth.mfa_already_enabled"},
		})
		return
	}

	issuer := strings.TrimSpace(h.Issuer)
	if issuer == "" {
		issuer = mfaIssuer
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: user.Email,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}
	storedSecret := key.Secret()
	if h.Secrets != nil {
		storedSecret, err = h.Secrets.EncryptString(storedSecret)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
	}
	if _, err = h.Store.PlatformChangePanelMFA(authCtx, store.PlatformChangePanelMFAParams{UserID: userID, ExpectedVersion: user.CredentialVersion, Secret: pgtype.Text{String: storedSecret, Valid: true}, Enabled: false, Codes: []byte("[]"), KeepSession: keepSessionID(c)}); err != nil {
		authError(c, 500, "DB_ERROR")
		return
	}
	pendingMFATokens.revokeUser(userID)

	c.JSON(http.StatusOK, gin.H{
		"secret":      key.Secret(),
		"otpauth_url": key.URL(),
		"mfa_enabled": false,
	})
}

// MFAEnable verifies the first TOTP code and turns MFA on, issuing the
// one-time recovery codes in the response (they are only ever shown once).
func (h *AuthHandler) MFAEnable(c *gin.Context) {
	var req MFACodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_PARAMS", "message": "common.invalid_params"},
		})
		return
	}
	userID, ok := middleware.GetUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	authCtx := authScopeContext(c)
	user, err := h.Store.GetUserByID(authCtx, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "USER_NOT_FOUND"}})
		return
	}
	if user.MfaEnabled {
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "MFA_ALREADY_ENABLED", "message": "auth.mfa_already_enabled"},
		})
		return
	}
	if !user.MfaSecret.Valid || user.MfaSecret.String == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "MFA_NO_PENDING_SETUP", "message": "auth.mfa_no_pending_setup"},
		})
		return
	}
	mfaSecret, err := h.decryptMFA(user.MfaSecret.String)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}
	if !validateTOTP(req.Code, mfaSecret) {
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "MFA_INVALID_CODE", "message": "auth.mfa_invalid_code"},
		})
		return
	}

	codes, err := generateRecoveryCodes(mfaRecoveryCodeCount)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}
	hashes := make([]string, len(codes))
	for i, code := range codes {
		hashes[i] = hashRecoveryCode(code)
	}
	hashesJSON, err := json.Marshal(hashes)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}
	sid := keepSessionID(c)
	if _, err = h.Store.PlatformChangePanelMFA(authCtx, store.PlatformChangePanelMFAParams{UserID: userID, ExpectedVersion: user.CredentialVersion, Secret: user.MfaSecret, Enabled: true, Codes: hashesJSON, KeepSession: sid}); err != nil {
		authError(c, 500, "DB_ERROR")
		return
	}
	if err := h.syncBoundMailboxMFA(authCtx, userID, user.Email, true, user.MfaSecret, hashesJSON); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if sid != "" {
		if err := h.Store.MarkSessionMFAVerified(authCtx, sid); err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}
	pendingMFATokens.revokeUser(userID)

	c.JSON(http.StatusOK, gin.H{
		"status":         "ok",
		"mfa_enabled":    true,
		"recovery_codes": codes,
	})
}

// MFADisable turns MFA off. The current TOTP code or an unused recovery code
// must be presented.
func (h *AuthHandler) MFADisable(c *gin.Context) {
	var req MFACodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_PARAMS", "message": "common.invalid_params"},
		})
		return
	}
	userID, ok := middleware.GetUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	authCtx := authScopeContext(c)
	user, err := h.Store.GetUserByID(authCtx, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "USER_NOT_FOUND"}})
		return
	}
	if !user.MfaEnabled {
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "MFA_NOT_ENABLED", "message": "auth.mfa_not_enabled"},
		})
		return
	}

	// AUTH-01: without a per-user failure budget an attacker holding a stolen
	// bearer token could brute-force the six-digit TOTP online. The budget is
	// tighter than login and only resets on a successful disable.
	attemptKey := mfaDisableKey(userID)
	ipKey := "ip|" + c.ClientIP()
	reservation, err := mfaDisableAttempts.BeginAttempt(attemptKey, ipKey, LimiterBudgets{
		IdentityMaxFailures: mfaDisableMaxFailures,
		IPMaxFailures:       loginMaxIPFailures,
		Window:              loginWindow,
	})
	if err != nil {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	defer reservation.Discard()

	authenticated := false
	if user.MfaSecret.Valid {
		mfaSecret, err := h.decryptMFA(user.MfaSecret.String)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
		authenticated = validateTOTP(req.Code, mfaSecret)
	}
	if !authenticated {
		n, err := h.Store.ConsumeRecoveryCode(authCtx, store.ConsumeRecoveryCodeParams{
			ID:      userID,
			Column2: hashRecoveryCode(req.Code),
		})
		if err != nil || n == 0 {
			reservation.RecordFailure()
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "MFA_INVALID_CODE", "message": "auth.mfa_invalid_code"},
			})
			return
		}
	}

	if _, err = h.Store.PlatformChangePanelMFA(authCtx, store.PlatformChangePanelMFAParams{UserID: userID, ExpectedVersion: user.CredentialVersion, Secret: pgtype.Text{}, Enabled: false, Codes: []byte("[]"), KeepSession: keepSessionID(c)}); err != nil {
		authError(c, 500, "DB_ERROR")
		return
	}
	if err := h.syncBoundMailboxMFA(authCtx, userID, user.Email, false, pgtype.Text{}, []byte("[]")); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	pendingMFATokens.revokeUser(userID)

	reservation.CompleteSuccess()
	c.JSON(http.StatusOK, gin.H{"status": "ok", "mfa_enabled": false})
}

// MFAVerify is the second login leg: it consumes the mfa_token issued by a
// first-factor-approved login plus a TOTP code or recovery code, and only
// then creates the session.
func (h *AuthHandler) MFAVerify(c *gin.Context) {
	var req struct {
		MFAToken string `json:"mfa_token" binding:"required"`
		Code     string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_PARAMS", "message": "common.invalid_params"},
		})
		return
	}

	pending, ok := pendingMFATokens.check(req.MFAToken)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "MFA_TOKEN_INVALID", "message": "auth.mfa_invalid_token"},
		})
		return
	}
	brand, _ := c.Get(middleware.ContextBrandID)
	brandID, _ := brand.(int64)
	if pending.OriginBound && (pending.OriginHost != middleware.OriginHost(c.Request.Host) || pending.BrandID != brandID) || !pending.OriginBound && brandID != 0 {
		authError(c, http.StatusUnauthorized, "SESSION_ORIGIN_MISMATCH")
		return
	}
	ipKey := ipKeyFromLimiterKey(pending.LimiterKey)
	reservation, err := loginAttempts.BeginAttempt(pending.LimiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	defer reservation.Discard()

	authCtx := authScopeContext(c)
	if pending.UserID == 0 {
		if pending.MailboxID <= 0 {
			pendingMFATokens.take(req.MFAToken)
			reservation.RecordFailure()
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
			})
			return
		}
		mfaState, mfaErr := h.lookupMailboxMFAState(c.Request.Context(), pending.TenantID, pending.MailboxID)
		if mfaErr != nil || !mfaState.MfaEnabled || !mfaState.MfaSecret.Valid || mfaState.MfaSecret.String == "" {
			pendingMFATokens.take(req.MFAToken)
			reservation.RecordFailure()
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
			})
			return
		}
		mfaSecret, decryptErr := h.decryptMailboxMFA(mfaState.MfaSecret.String)
		if decryptErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
		if !validateTOTP(req.Code, mfaSecret) {
			pendingMFATokens.failed(req.MFAToken)
			reservation.RecordFailure()
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{"code": "MFA_INVALID_CODE", "message": "auth.mfa_invalid_code"},
			})
			return
		}
		if _, consumed := pendingMFATokens.take(req.MFAToken); !consumed {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "MFA_TOKEN_INVALID", "message": "auth.mfa_invalid_token"}})
			return
		}
		reservation.CompleteSuccess()
		h.completeMailboxOnlyMFA(c, pending)
		return
	}

	user, err := h.Store.GetUserByID(authCtx, pending.UserID)
	if err != nil || user.CredentialVersion != pending.CredentialVersion {
		pendingMFATokens.take(req.MFAToken)
		reservation.RecordFailure()
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
		})
		return
	}

	var mfaState store.PlatformGetMailboxMFAStateRow
	if pending.MailboxID > 0 {
		mfaState, _ = h.lookupMailboxMFAState(c.Request.Context(), pending.TenantID, pending.MailboxID)
	}
	if !user.MfaEnabled && !mfaState.MfaEnabled {
		pendingMFATokens.take(req.MFAToken)
		reservation.RecordFailure()
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "INVALID_CREDENTIALS", "message": "auth.invalid_credentials"},
		})
		return
	}

	authenticated := false
	if mfaState.MfaEnabled && mfaState.MfaSecret.Valid && mfaState.MfaSecret.String != "" {
		mfaSecret, decryptErr := h.decryptMailboxMFA(mfaState.MfaSecret.String)
		if decryptErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
		authenticated = validateTOTP(req.Code, mfaSecret)
	} else if user.MfaEnabled && user.MfaSecret.Valid && user.MfaSecret.String != "" {
		mfaSecret, decryptErr := h.decryptMFA(user.MfaSecret.String)
		if decryptErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
		authenticated = validateTOTP(req.Code, mfaSecret)
	}
	if !authenticated {
		n, err := h.Store.ConsumeRecoveryCode(authCtx, store.ConsumeRecoveryCodeParams{
			ID:      pending.UserID,
			Column2: hashRecoveryCode(req.Code),
		})
		if err == nil && n > 0 {
			authenticated = true
		}
	}
	if !authenticated {
		pendingMFATokens.failed(req.MFAToken)
		reservation.RecordFailure()
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"code": "MFA_INVALID_CODE", "message": "auth.mfa_invalid_code"},
		})
		return
	}

	if _, consumed := pendingMFATokens.take(req.MFAToken); !consumed {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "MFA_TOKEN_INVALID", "message": "auth.mfa_invalid_token"}})
		return
	}
	reservation.CompleteSuccess()
	h.completeAdminMFA(c, user, pending)
}

// MFAStatus reports whether TOTP is enabled and whether a setup secret is
// pending confirmation.
func (h *AuthHandler) MFAStatus(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	user, err := h.Store.GetUserByID(authScopeContext(c), userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "USER_NOT_FOUND"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"mfa_enabled":             user.MfaEnabled,
		"pending":                 !user.MfaEnabled && user.MfaSecret.Valid && user.MfaSecret.String != "",
		"push_approval_available": h.pushApprovalAvailable(c.Request.Context(), userID),
	})
}

type stepUpEntry struct {
	UserID     int64
	AuthMethod string
	ExpiresAt  time.Time
}

var (
	stepUpMu     sync.Mutex
	stepUpTokens = make(map[string]stepUpEntry)
)

const stepUpTTL = 5 * time.Minute

// StepUp issues a short-lived step-up verification token for privileged operations
// such as installing or removing plugins from the web console.
// When MFA is enabled on the account, a valid TOTP code is required; otherwise,
// current password confirmation is accepted as fallback with mfa_recommended=true.
func (h *AuthHandler) StepUp(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	var req struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	user, err := h.Store.GetUserByID(authScopeContext(c), userID)
	if err != nil {
		authError(c, http.StatusNotFound, "USER_NOT_FOUND")
		return
	}

	attemptKey := stepUpKey(userID)
	ipKey := "ip|" + c.ClientIP()
	reservation, err := stepUpAttempts.BeginAttempt(attemptKey, ipKey, LimiterBudgets{
		IdentityMaxFailures: mfaDisableMaxFailures,
		IPMaxFailures:       loginMaxIPFailures,
		Window:              loginWindow,
	})
	if err != nil {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	defer reservation.Discard()

	var authMethod string
	var mfaRecommended bool
	if user.MfaEnabled {
		code := strings.TrimSpace(req.Code)
		if code == "" {
			authError(c, http.StatusBadRequest, "MFA_CODE_REQUIRED")
			return
		}
		secret, err := h.decryptMFA(user.MfaSecret.String)
		if err != nil || !totp.Validate(code, secret) {
			reservation.RecordFailure()
			authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
			return
		}
		authMethod = "totp"
	} else {
		if req.Password == "" {
			authError(c, http.StatusBadRequest, "PASSWORD_REQUIRED")
			return
		}
		stepUpMatches, stepUpAvailable, _ := h.verifyAdminPassword(c, user.ID, user.Email, user.PasswordHash, req.Password)
		if !stepUpAvailable {
			return
		}
		if !stepUpMatches {
			reservation.RecordFailure()
			authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
			return
		}
		authMethod = "password_fallback"
		mfaRecommended = true
	}
	reservation.CompleteSuccess()

	tok, err := randomHexToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	now := time.Now().UTC()
	exp := now.Add(stepUpTTL)

	stepUpMu.Lock()
	for k, v := range stepUpTokens {
		if !now.Before(v.ExpiresAt) {
			delete(stepUpTokens, k)
		}
	}
	stepUpTokens[tok] = stepUpEntry{
		UserID:     userID,
		AuthMethod: authMethod,
		ExpiresAt:  exp,
	}
	stepUpMu.Unlock()

	c.JSON(http.StatusOK, gin.H{
		"step_up_token":   tok,
		"auth_method":     authMethod,
		"mfa_recommended": mfaRecommended,
		"expires_at":      exp.Format(time.RFC3339),
	})
}

// ValidateStepUpToken checks a previously issued step-up token for userID and
// returns its auth method when valid.
func ValidateStepUpToken(userID int64, tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if userID <= 0 || tok == "" {
		return "", false
	}
	now := time.Now().UTC()
	stepUpMu.Lock()
	entry, exists := stepUpTokens[tok]
	if exists && !now.Before(entry.ExpiresAt) {
		delete(stepUpTokens, tok)
		exists = false
	}
	stepUpMu.Unlock()
	if !exists || entry.UserID != userID {
		return "", false
	}
	return entry.AuthMethod, true
}

// VerifyStepUp validates a previously issued step-up token for the authenticated user.
func (h *AuthHandler) VerifyStepUp(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	var req struct {
		StepUpToken string `json:"step_up_token"`
	}
	_ = c.ShouldBindJSON(&req)
	tok := strings.TrimSpace(req.StepUpToken)
	if tok == "" {
		tok = strings.TrimSpace(c.GetHeader("X-UrMail-Step-Up"))
	}
	if tok == "" {
		authError(c, http.StatusUnauthorized, "STEP_UP_REQUIRED")
		return
	}

	now := time.Now().UTC()
	stepUpMu.Lock()
	entry, exists := stepUpTokens[tok]
	if exists && !now.Before(entry.ExpiresAt) {
		delete(stepUpTokens, tok)
		exists = false
	}
	stepUpMu.Unlock()

	if !exists || entry.UserID != userID {
		authError(c, http.StatusUnauthorized, "STEP_UP_INVALID")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"valid":       true,
		"auth_method": entry.AuthMethod,
	})
}

func (s *mfaTokenStore) pruneLocked() {
	for token, entry := range s.entries {
		if !s.now().Before(entry.ExpiresAt) {
			delete(s.entries, token)
		}
	}
}
func (s *mfaTokenStore) revokeUser(userID int64) {
	if userID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, entry := range s.entries {
		if entry.UserID == userID {
			delete(s.entries, token)
		}
	}
}

// RunMFAReaper bounds abandoned challenges independently of further requests.
func RunMFAReaper(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pendingMFATokens.mu.Lock()
			pendingMFATokens.pruneLocked()
			pendingMFATokens.mu.Unlock()
		}
	}
}

func (s *mfaTokenStore) failed(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.entries[token]; ok && p.Attempts >= mfaMaxVerifyAttempts {
		delete(s.entries, token)
	}
}

// PushMFAStart initiates a 60s Push MFA approval request via subscribed approval plugins.
func (h *AuthHandler) PushMFAStart(c *gin.Context) {
	if h.Approval == nil {
		authError(c, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE")
		return
	}
	var req struct {
		MFAToken string `json:"mfa_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	pending, ok := pendingMFATokens.peek(req.MFAToken)
	if !ok {
		authError(c, http.StatusBadRequest, "MFA_TOKEN_INVALID")
		return
	}
	brand, _ := c.Get(middleware.ContextBrandID)
	brandID, _ := brand.(int64)
	if pending.OriginBound && (pending.OriginHost != middleware.OriginHost(c.Request.Host) || pending.BrandID != brandID) || !pending.OriginBound && brandID != 0 {
		authError(c, http.StatusUnauthorized, "SESSION_ORIGIN_MISMATCH")
		return
	}
	boundPlugins, err := h.Approval.ListBoundApprovalPlugins(c.Request.Context(), pending.UserID)
	if err != nil || len(boundPlugins) == 0 {
		authError(c, http.StatusBadRequest, "APPROVAL_CHANNEL_NOT_BOUND")
		return
	}
	user, err := h.Store.GetUserByID(authScopeContext(c), pending.UserID)
	if err != nil {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	allowed, rateLimited := pendingMFATokens.allowPush(req.MFAToken, mfaPushMaxCount, mfaPushMinInterval)
	if !allowed {
		if rateLimited {
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
			})
			return
		}
		authError(c, http.StatusBadRequest, "MFA_TOKEN_INVALID")
		return
	}
	ch, _, err := h.Approval.CreateChallenge(c.Request.Context(), "login_mfa", pending.UserID, req.MFAToken, middleware.OriginHost(c.Request.Host), c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	for _, pluginID := range boundPlugins {
		pluginToken, tokErr := h.Approval.IssuePluginChallengeToken(c.Request.Context(), ch.ID, pluginID)
		if tokErr != nil {
			continue
		}
		_ = h.Approval.EmitOutboxEvent(c.Request.Context(), 0, "auth.login_challenge.v1", map[string]any{
			"challenge_id":     ch.ID,
			"challenge_token":  pluginToken,
			"target_plugin_id": pluginID,
			"purpose":          "login_mfa",
			"user_id":          pending.UserID,
			"email":            user.Email,
			"origin_host":      ch.OriginHost,
			"request_ip":       ch.RequestIP,
			"user_agent":       ch.UserAgent,
			"expires_at":       ch.ExpiresAt.Format(time.RFC3339),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"challenge_id": ch.ID,
		"status":       ch.Status,
		"expires_at":   ch.ExpiresAt.Format(time.RFC3339),
	})
}

// PushMFAStatus polls a Push MFA challenge and establishes a session once approved.
func (h *AuthHandler) PushMFAStatus(c *gin.Context) {
	if h.Approval == nil {
		authError(c, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ch, err := h.Approval.GetChallenge(c.Request.Context(), id)
	if errors.Is(err, approval.ErrChallengeNotFound) {
		authError(c, http.StatusNotFound, "CHALLENGE_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if ch.Purpose != "login_mfa" {
		authError(c, http.StatusNotFound, "CHALLENGE_NOT_FOUND")
		return
	}
	if ch.Status != "approved" {
		c.JSON(http.StatusOK, gin.H{
			"challenge_id": ch.ID,
			"status":       ch.Status,
			"expires_at":   ch.ExpiresAt.Format(time.RFC3339),
		})
		return
	}

	mfaPendingToken := ch.MFAPendingToken
	if _, err := h.Approval.ConsumeApprovedChallenge(c.Request.Context(), id, "login_mfa", ch.UserID); err != nil {
		authError(c, http.StatusConflict, "CHALLENGE_ALREADY_USED")
		return
	}
	pending, ok := pendingMFATokens.take(mfaPendingToken)
	if !ok {
		authError(c, http.StatusBadRequest, "MFA_TOKEN_INVALID")
		return
	}
	brand, _ := c.Get(middleware.ContextBrandID)
	brandID, _ := brand.(int64)
	if pending.OriginBound && (pending.OriginHost != middleware.OriginHost(c.Request.Host) || pending.BrandID != brandID) || !pending.OriginBound && brandID != 0 {
		authError(c, http.StatusUnauthorized, "SESSION_ORIGIN_MISMATCH")
		return
	}
	if pending.UserID == 0 {
		if pending.MailboxID <= 0 {
			authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
			return
		}
		h.completeMailboxOnlyMFA(c, pending)
		return
	}
	user, err := h.Store.GetUserByID(authScopeContext(c), pending.UserID)
	if err != nil || user.CredentialVersion != pending.CredentialVersion {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	var mfaState store.PlatformGetMailboxMFAStateRow
	if pending.MailboxID > 0 {
		mfaState, _ = h.lookupMailboxMFAState(c.Request.Context(), pending.TenantID, pending.MailboxID)
	}
	if !user.MfaEnabled && !mfaState.MfaEnabled {
		authError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		return
	}
	h.completeAdminMFA(c, user, pending)
}

// PushStepUpStart initiates a 60s Push Step-Up approval request via subscribed approval plugins.
func (h *AuthHandler) PushStepUpStart(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	if h.Approval == nil {
		authError(c, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE")
		return
	}
	boundPlugins, err := h.Approval.ListBoundApprovalPlugins(c.Request.Context(), userID)
	if err != nil || len(boundPlugins) == 0 {
		authError(c, http.StatusBadRequest, "APPROVAL_CHANNEL_NOT_BOUND")
		return
	}
	attemptKey := stepUpKey(userID)
	ipKey := "ip|" + c.ClientIP()
	reservation, rateErr := stepUpPushAttempts.BeginAttempt(attemptKey, ipKey, LimiterBudgets{
		IdentityMaxFailures: 5,
		IPMaxFailures:       loginMaxIPFailures,
		Window:              loginWindow,
	})
	if rateErr != nil {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{"code": "AUTH_RATE_LIMITED", "message": "auth.rate_limited"},
		})
		return
	}
	reservation.RecordFailure()
	user, err := h.Store.GetUserByID(authScopeContext(c), userID)
	if err != nil {
		authError(c, http.StatusNotFound, "USER_NOT_FOUND")
		return
	}
	ch, _, err := h.Approval.CreateChallenge(c.Request.Context(), "step_up", userID, "", middleware.OriginHost(c.Request.Host), c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	for _, pluginID := range boundPlugins {
		pluginToken, tokErr := h.Approval.IssuePluginChallengeToken(c.Request.Context(), ch.ID, pluginID)
		if tokErr != nil {
			continue
		}
		_ = h.Approval.EmitOutboxEvent(c.Request.Context(), 0, "auth.login_challenge.v1", map[string]any{
			"challenge_id":     ch.ID,
			"challenge_token":  pluginToken,
			"target_plugin_id": pluginID,
			"purpose":          "step_up",
			"user_id":          userID,
			"email":            user.Email,
			"origin_host":      ch.OriginHost,
			"request_ip":       ch.RequestIP,
			"user_agent":       ch.UserAgent,
			"expires_at":       ch.ExpiresAt.Format(time.RFC3339),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"challenge_id": ch.ID,
		"status":       ch.Status,
		"expires_at":   ch.ExpiresAt.Format(time.RFC3339),
	})
}

// PushStepUpStatus polls a Push Step-Up challenge and issues a step_up_token once approved.
func (h *AuthHandler) PushStepUpStatus(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	if h.Approval == nil {
		authError(c, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ch, err := h.Approval.GetChallenge(c.Request.Context(), id)
	if errors.Is(err, approval.ErrChallengeNotFound) {
		authError(c, http.StatusNotFound, "CHALLENGE_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if ch.Purpose != "step_up" || ch.UserID != userID {
		authError(c, http.StatusNotFound, "CHALLENGE_NOT_FOUND")
		return
	}
	if ch.Status != "approved" {
		c.JSON(http.StatusOK, gin.H{
			"challenge_id": ch.ID,
			"status":       ch.Status,
			"expires_at":   ch.ExpiresAt.Format(time.RFC3339),
		})
		return
	}

	if _, err := h.Approval.ConsumeApprovedChallenge(c.Request.Context(), id, "step_up", userID); err != nil {
		authError(c, http.StatusConflict, "CHALLENGE_ALREADY_USED")
		return
	}

	tok, err := randomHexToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	now := time.Now().UTC()
	exp := now.Add(stepUpTTL)

	stepUpMu.Lock()
	for k, v := range stepUpTokens {
		if !now.Before(v.ExpiresAt) {
			delete(stepUpTokens, k)
		}
	}
	stepUpTokens[tok] = stepUpEntry{
		UserID:     userID,
		AuthMethod: "push_approval",
		ExpiresAt:  exp,
	}
	stepUpMu.Unlock()

	c.JSON(http.StatusOK, gin.H{
		"status":        "approved",
		"step_up_token": tok,
		"auth_method":   "push_approval",
		"expires_at":    exp.Format(time.RFC3339),
	})
}

func (h *AuthHandler) lookupMailboxMFAState(ctx context.Context, tenantID, mailboxID int64) (store.PlatformGetMailboxMFAStateRow, error) {
	if h == nil || h.Mailbox == nil || mailboxID <= 0 {
		return store.PlatformGetMailboxMFAStateRow{}, nil
	}
	if provider, ok := h.Mailbox.Auth.(mailboxMFAStateProvider); ok {
		return provider.MailboxMFAState(ctx, tenantID, mailboxID)
	}
	if h.Mailbox.Pool != nil {
		return h.Mailbox.mailboxMFAState(ctx, tenantID, mailboxID)
	}
	return store.PlatformGetMailboxMFAStateRow{}, nil
}

func (h *AuthHandler) decryptMailboxMFA(value string) (string, error) {
	if h.Secrets != nil {
		return h.Secrets.DecryptString(value)
	}
	if h.Mailbox != nil && h.Mailbox.Secrets != nil {
		return h.Mailbox.Secrets.DecryptString(value)
	}
	return value, nil
}

func (h *AuthHandler) syncBoundMailboxMFA(ctx context.Context, userID int64, email string, enabled bool, secret pgtype.Text, recoveryCodesJSON []byte) error {
	if h == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil || userID <= 0 {
		return nil
	}
	tx, err := h.PlatformPool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var mailboxID int64
	err = tx.QueryRow(ctx,
		`SELECT mailbox_id FROM identity.admin_profiles WHERE user_id = $1 AND mailbox_id IS NOT NULL`,
		userID,
	).Scan(&mailboxID)
	if err != nil && email != "" {
		_ = tx.QueryRow(ctx,
			`SELECT id FROM public.mailboxes WHERE lower(address) = lower($1) AND status = 'active' ORDER BY id ASC LIMIT 1`,
			email,
		).Scan(&mailboxID)
	}
	if mailboxID <= 0 {
		return tx.Commit(ctx)
	}
	if len(recoveryCodesJSON) == 0 {
		recoveryCodesJSON = []byte("[]")
	}
	if _, err := tx.Exec(ctx,
		`UPDATE public.mailboxes
		 SET mfa_enabled = $2,
		     mfa_secret = $3,
		     mfa_recovery_codes = $4::jsonb,
		     credential_version = credential_version + 1,
		     updated_at = now()
		 WHERE id = $1 AND status = 'active'`,
		mailboxID, enabled, secret, recoveryCodesJSON,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *AuthHandler) lookupMailboxMeta(ctx context.Context, mailboxID int64) (tenantID int64, address, displayName, hash string, mfaEnabled bool) {
	if h == nil || mailboxID <= 0 || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return 0, "", "", "", false
	}
	_ = h.PlatformPool.QueryRow(ctx,
		`SELECT tenant_id, address, COALESCE(display_name, ''), password_hash, mfa_enabled
		 FROM public.mailboxes
		 WHERE id = $1 AND status = 'active'`,
		mailboxID,
	).Scan(&tenantID, &address, &displayName, &hash, &mfaEnabled)
	return tenantID, address, displayName, hash, mfaEnabled
}

func (h *AuthHandler) issueMasterWorkspaceSession(c *gin.Context, tenantID, mailboxID int64, canonical, hash string) (string, string, bool) {
	if h == nil || h.Mailbox == nil || h.Mailbox.Sessions == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return "", "", false
	}
	token, tokenHash, err := mailboxprincipal.NewToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return "", "", false
	}
	var session webmail.Session
	if sealedStore, canSeal := h.Mailbox.Sessions.(MailboxNativeSealedSessions); canSeal {
		session, err = sealedStore.CreateWithSecret(c.Request.Context(), tokenHash, canonical, hash, false, "")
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

func (h *AuthHandler) completeMailboxOnlyMFA(c *gin.Context, pending pendingMFALogin) {
	mboxToken, csrfToken, issued := h.issueMasterWorkspaceSession(c, pending.TenantID, pending.MailboxID, pending.CanonicalAddress, pending.MailboxPasswordHash)
	if !issued {
		return
	}
	middleware.ClearAdminSessionCookie(c)
	clearSieveCookie(c)
	_, _, displayName, _, _ := h.lookupMailboxMeta(c.Request.Context(), pending.MailboxID)
	c.JSON(http.StatusOK, gin.H{
		"token":                  mboxToken,
		"mailbox_token":          mboxToken,
		"csrf_token":             csrfToken,
		"address":                pending.CanonicalAddress,
		"user":                   gin.H{"id": pending.MailboxID, "email": pending.CanonicalAddress, "display_name": displayName, "locale": "zh-CN"},
		"mailbox":                gin.H{"id": pending.MailboxID, "address": pending.CanonicalAddress, "display_name": displayName, "mfa_enabled": true},
		"is_admin":               false,
		"console_allowed":        false,
		"mfa_challenge_required": false,
		"mfa_setup_required":     false,
		"needs_mailbox_binding":  false,
	})
}

func (h *AuthHandler) completeAdminMFA(c *gin.Context, user store.GetUserByIDRow, pending pendingMFALogin) {
	authCtx := authScopeContext(c)
	mailboxID := pending.MailboxID
	tenantID := pending.TenantID
	canonical := pending.CanonicalAddress
	mboxHash := pending.MailboxPasswordHash
	if mailboxID == 0 && h.AdminStore != nil {
		if access, err := h.AdminStore.LoadAdminAccess(authCtx, user.ID); err == nil && access != nil && access.MailboxID > 0 {
			mailboxID = access.MailboxID
		}
	}
	var displayName string
	var mboxMFAEnabled bool
	if mailboxID > 0 {
		tID, addr, dName, hash, mfaEn := h.lookupMailboxMeta(c.Request.Context(), mailboxID)
		if tenantID == 0 {
			tenantID = tID
		}
		if canonical == "" {
			canonical = addr
		}
		if mboxHash == "" {
			mboxHash = hash
		}
		displayName = dName
		mboxMFAEnabled = mfaEn
		if canonical == "" {
			canonical = user.Email
		}
	}

	var mboxToken string
	var mailboxInfo gin.H
	if mailboxID > 0 {
		mailboxInfo = gin.H{
			"id":           mailboxID,
			"address":      canonical,
			"display_name": displayName,
			"mfa_enabled":  mboxMFAEnabled || user.MfaEnabled,
		}
		if h.Mailbox != nil && h.Mailbox.Sessions != nil {
			var issued bool
			mboxToken, _, issued = h.issueMasterWorkspaceSession(c, tenantID, mailboxID, canonical, mboxHash)
			if !issued {
				return
			}
		}
	}

	h.establishSessionWithMailbox(c, user.ID, user.Email, user.DisplayName, user.Locale, true, user.PasswordHash, pending.CredentialVersion, mboxToken, mailboxInfo)
}
