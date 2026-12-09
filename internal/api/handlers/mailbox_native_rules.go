package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/sieve"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type mailboxLegacyTakeoverStore interface {
	TakeoverLegacySieve(ctx context.Context, tenantID, mailboxID int64, script string) (bool, error)
}

// TakeoverLegacySieve transitions a legacy_v80 mailbox to managed mode and
// persists the compiled structured script.
func (s StoreMailboxRules) TakeoverLegacySieve(ctx context.Context, tenantID, mailboxID int64, script string) (bool, error) {
	if s.Pool == nil {
		return false, pgx.ErrNoRows
	}
	n, err := s.queries().PlatformTakeoverLegacySieve(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}), store.PlatformTakeoverLegacySieveParams{
		TenantID:    tenantID,
		ID:          mailboxID,
		SieveScript: pgtype.Text{String: script, Valid: true},
	})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

type legacySieveFileStatus uint8

const (
	legacySieveUnreadable legacySieveFileStatus = iota
	legacySieveMissing
	legacySieveFound
)

func readLegacySieveFile(storageRoot, address string) (string, legacySieveFileStatus) {
	if storageRoot == "" {
		return "", legacySieveUnreadable
	}
	addr := strings.ToLower(strings.TrimSpace(address))
	if !validation.IsValidEmail(addr) {
		return "", legacySieveUnreadable
	}
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || strings.ContainsAny(local, `/\`) || strings.ContainsAny(domain, `/\`) || strings.Contains(local, "..") || strings.Contains(domain, "..") {
		return "", legacySieveUnreadable
	}
	base := filepath.Clean(filepath.Join(storageRoot, "mail", "sieve"))
	target := filepath.Clean(filepath.Join(base, domain, local+".sieve"))
	if !strings.HasPrefix(target, base+string(filepath.Separator)) {
		return "", legacySieveUnreadable
	}
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", legacySieveMissing
		}
		return "", legacySieveUnreadable
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 65536+1))
	if err != nil || len(raw) > 65536 {
		return "", legacySieveUnreadable
	}
	return string(raw), legacySieveFound
}

// MailboxRulesStore reads and writes only the authenticated mailbox's own
// managed Sieve script, with the same compare-and-swap the bridge uses.
type MailboxRulesStore interface {
	Sieve(ctx context.Context, tenantID, mailboxID int64) (script, mode string, err error)
	SaveSieve(ctx context.Context, tenantID, mailboxID int64, script, expectedScript string) (bool, error)
}

// StoreMailboxRules adapts the managed-sieve platform queries.
type StoreMailboxRules struct {
	Pool *db.Pool
	tx   pgx.Tx
}

func (s StoreMailboxRules) queries() *store.Queries {
	if s.tx != nil {
		return db.Queries(s.tx)
	}
	return db.Queries(s.Pool)
}

func (h *MailboxNativeHandler) lockMailboxRuleWrites(c *gin.Context, session webmail.Session) (MailboxRulesStore, pgx.Tx, bool) {
	rules, usePostgres := h.Rules.(StoreMailboxRules)
	if !usePostgres || h.Pool == nil {
		return h.Rules, nil, true
	}
	ctx := c.Request.Context()
	tx, err := h.Pool.PlatformTx(ctx)
	if err == nil {
		_, err = store.NewCompat(tx).PlatformLockMailboxForwardingRules(ctx, store.PlatformLockMailboxForwardingRulesParams{
			TenantID: session.TenantID, MailboxID: session.MailboxID,
		})
	}
	if err != nil {
		if tx != nil {
			_ = tx.Rollback(ctx)
		}
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return nil, nil, false
	}
	rules.tx = tx
	return rules, tx, true
}

// Sieve returns the current script and its mode; an unset script is "".
func (s StoreMailboxRules) Sieve(ctx context.Context, tenantID, mailboxID int64) (string, string, error) {
	if s.Pool == nil {
		return "", "", pgx.ErrNoRows
	}
	// The managed-sieve statements are platform-scoped; this adapter is the
	// trusted seam (the handler has already authorized the mailbox session).
	row, err := s.queries().PlatformGetMailboxSieve(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}), store.PlatformGetMailboxSieveParams{TenantID: tenantID, ID: mailboxID})
	if err != nil {
		return "", "", err
	}
	return row.SieveScript.String, row.SieveMode, nil
}

// SaveSieve persists the desired script only when the stored script still
// equals expectedScript.
func (s StoreMailboxRules) SaveSieve(ctx context.Context, tenantID, mailboxID int64, script, expectedScript string) (bool, error) {
	if s.Pool == nil {
		return false, pgx.ErrNoRows
	}
	n, err := s.queries().PlatformSetMailboxSieve(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}), store.PlatformSetMailboxSieveParams{
		TenantID:       tenantID,
		ID:             mailboxID,
		SieveScript:    pgtype.Text{String: script, Valid: true},
		ExpectedScript: expectedScript,
	})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

type mailboxRulesRequest struct {
	Rules           sieve.Rules `json:"rules"`
	Confirmed       bool        `json:"confirmed"`
	ExpectedVersion string      `json:"expected_version"`
}

func (h *MailboxNativeHandler) rulesReady(c *gin.Context) (webmail.Session, bool) {
	if !h.requireEnabled(c) || h.Rules == nil {
		authError(c, http.StatusServiceUnavailable, "SIEVE_DISABLED")
		return webmail.Session{}, false
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return webmail.Session{}, false
	}
	return session, true
}

// GetRules returns the mailbox's active managed Sieve program as structured
// rules. Legacy ManageSieve-owned scripts stay read-only-by-owner and are
// never decoded here.
func (h *MailboxNativeHandler) GetRules(c *gin.Context) {
	session, ok := h.rulesReady(c)
	if !ok {
		return
	}
	script, mode, err := h.Rules.Sieve(c.Request.Context(), session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if mode == "legacy_v80" {
		rawLegacy, status := readLegacySieveFile(h.StorageRoot, session.Address)
		if status == legacySieveMissing {
			c.JSON(http.StatusOK, gin.H{"rules": sieve.Rules{}, "version": sieve.Digest(""), "state": "active"})
			return
		}
		resp := gin.H{
			"state":     "legacy_managesieve",
			"legacy":    true,
			"read_only": true,
			"rules":     sieve.Rules{},
			"version":   sieve.Digest(script),
		}
		if status == legacySieveFound {
			parsed := sieve.ParseLegacyRoundcube(rawLegacy)
			resp["legacy_script"] = rawLegacy
			resp["legacy_source_preview"] = rawLegacy
			resp["parsed_rules"] = parsed.Rules
			resp["lossless"] = parsed.Lossless
			resp["warnings"] = parsed.Warnings
			resp["unparsed_count"] = len(parsed.Warnings)
		}
		c.JSON(http.StatusOK, resp)
		return
	}
	if mode != "managed" {
		authError(c, http.StatusConflict, "SIEVE_SOURCE_INVALID")
		return
	}
	rules := sieve.Rules{}
	if script != "" {
		rules, err = sieve.Decode(script)
		if err != nil {
			authError(c, http.StatusConflict, "SIEVE_SOURCE_INVALID")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"rules": rules, "version": sieve.Digest(script), "state": "active"})
}

// PutRules compiles, confirms and activates structured rules through the
// existing managed-sieve pipeline. Dangerous modes (legacy scripts, mode
// flips) stay admin/agent-gated and are never reachable from this path.
func (h *MailboxNativeHandler) PutRules(c *gin.Context) {
	if h.Sieve == nil {
		authError(c, 503, "SIEVE_DISABLED")
		return
	}
	session, ok := h.rulesReady(c)
	if !ok {
		return
	}
	if c.Request.ContentLength > 65536 {
		authError(c, http.StatusRequestEntityTooLarge, "SIEVE_RULES_TOO_LARGE")
		return
	}
	var req mailboxRulesRequest
	if err := c.ShouldBindJSON(&req); err != nil || !req.Confirmed {
		authError(c, http.StatusBadRequest, "SIEVE_CONFIRMATION_REQUIRED")
		return
	}
	rulesStore, tx, ok := h.lockMailboxRuleWrites(c, session)
	if !ok {
		return
	}
	if tx != nil {
		defer func() { _ = tx.Rollback(c.Request.Context()) }()
	}
	script, mode, err := rulesStore.Sieve(c.Request.Context(), session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if mode == "legacy_v80" {
		_, status := readLegacySieveFile(h.StorageRoot, session.Address)
		takeoverStore, hasTakeover := rulesStore.(mailboxLegacyTakeoverStore)
		if status != legacySieveMissing || !hasTakeover {
			authError(c, http.StatusConflict, "SIEVE_LEGACY_MANAGESIEVE_REQUIRED")
			return
		}
		if len(req.ExpectedVersion) != 64 || req.ExpectedVersion != sieve.Digest("") {
			authError(c, http.StatusConflict, "SIEVE_VERSION_CONFLICT")
			return
		}
		if verifiedOK, verr := h.allForwardingTargetsVerified(c.Request.Context(), session.TenantID, session.MailboxID, req.Rules, nil, tx); verr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		} else if !verifiedOK {
			authError(c, http.StatusBadRequest, "FORWARDING_TARGET_UNVERIFIED")
			return
		}
		compiled, cerr := sieve.Compile(req.Rules)
		if cerr != nil {
			authError(c, http.StatusBadRequest, "SIEVE_RULES_INVALID")
			return
		}
		changed, terr := takeoverStore.TakeoverLegacySieve(c.Request.Context(), session.TenantID, session.MailboxID, compiled)
		if terr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if !changed {
			authError(c, http.StatusConflict, "SIEVE_VERSION_CONFLICT")
			return
		}
		if tx != nil {
			if cerr = tx.Commit(c.Request.Context()); cerr != nil {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
		}
		if h.Sieve != nil {
			if aerr := h.Sieve.ActivateSieve(c.Request.Context(), session.TenantID, session.MailboxID, sieve.Digest(compiled)); aerr != nil {
				authError(c, http.StatusBadGateway, "SIEVE_ACTIVATION_FAILED")
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"saved": true, "state": "active", "version": sieve.Digest(compiled)})
		return
	}
	if mode != "managed" {
		authError(c, http.StatusConflict, "SIEVE_LEGACY_MANAGESIEVE_REQUIRED")
		return
	}
	if len(req.ExpectedVersion) != 64 || req.ExpectedVersion != sieve.Digest(script) {
		authError(c, http.StatusConflict, "SIEVE_VERSION_CONFLICT")
		return
	}
	previous, _ := sieve.Decode(script)
	if verifiedOK, verr := h.allForwardingTargetsVerified(c.Request.Context(), session.TenantID, session.MailboxID, req.Rules, previous.Forwarding, tx); verr != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	} else if !verifiedOK {
		authError(c, http.StatusBadRequest, "FORWARDING_TARGET_UNVERIFIED")
		return
	}
	compiled, err := sieve.Compile(req.Rules)
	if err != nil {
		authError(c, http.StatusBadRequest, "SIEVE_RULES_INVALID")
		return
	}
	changed, err := rulesStore.SaveSieve(c.Request.Context(), session.TenantID, session.MailboxID, compiled, script)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if !changed {
		authError(c, http.StatusConflict, "SIEVE_VERSION_CONFLICT")
		return
	}
	if tx != nil {
		if err := tx.Commit(c.Request.Context()); err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}
	if h.Sieve != nil {
		if err = h.Sieve.ActivateSieve(c.Request.Context(), session.TenantID, session.MailboxID, sieve.Digest(compiled)); err != nil {
			authError(c, http.StatusBadGateway, "SIEVE_ACTIVATION_FAILED")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"saved": true, "state": "active", "version": sieve.Digest(compiled)})
}

type mailboxTakeoverRequest struct {
	Rules     sieve.Rules `json:"rules"`
	UseParsed bool        `json:"use_parsed"`
	Confirmed bool        `json:"confirmed"`
}

// TakeoverRules transitions a legacy_v80 mailbox to managed Sieve mode,
// keeping the historical disk script untouched as a backup while Dovecot
// switches to the newly activated managed script.
func (h *MailboxNativeHandler) TakeoverRules(c *gin.Context) {
	if h.Sieve == nil {
		authError(c, http.StatusServiceUnavailable, "SIEVE_DISABLED")
		return
	}
	session, ok := h.rulesReady(c)
	if !ok {
		return
	}
	if c.Request.ContentLength > 65536 {
		authError(c, http.StatusRequestEntityTooLarge, "SIEVE_RULES_TOO_LARGE")
		return
	}
	var req mailboxTakeoverRequest
	if err := c.ShouldBindJSON(&req); err != nil || !req.Confirmed {
		authError(c, http.StatusBadRequest, "SIEVE_CONFIRMATION_REQUIRED")
		return
	}
	rulesStore, tx, ok := h.lockMailboxRuleWrites(c, session)
	if !ok {
		return
	}
	if tx != nil {
		defer func() { _ = tx.Rollback(c.Request.Context()) }()
	}
	takeoverStore, ok := rulesStore.(mailboxLegacyTakeoverStore)
	if !ok {
		authError(c, http.StatusServiceUnavailable, "SIEVE_DISABLED")
		return
	}
	_, mode, err := rulesStore.Sieve(c.Request.Context(), session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if mode != "legacy_v80" {
		authError(c, http.StatusConflict, "SIEVE_ALREADY_MANAGED")
		return
	}
	rules := req.Rules
	var grandfathered *sieve.Forwarding
	if req.UseParsed {
		rawLegacy, status := readLegacySieveFile(h.StorageRoot, session.Address)
		if status != legacySieveFound {
			authError(c, http.StatusNotFound, "SIEVE_LEGACY_NOT_FOUND")
			return
		}
		rules = sieve.ParseLegacyRoundcube(rawLegacy).Rules
		grandfathered = rules.Forwarding
	}
	if verified, err := h.allForwardingTargetsVerified(c.Request.Context(), session.TenantID, session.MailboxID, rules, grandfathered, tx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	} else if !verified {
		authError(c, http.StatusBadRequest, "FORWARDING_TARGET_UNVERIFIED")
		return
	}
	compiled, err := sieve.Compile(rules)
	if err != nil {
		authError(c, http.StatusBadRequest, "SIEVE_RULES_INVALID")
		return
	}
	changed, err := takeoverStore.TakeoverLegacySieve(c.Request.Context(), session.TenantID, session.MailboxID, compiled)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if !changed {
		authError(c, http.StatusConflict, "SIEVE_ALREADY_MANAGED")
		return
	}
	if tx != nil {
		if err := tx.Commit(c.Request.Context()); err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}
	if err = h.Sieve.ActivateSieve(c.Request.Context(), session.TenantID, session.MailboxID, sieve.Digest(compiled)); err != nil {
		authError(c, http.StatusBadGateway, "SIEVE_ACTIVATION_FAILED")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"saved":   true,
		"state":   "active",
		"version": sieve.Digest(compiled),
		"rules":   rules,
	})
}
