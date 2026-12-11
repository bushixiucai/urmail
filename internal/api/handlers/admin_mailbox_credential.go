package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/passwordwork"
)

// Account model: a console administrator and its mailbox are ONE account.
// public.mailboxes.password_hash is the only credential that is ever verified.
// public.users.password_hash is a derived copy that is refreshed from the
// verified plaintext (on every login that finds it stale and on every password
// change) so that console sessions, which are bound to the users row, stay
// consistent. An administrator without an active mailbox cannot authenticate.

// linkedMailbox is the active mailbox that carries an administrator's credential.
type linkedMailbox struct {
	ID           int64
	TenantID     int64
	Address      string
	PasswordHash string
}

func (h *AuthHandler) accountLinkEnabled() bool {
	return h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil
}

func platformScoped(ctx context.Context) context.Context {
	return isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
}

// resolveLinkedMailbox returns the active mailbox bound to the administrator,
// or, when the admin profile is not yet bound, the active mailbox whose address
// equals the administrator email. The latter is bound on the spot so that an
// email-shaped administrator always converges onto its mailbox account.
func resolveLinkedMailbox(ctx context.Context, pool *db.Pool, userID int64, email string) (linkedMailbox, bool, error) {
	if pool == nil || pool.Pool == nil || userID <= 0 {
		return linkedMailbox{}, false, nil
	}
	ctx = platformScoped(ctx)
	var (
		mb     linkedMailbox
		linked bool
	)
	err := pool.QueryRow(ctx, `
		SELECT m.id, m.tenant_id, m.address, m.password_hash, (ap.mailbox_id IS NOT NULL) AS linked
		FROM public.mailboxes m
		LEFT JOIN identity.admin_profiles ap ON ap.user_id = $1 AND ap.mailbox_id = m.id
		WHERE m.status = 'active'
		  AND (
		        ap.mailbox_id IS NOT NULL
		        OR (
		              lower(m.address) = lower($2)
		              AND NOT EXISTS (
		                  SELECT 1 FROM identity.admin_profiles x
		                  WHERE x.mailbox_id = m.id AND x.user_id <> $1
		              )
		           )
		      )
		ORDER BY (ap.mailbox_id IS NOT NULL) DESC, m.id ASC
		LIMIT 1`, userID, strings.TrimSpace(email)).Scan(&mb.ID, &mb.TenantID, &mb.Address, &mb.PasswordHash, &linked)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return linkedMailbox{}, false, nil
	}
	if err != nil {
		return linkedMailbox{}, false, err
	}
	if !linked {
		if linkErr := linkAdminMailbox(ctx, pool, userID, mb.ID); linkErr != nil {
			return linkedMailbox{}, false, linkErr
		}
	}
	return mb, true, nil
}

// linkAdminMailbox binds an administrator to its mailbox on both sides.
func linkAdminMailbox(ctx context.Context, pool *db.Pool, userID, mailboxID int64) error {
	tx, err := pool.PlatformTx(platformScoped(ctx))
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx,
		`UPDATE identity.admin_profiles SET mailbox_id = $2, updated_at = now() WHERE user_id = $1 AND mailbox_id IS NULL`,
		userID, mailboxID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx,
		`UPDATE public.mailboxes SET user_id = $2, updated_at = now() WHERE id = $1 AND (user_id IS NULL OR user_id = 0)`,
		mailboxID, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// mailboxPasswordMatches verifies a plaintext against a mailbox credential hash
// (SHA512-CRYPT or argon2id). The second result is false when a response has
// already been written.
func mailboxPasswordMatches(c *gin.Context, password, hash string) (matches, available bool) {
	return panelPasswordMatches(c, password, hash)
}

// syncAdminPasswordHash refreshes the derived users.password_hash from a
// plaintext that was just verified against the mailbox credential. It reports
// whether the stored copy had diverged and was rewritten. A rewrite is a real
// credential change for the console: older console sessions are revoked by the
// credential_version trigger.
func syncAdminPasswordHash(ctx context.Context, pool *db.Pool, userID int64, usersHash, password string) (bool, error) {
	if pool == nil || pool.Pool == nil || userID <= 0 {
		return false, nil
	}
	same, err := panelpassword.VerifyContext(ctx, password, usersHash)
	if err != nil {
		return false, err
	}
	if same {
		return false, nil
	}
	newHash, err := panelpassword.HashContext(ctx, password)
	if err != nil {
		return false, err
	}
	pctx := platformScoped(ctx)
	tx, err := pool.PlatformTx(pctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx,
		`UPDATE public.users SET password_hash = $2, password_changed_at = now() WHERE id = $1 AND password_hash = $3`,
		userID, newHash, usersHash)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// verifyAdminPassword is the single password check for console administrators.
// It authenticates against the administrator's mailbox credential and then keeps
// the derived users copy in step. An administrator with no active mailbox never
// matches. healed reports that users.password_hash was rewritten, so callers
// holding a users row must re-read it. When no platform pool is configured
// (unit tests with fake stores) it falls back to the users hash.
func (h *AuthHandler) verifyAdminPassword(c *gin.Context, userID int64, email, usersHash, password string) (matches, available, healed bool) {
	if !h.accountLinkEnabled() {
		m, a := panelPasswordMatches(c, password, usersHash)
		return m, a, false
	}
	ctx := c.Request.Context()
	mb, found, err := resolveLinkedMailbox(ctx, h.PlatformPool, userID, email)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return false, false, false
	}
	if !found {
		// Same cost as a real verification so a missing mailbox is not observable.
		if _, ok := mailboxPasswordMatches(c, password, dummyMailboxPasswordHash); !ok {
			return false, false, false
		}
		return false, true, false
	}
	m, ok := mailboxPasswordMatches(c, password, mb.PasswordHash)
	if !ok {
		return false, false, false
	}
	if !m {
		return false, true, false
	}
	healed, err = syncAdminPasswordHash(ctx, h.PlatformPool, userID, usersHash, password)
	if err != nil {
		if errors.Is(err, passwordwork.ErrBusy) {
			authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
		} else {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		}
		return false, false, false
	}
	return true, true, healed
}

// setLinkedMailboxPassword writes a new mailbox credential for an administrator
// and revokes the mailbox sessions that were bound to the previous one.
func setLinkedMailboxPassword(ctx context.Context, pool *db.Pool, mailboxID int64, mailboxHash string) error {
	if pool == nil || pool.Pool == nil || mailboxID <= 0 || mailboxHash == "" {
		return nil
	}
	tx, err := pool.PlatformTx(platformScoped(ctx))
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx,
		`UPDATE public.mailboxes SET password_hash = $2, credential_version = credential_version + 1, updated_at = now() WHERE id = $1`,
		mailboxID, mailboxHash); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx,
		`UPDATE public.mailbox_sessions SET revoked_at = COALESCE(revoked_at, now()) WHERE mailbox_id = $1 AND revoked_at IS NULL`,
		mailboxID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// mirrorMailboxPasswordToAdmins refreshes users.password_hash for every
// administrator bound to the mailbox after the mailbox password was changed
// from the mailbox side. Console sessions of those administrators are revoked
// through the credential_version trigger, because the account password changed.
func mirrorMailboxPasswordToAdmins(ctx context.Context, pool *db.Pool, mailboxID int64, newPassword string) error {
	if pool == nil || pool.Pool == nil || mailboxID <= 0 || newPassword == "" {
		return nil
	}
	hash, err := panelpassword.HashContext(ctx, newPassword)
	if err != nil {
		return err
	}
	tx, err := pool.PlatformTx(platformScoped(ctx))
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx,
		`UPDATE public.users u
		 SET password_hash = $2, password_changed_at = now()
		 FROM identity.admin_profiles ap
		 WHERE ap.mailbox_id = $1 AND ap.user_id = u.id`,
		mailboxID, hash); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
