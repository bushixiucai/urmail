package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/sieve"
	storepg "github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	maxForwardingTargets = 10
	forwardingCodeTTL    = 30 * time.Minute
)

type forwardingTargetView struct {
	ID              int64      `json:"id"`
	TargetEmail     string     `json:"target_email"`
	Verified        bool       `json:"verified"`
	VerifiedAt      *time.Time `json:"verified_at,omitempty"`
	VerifyExpiresAt *time.Time `json:"verify_expires_at,omitempty"`
	LastForwardedAt *time.Time `json:"last_forwarded_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
}

func toForwardingTargetView(id int64, targetEmail string, verifiedAt, verifyExpiresAt, lastForwardedAt int64, lastError string) forwardingTargetView {
	v := forwardingTargetView{
		ID:          id,
		TargetEmail: targetEmail,
		Verified:    verifiedAt > 0,
		LastError:   lastError,
	}
	if verifiedAt > 0 {
		t := time.UnixMicro(verifiedAt).UTC()
		v.VerifiedAt = &t
	}
	if verifyExpiresAt > 0 {
		t := time.UnixMicro(verifyExpiresAt).UTC()
		v.VerifyExpiresAt = &t
	}
	if lastForwardedAt > 0 {
		t := time.UnixMicro(lastForwardedAt).UTC()
		v.LastForwardedAt = &t
	}
	return v
}

func hashVerificationCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func generateSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// ListForwardingTargets lists all configured forwarding destinations and their verification/delivery health.
func (h *MailboxNativeHandler) ListForwardingTargets(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		c.JSON(http.StatusOK, gin.H{"targets": []forwardingTargetView{}})
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := storepg.NewCompat(tx).PlatformListMailboxForwardingTargets(ctx, storepg.PlatformListMailboxForwardingTargetsParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	out := make([]forwardingTargetView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toForwardingTargetView(r.ID, r.TargetEmail, r.VerifiedAt, r.VerifyExpiresAt, r.LastForwardedAt, r.LastError))
	}
	c.JSON(http.StatusOK, gin.H{"targets": out})
}

type createForwardingTargetReq struct {
	TargetEmail string `json:"target_email"`
}

// CreateForwardingTarget registers a forwarding destination and sends a 6-digit verification code if external.
func (h *MailboxNativeHandler) CreateForwardingTarget(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var req createForwardingTargetReq
	if c.ShouldBindJSON(&req) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.TargetEmail))
	if !validation.IsValidEmail(target) || target == strings.ToLower(session.Address) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.NewCompat(tx)
	existing, err := q.PlatformListMailboxForwardingTargets(ctx, storepg.PlatformListMailboxForwardingTargetsParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	alreadyPresent := false
	for _, item := range existing {
		if item.TargetEmail == target {
			if item.VerifiedAt > 0 {
				c.JSON(http.StatusOK, gin.H{"target": toForwardingTargetView(item.ID, item.TargetEmail, item.VerifiedAt, item.VerifyExpiresAt, item.LastForwardedAt, item.LastError)})
				return
			}
			alreadyPresent = true
			break
		}
	}
	if !alreadyPresent && len(existing) >= maxForwardingTargets {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	// Auto-verify if target domain belongs to the same active tenant.
	_, targetDomain, _ := strings.Cut(target, "@")
	var sameTenantActive bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM domains WHERE tenant_id = $1 AND lower(fqdn) = $2 AND status = 'active')`, session.TenantID, targetDomain).Scan(&sameTenantActive); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	var verifiedAt int64
	var expiresAt int64
	var codeHash string
	var plainCode string
	if sameTenantActive {
		verifiedAt = time.Now().UTC().UnixMicro()
	} else {
		plainCode, err = generateSixDigitCode()
		if err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		codeHash = hashVerificationCode(plainCode)
		expiresAt = time.Now().UTC().Add(forwardingCodeTTL).UnixMicro()
	}

	row, err := q.PlatformUpsertMailboxForwardingTarget(ctx, storepg.PlatformUpsertMailboxForwardingTargetParams{
		TenantID:        session.TenantID,
		MailboxID:       session.MailboxID,
		TargetEmail:     target,
		VerifiedAt:      verifiedAt,
		VerifyCodeHash:  codeHash,
		VerifyExpiresAt: expiresAt,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	if plainCode != "" {
		if h.Submitter == nil {
			authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
			return
		}
		pw, ok := h.vaultPassword(c)
		if !ok {
			return
		}
		if _, err := h.Submitter.Send(c.Request.Context(), session.Address, pw, webmail.Outgoing{
			From:    session.Address,
			To:      []string{target},
			Subject: "Confirm your urMail forwarding address",
			Text:    fmt.Sprintf("Your urMail forwarding verification code for %s is: %s\nThis code expires in 30 minutes.", session.Address, plainCode),
		}); err != nil {
			authError(c, http.StatusBadGateway, "SMTP_UNAVAILABLE")
			return
		}
	}
	c.JSON(http.StatusCreated, gin.H{"target": toForwardingTargetView(row.ID, row.TargetEmail, row.VerifiedAt, row.VerifyExpiresAt, row.LastForwardedAt, row.LastError)})
}

type verifyForwardingTargetReq struct {
	TargetEmail string `json:"target_email"`
	Code        string `json:"code"`
}

// VerifyForwardingTarget confirms ownership of an external forwarding address via its 6-digit code.
func (h *MailboxNativeHandler) VerifyForwardingTarget(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var req verifyForwardingTargetReq
	if c.ShouldBindJSON(&req) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.TargetEmail))
	code := strings.TrimSpace(req.Code)
	if !validation.IsValidEmail(target) || len(code) != 6 {
		authError(c, http.StatusBadRequest, "FORWARDING_CODE_INVALID")
		return
	}

	identityKey := fmt.Sprintf("forwarding-code|%d|%d", session.TenantID, session.MailboxID)
	reservation, err := loginAttempts.BeginAttempt(identityKey, "forwarding-ip|"+c.ClientIP(), DefaultLoginBudgets)
	if err != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	defer reservation.Discard()

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n, err := storepg.NewCompat(tx).PlatformVerifyMailboxForwardingTarget(ctx, storepg.PlatformVerifyMailboxForwardingTargetParams{
		TenantID:       session.TenantID,
		MailboxID:      session.MailboxID,
		TargetEmail:    target,
		VerifyCodeHash: hashVerificationCode(code),
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if n == 0 {
		reservation.RecordFailure()
		authError(c, http.StatusBadRequest, "FORWARDING_CODE_INVALID")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	reservation.CompleteSuccess()
	c.JSON(http.StatusOK, gin.H{"verified": true})
}

// DeleteForwardingTarget removes a forwarding destination.
func (h *MailboxNativeHandler) DeleteForwardingTarget(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.NewCompat(tx)
	rulesState, err := q.PlatformLockMailboxForwardingRules(ctx, storepg.PlatformLockMailboxForwardingRulesParams{
		TenantID: session.TenantID, MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if rulesState.SieveMode == "managed" && strings.TrimSpace(rulesState.SieveScript) != "" {
		activeRules, err := sieve.Decode(rulesState.SieveScript)
		if err != nil {
			authError(c, http.StatusConflict, "SIEVE_SOURCE_INVALID")
			return
		}
		if destinations := forwardingDestinations(activeRules); len(destinations) > 0 {
			targets, err := q.PlatformListMailboxForwardingTargets(ctx, storepg.PlatformListMailboxForwardingTargetsParams{
				TenantID: session.TenantID, MailboxID: session.MailboxID,
			})
			if err != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
			for _, target := range targets {
				if target.ID == id && slices.Contains(destinations, target.TargetEmail) {
					authError(c, http.StatusConflict, "FORWARDING_TARGET_IN_USE")
					return
				}
			}
		}
	}

	n, err := q.PlatformDeleteMailboxForwardingTarget(ctx, storepg.PlatformDeleteMailboxForwardingTargetParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
		ID:        id,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if n == 0 {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (h *MailboxNativeHandler) allForwardingTargetsVerified(ctx context.Context, tenantID, mailboxID int64, rules sieve.Rules, grandfathered *sieve.Forwarding, tx pgx.Tx) (bool, error) {
	needed := forwardingDestinations(rules)
	if grandfathered != nil && grandfathered.Enabled {
		// Preserve an already active legacy single-target setting when editing
		// another part of the rules. New destinations still require validation.
		if rules.Forwarding != nil && *rules.Forwarding == *grandfathered {
			needed = forwardingDestinations(sieve.Rules{Rules: rules.Rules, ForwardingTargets: rules.ForwardingTargets})
		}
	}
	if len(needed) == 0 {
		return true, nil
	}

	if h.Pool == nil {
		return false, nil
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if tx == nil {
		var err error
		tx, err = h.Pool.PlatformTx(pctx)
		if err != nil {
			return false, err
		}
		defer func() { _ = tx.Rollback(pctx) }()
	}

	rows, err := storepg.NewCompat(tx).PlatformListMailboxForwardingTargets(pctx, storepg.PlatformListMailboxForwardingTargetsParams{
		TenantID:  tenantID,
		MailboxID: mailboxID,
	})
	if err != nil {
		return false, err
	}
	verified := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.VerifiedAt > 0 {
			verified[strings.ToLower(r.TargetEmail)] = true
		}
	}
	for _, addr := range needed {
		if !verified[addr] {
			return false, nil
		}
	}
	return true, nil
}

func forwardingDestinations(rules sieve.Rules) []string {
	var needed []string
	if f := rules.Forwarding; f != nil && f.Enabled && f.Target != "" {
		needed = append(needed, strings.ToLower(strings.TrimSpace(f.Target)))
	}
	for _, f := range rules.ForwardingTargets {
		if f.Enabled && f.Target != "" {
			needed = append(needed, strings.ToLower(strings.TrimSpace(f.Target)))
		}
	}
	for _, r := range rules.Rules {
		if r.Disabled {
			continue
		}
		if r.ForwardTo != "" {
			needed = append(needed, strings.ToLower(strings.TrimSpace(r.ForwardTo)))
		}
		for _, ft := range r.ForwardTargets {
			if ft != "" {
				needed = append(needed, strings.ToLower(strings.TrimSpace(ft)))
			}
		}
	}
	return needed
}
