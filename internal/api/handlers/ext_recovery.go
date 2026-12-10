package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ExtRecoveryProvider reports whether the global recovery (safe) mode written
// by `urmailctl safe-mode` is active. While active, no extension code, theme
// asset, or theme token override may be delivered to clients.
type ExtRecoveryProvider interface {
	RecoveryActive(ctx context.Context) bool
}

// staticRecoveryProvider is a fixed-state provider (used by tests).
type staticRecoveryProvider bool

func (p staticRecoveryProvider) RecoveryActive(context.Context) bool { return bool(p) }

const (
	recoveryProviderTTL = 2 * time.Second
	// recoveryErrorBackoff is how long a failed state read is remembered before
	// the database is queried again, so a database outage does not turn every
	// request into another failing query.
	recoveryErrorBackoff = 2 * time.Second
)

// pgRecoveryProvider reads ops.recovery_mode_state with a short TTL cache so
// the hot /_ext and bootstrap paths do not hit the database on every request,
// while `urmailctl safe-mode on` still takes effect within seconds.
//
// Failure semantics: when a read fails the last successfully read value is kept
// and the next attempt is delayed by recoveryErrorBackoff. If no read has ever
// succeeded the state is treated as "not active": while the database is down the
// delivery queries fail anyway, and a database blip must not make every
// extension disappear. A warning is logged on every failed read.
type pgRecoveryProvider struct {
	pool *db.Pool

	// query and now are test seams; nil means the PostgreSQL query / time.Now.
	query func(ctx context.Context) (bool, error)
	now   func() time.Time

	mu        sync.Mutex
	value     bool
	nextCheck time.Time
}

func (p *pgRecoveryProvider) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *pgRecoveryProvider) readState(ctx context.Context) (bool, error) {
	if p.query != nil {
		return p.query(ctx)
	}
	qctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var active bool
	err := p.pool.QueryRow(qctx,
		`SELECT COALESCE((SELECT active FROM ops.recovery_mode_state WHERE id = 1), false)`,
	).Scan(&active)
	return active, err
}

func (p *pgRecoveryProvider) RecoveryActive(ctx context.Context) bool {
	if p == nil || (p.query == nil && (p.pool == nil || p.pool.Pool == nil)) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	if !p.nextCheck.IsZero() && now.Before(p.nextCheck) {
		return p.value
	}
	active, err := p.readState(ctx)
	if err != nil {
		// Keep the last known value (false when never read) and back off.
		p.nextCheck = now.Add(recoveryErrorBackoff)
		slog.Warn("ext recovery state read failed; keeping last known value",
			"error", err, "last_value", p.value, "retry_after", recoveryErrorBackoff.String())
		return p.value
	}
	p.value = active
	p.nextCheck = now.Add(recoveryProviderTTL)
	return active
}

// recoveryHolder lets handlers use an injected provider or lazily build the
// PostgreSQL-backed one from their platform pool, without router wiring.
type recoveryHolder struct {
	once sync.Once
	p    ExtRecoveryProvider
}

func (r *recoveryHolder) get(explicit ExtRecoveryProvider, pool *db.Pool) ExtRecoveryProvider {
	if explicit != nil {
		return explicit
	}
	if pool == nil || pool.Pool == nil {
		return nil
	}
	r.once.Do(func() { r.p = &pgRecoveryProvider{pool: pool} })
	return r.p
}

// extSafeModeQuery reports whether the request itself asks for safe mode
// (`?safe_mode=1`). It only affects the current response.
func extSafeModeQuery(c *gin.Context) bool {
	if c == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.Query("safe_mode"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// extRecoveryActive combines the global recovery state and the per-request flag.
func extRecoveryActive(c *gin.Context, provider ExtRecoveryProvider) (global bool, request bool) {
	if provider != nil && provider.RecoveryActive(c.Request.Context()) {
		global = true
	}
	return global, extSafeModeQuery(c)
}

// extDigestTag returns the 16-hex-character digest used in /_ext URLs. It is
// derived from the stored canonical package digest ("sha256:<hex>"); when the
// stored value is missing or malformed it falls back to the sha256 of the
// package bytes, so the tag is always a pure function of the package content.
func extDigestTag(storedDigest string, pkgBytes []byte) string {
	d := strings.ToLower(strings.TrimSpace(storedDigest))
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) == 64 && isLowerHex(d) {
		return d[:16]
	}
	if len(pkgBytes) == 0 {
		return ""
	}
	sum := sha256.Sum256(pkgBytes)
	return hex.EncodeToString(sum[:])[:16]
}

func isLowerHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func isValidExtDigestTag(s string) bool {
	return len(s) == 16 && isLowerHex(s)
}

// esmAuthStillValid applies ShouldRevokeESMAuth at delivery time: an ESM
// authorization is only honoured while the publisher it was granted to is
// still the package publisher, so a publisher change can never silently keep
// executing under the previous approval.
func esmAuthStillValid(authorized bool, authorizedPublisher, currentPublisher, renderMode string) bool {
	if !authorized {
		return false
	}
	if strings.TrimSpace(authorizedPublisher) == "" {
		return false
	}
	return !ShouldRevokeESMAuth(authorizedPublisher, currentPublisher, "esm", renderMode)
}

// extPublisherRevokedSQL returns a boolean SQL expression that is true when
// the publisher in column col has been revoked, or is neither the official
// publisher nor an active trusted publisher any more.
func extPublisherRevokedSQL(col string) string {
	return `(
		        EXISTS (SELECT 1 FROM integration.plugin_trusted_publishers tp
		                 WHERE tp.publisher = ` + col + ` AND tp.revoked_at IS NOT NULL)
		        OR (` + col + ` <> '` + theme.OfficialPublisher + `'
		            AND NOT EXISTS (SELECT 1 FROM integration.plugin_trusted_publishers tp
		                             WHERE tp.publisher = ` + col + ` AND tp.revoked_at IS NULL))
		    )`
}

// extNoStore marks a response as uncacheable; every non-200 /_ext response
// must carry it so errors are never cached under an immutable URL.
func extNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
}
