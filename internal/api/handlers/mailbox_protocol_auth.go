package handlers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// ProtocolAuth accepts standard client credentials over TLS (or the local
// TLS-terminating proxy). A Basic request gets a request-scoped, verified
// mailbox session; neither panel credentials nor an arbitrary mailbox ID can
// establish a protocol principal. Bearer clients keep the existing contract.
func (h *MailboxNativeHandler) ProtocolAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			host = c.Request.RemoteAddr
		}
		if c.Request.TLS == nil && !net.ParseIP(host).IsLoopback() {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(strings.ToLower(c.GetHeader("Authorization")), "basic ") {
			c.Header("WWW-Authenticate", `Basic realm="urMail", charset="UTF-8"`)
			middleware.RequireMailboxAuth(protocolSessionLookup{h}, h.Vault)(c)
			return
		}
		address, password, ok := c.Request.BasicAuth()
		address = strings.ToLower(strings.TrimSpace(address))
		if !ok || h.Auth == nil || h.Sessions == nil || h.Vault == nil || address == "" || len(address) > 320 || password == "" || len(password) > 4096 || !utf8.ValidString(password) {
			protocolUnauthorized(c)
			return
		}
		ipKey := "mbox-ip|" + c.ClientIP()
		key := "mbox|" + c.ClientIP() + "|" + address
		reservation, err := loginAttempts.BeginAttempt(key, ipKey, DefaultLoginBudgets)
		if err != nil {
			c.AbortWithStatus(http.StatusTooManyRequests)
			return
		}
		defer reservation.Discard()
		tenantID, mailboxID, canonical, hash, lookupErr := h.Auth.Lookup(c.Request.Context(), address)
		verifyHash := hash
		var usedAppPasswordID int64
		if lookupErr != nil {
			verifyHash = dummyMailboxPasswordHash
		} else if h.Pool != nil && mailboxID > 0 {
			if strings.HasPrefix(password, "urma_") {
				parts := strings.SplitN(password, "_", 3)
				verifyHash = dummyMailboxPasswordHash
				if len(parts) == 3 && parts[1] != "" {
					var apRow storepg.PlatformGetMailboxAppPasswordByPrefixRow
					if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
						var err error
						apRow, err = storepg.New(tx).PlatformGetMailboxAppPasswordByPrefix(c.Request.Context(), storepg.PlatformGetMailboxAppPasswordByPrefixParams{
							TenantID:  tenantID,
							MailboxID: mailboxID,
							Prefix:    parts[1],
						})
						return err
					}); err == nil {
						verifyHash = apRow.PasswordHash
						usedAppPasswordID = apRow.ID
					}
				}
			} else {
				var mfaState storepg.PlatformGetMailboxMFAStateRow
				if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
					var err error
					mfaState, err = storepg.New(tx).PlatformGetMailboxMFAState(c.Request.Context(), storepg.PlatformGetMailboxMFAStateParams{
						TenantID:  tenantID,
						MailboxID: mailboxID,
					})
					return err
				}); err == nil && mfaState.MfaEnabled {
					reservation.RecordFailure()
					protocolUnauthorized(c)
					return
				}
			}
		}
		matches, verifyErr := domainMail.VerifyPasswordContext(c.Request.Context(), password, verifyHash)
		if verifyErr != nil {
			c.AbortWithStatus(http.StatusTooManyRequests)
			return
		}
		if lookupErr != nil || !matches {
			reservation.RecordFailure()
			protocolUnauthorized(c)
			return
		}
		if usedAppPasswordID > 0 && h.Pool != nil {
			_ = runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
				return storepg.New(tx).PlatformTouchMailboxAppPasswordLastUsed(c.Request.Context(), storepg.PlatformTouchMailboxAppPasswordLastUsedParams{
					TenantID:  tenantID,
					MailboxID: mailboxID,
					ID:        usedAppPasswordID,
				})
			})
		}
		// SQLite slice-1 runtime (contract V2 §5): authentication is allowed
		// only as side-effect-free validation. Stop here — no session row is
		// created or revoked, no vault write, no bearer minting; the brand
		// boundary is still enforced (same 403 as the bearer middleware), and
		// the router's out-of-group gate answers FEATURE_UNAVAILABLE. Bad
		// credentials keep the protocol's 401 semantics above.
		if h.ProtocolValidateOnly {
			if brand, branded := c.Get(middleware.ContextBrandID); branded {
				checker, ok := h.Auth.(interface {
					BrandTenantMatches(context.Context, int64, int64) bool
				})
				if !ok || !checker.BrandTenantMatches(c.Request.Context(), tenantID, brand.(int64)) {
					reservation.RecordFailure()
					c.AbortWithStatus(http.StatusForbidden)
					return
				}
			}
			reservation.CompleteSuccess()
			c.Next()
			return
		}
		token, tokenHash, err := mailboxprincipal.NewToken()
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		// The verified-session insert compares the live hash and account state,
		// closing the password-change race after the initial lookup.
		session, err := h.Sessions.Create(c.Request.Context(), tokenHash, canonical, hash, false)
		if err != nil || session.TenantID <= 0 || session.MailboxID <= 0 || session.Address == "" {
			protocolUnauthorized(c)
			return
		}
		defer func() {
			h.Vault.Delete(tokenHash)
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
			defer cancel()
			_ = h.Sessions.Revoke(ctx, tokenHash)
		}()
		if session.OriginHost != "" && session.OriginHost != middleware.OriginHost(c.Request.Host) {
			protocolUnauthorized(c)
			return
		}
		// Fail closed: a vault without SessionVault cannot track the real
		// session expiry, so storing the password there would outlive the
		// session it belongs to. There is no Put fallback in production.
		bounded, ok := h.Vault.(webmail.SessionVault)
		if !ok {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if bounded.PutSession(session, password) != nil {
			c.AbortWithStatus(http.StatusTooManyRequests)
			return
		}
		reservation.CompleteSuccess()
		// Only the in-process request sees the token. It is never returned to
		// Basic clients or retained in a URL, cookie or configuration file.
		c.Request.Header.Set("Authorization", "Bearer "+token)
		middleware.RequireMailboxAuth(protocolSessionLookup{h}, h.Vault)(c)
	}
}

type protocolSessionLookup struct{ handler *MailboxNativeHandler }

// BrandTenantMatches carries the native brand boundary through the protocol
// adapter; standard Basic clients must not bypass or lose tenant brand checks.
func (s protocolSessionLookup) BrandTenantMatches(ctx context.Context, tenant, brand int64) bool {
	if s.handler == nil {
		return false
	}
	checker, ok := s.handler.Auth.(interface {
		BrandTenantMatches(context.Context, int64, int64) bool
	})
	return ok && checker.BrandTenantMatches(ctx, tenant, brand)
}

func (s protocolSessionLookup) GetMailboxSession(ctx context.Context, hash string) (webmail.Session, error) {
	if s.handler == nil || s.handler.Sessions == nil {
		return webmail.Session{}, errors.New("mailbox protocol sessions unavailable")
	}
	return s.handler.Sessions.Get(ctx, hash)
}

func protocolUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", `Basic realm="urMail", charset="UTF-8"`)
	c.AbortWithStatus(http.StatusUnauthorized)
}
