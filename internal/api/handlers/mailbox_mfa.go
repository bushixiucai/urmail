package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pquerna/otp/totp"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

func runMailboxPlatformTx(ctx context.Context, pool *db.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mailboxMFADisableKey(mailboxID int64) string {
	return fmt.Sprintf("mbox-mfa-disable|%d", mailboxID)
}

func consumeMailboxRecoveryCode(encoded []byte, candidate string) ([]byte, bool) {
	var hashes []string
	if len(encoded) == 0 || json.Unmarshal(encoded, &hashes) != nil {
		return nil, false
	}
	target := hashRecoveryCode(candidate)
	idx := -1
	for i, h := range hashes {
		if h == target {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, false
	}
	remaining := append([]string(nil), hashes[:idx]...)
	remaining = append(remaining, hashes[idx+1:]...)
	updated, err := json.Marshal(remaining)
	if err != nil {
		return nil, false
	}
	return updated, true
}

// GetMailboxMFAStatus returns the mailbox's TOTP 2FA status.
func (h *MailboxNativeHandler) GetMailboxMFAStatus(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var state storepg.PlatformGetMailboxMFAStateRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		state, err = storepg.New(tx).PlatformGetMailboxMFAState(c.Request.Context(), storepg.PlatformGetMailboxMFAStateParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var codes []string
	_ = json.Unmarshal(state.MfaRecoveryCodes, &codes)
	c.JSON(http.StatusOK, gin.H{
		"mfa_enabled":              state.MfaEnabled,
		"recovery_codes_remaining": len(codes),
	})
}

// EnrollMailboxMFA generates a TOTP secret and persists it encrypted (disabled until verified).
func (h *MailboxNativeHandler) EnrollMailboxMFA(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "INTERNAL_ERROR")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	var alreadyEnabled bool
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		state, err := storepg.New(tx).PlatformGetMailboxMFAState(c.Request.Context(), storepg.PlatformGetMailboxMFAStateParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
		})
		if err != nil {
			return err
		}
		alreadyEnabled = state.MfaEnabled
		return nil
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if alreadyEnabled {
		authError(c, http.StatusConflict, "MFA_ALREADY_ENABLED")
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      mfaIssuer,
		AccountName: session.Address,
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	encrypted, err := h.Secrets.EncryptString(key.Secret())
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}

	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		_, err := storepg.New(tx).PlatformSetMailboxMFAConfig(c.Request.Context(), storepg.PlatformSetMailboxMFAConfigParams{
			MfaEnabled:       false,
			MfaSecret:        pgtype.Text{String: encrypted, Valid: true},
			MfaRecoveryCodes: []byte("[]"),
			TenantID:         session.TenantID,
			MailboxID:        session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"secret":      key.Secret(),
		"otpauth_url": key.URL(),
		"mfa_enabled": false,
	})
}

// VerifyEnrollMailboxMFA verifies the first 6-digit TOTP code, activates 2FA, and returns recovery codes once.
func (h *MailboxNativeHandler) VerifyEnrollMailboxMFA(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "INTERNAL_ERROR")
		return
	}
	var req MFACodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	var state storepg.PlatformGetMailboxMFAStateRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		state, err = storepg.New(tx).PlatformGetMailboxMFAState(c.Request.Context(), storepg.PlatformGetMailboxMFAStateParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if state.MfaEnabled {
		authError(c, http.StatusConflict, "MFA_ALREADY_ENABLED")
		return
	}
	if !state.MfaSecret.Valid || state.MfaSecret.String == "" {
		authError(c, http.StatusBadRequest, "MFA_NO_PENDING_SETUP")
		return
	}
	secret, err := h.Secrets.DecryptString(state.MfaSecret.String)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	if !validateTOTP(req.Code, secret) {
		authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
		return
	}

	codes, err := generateRecoveryCodes(mfaRecoveryCodeCount)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	hashes := make([]string, len(codes))
	for i, code := range codes {
		hashes[i] = hashRecoveryCode(code)
	}
	hashesJSON, err := json.Marshal(hashes)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}

	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		_, err := storepg.New(tx).PlatformSetMailboxMFAConfig(c.Request.Context(), storepg.PlatformSetMailboxMFAConfigParams{
			MfaEnabled:       true,
			MfaSecret:        state.MfaSecret,
			MfaRecoveryCodes: hashesJSON,
			TenantID:         session.TenantID,
			MailboxID:        session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"mfa_enabled":    true,
		"recovery_codes": codes,
	})
}

// DisableMailboxMFA disables TOTP 2FA after verifying a valid TOTP or recovery code.
func (h *MailboxNativeHandler) DisableMailboxMFA(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "INTERNAL_ERROR")
		return
	}
	var req MFACodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	reservation, err := mfaDisableAttempts.BeginAttempt(mailboxMFADisableKey(session.MailboxID), "ip|"+c.ClientIP(), LimiterBudgets{
		IdentityMaxFailures: mfaDisableMaxFailures,
		IPMaxFailures:       loginMaxIPFailures,
		Window:              loginWindow,
	})
	if err != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	defer reservation.Discard()

	var state storepg.PlatformGetMailboxMFAStateRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		state, err = storepg.New(tx).PlatformGetMailboxMFAState(c.Request.Context(), storepg.PlatformGetMailboxMFAStateParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if !state.MfaEnabled {
		authError(c, http.StatusConflict, "MFA_NOT_ENABLED")
		return
	}
	secret, err := h.Secrets.DecryptString(state.MfaSecret.String)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	valid := validateTOTP(strings.TrimSpace(req.Code), secret)
	if !valid {
		_, valid = consumeMailboxRecoveryCode(state.MfaRecoveryCodes, req.Code)
	}
	if !valid {
		reservation.RecordFailure()
		authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
		return
	}
	reservation.CompleteSuccess()

	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		_, err := storepg.New(tx).PlatformSetMailboxMFAConfig(c.Request.Context(), storepg.PlatformSetMailboxMFAConfigParams{
			MfaEnabled:       false,
			MfaSecret:        pgtype.Text{Valid: false},
			MfaRecoveryCodes: []byte("[]"),
			TenantID:         session.TenantID,
			MailboxID:        session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{"mfa_enabled": false})
}
