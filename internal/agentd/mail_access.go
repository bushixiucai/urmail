package agentd

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/store"
)

// MailAccess describes a registered mailbox's current permission to write mail.
type MailAccess struct {
	Address               string
	Allowed               bool
	TenantID              int64
	MailboxID             int64
	PasswordVersion       int64
	PasswordRevokePending bool
}

type accessSnapshot func(context.Context) ([]MailAccess, time.Time, error)

// WatchMailAccess disconnects sessions when PostgreSQL revokes write access.
// The one-second recovery poll also observes administrative changes; scheduled
// subscription boundaries are checked immediately rather than waiting for it.
func WatchMailAccess(ctx context.Context, snapshot accessSnapshot, run CommandRunner, logger *slog.Logger) {
	watchMailAccess(ctx, snapshot, run, logger, nil, "")
}

func doveadmKickArgs(dovecotConfig, address string) []string {
	if dovecotConfig != "" {
		return []string{"-c", dovecotConfig, "kick", "--", address}
	}
	return []string{"kick", "--", address}
}

func watchMailAccess(ctx context.Context, snapshot accessSnapshot, run CommandRunner, logger *slog.Logger, acknowledge func(context.Context, MailAccess) error, dovecotConfig string) {
	previous := make(map[string]bool)
	pendingCredentials := make(map[string]MailAccess)
	pending := make(map[string]bool)
	delay := time.Duration(0)
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		queryCtx, cancel := context.WithTimeout(ctx, time.Second)
		rows, next, err := snapshot(queryCtx)
		cancel()
		delay = time.Second
		if err != nil {
			// A lost database cannot authorize continued writes by already connected users.
			for address := range previous {
				pending[address] = true
			}
			logger.Error("mail access refresh failed")
		} else {
			current := make(map[string]bool, len(rows))
			for _, row := range rows {
				if !safeKickAddress(row.Address) {
					logger.Error("unsafe registered mail access identity")
					continue
				}
				current[row.Address] = row.Allowed
				if row.PasswordRevokePending {
					pending[row.Address] = true
					pendingCredentials[row.Address] = row
				}

				wasAllowed, known := previous[row.Address]
				if !row.Allowed && (!known || wasAllowed) {
					pending[row.Address] = true
				}
			}
			for address := range previous {
				if _, exists := current[address]; !exists {
					pending[address] = true
				}
			}
			previous = current
			if !next.IsZero() {
				if until := time.Until(next); until > 0 && until < delay {
					delay = until
				}
			}
		}
		// Every argument comes from the trusted database and is checked as an exact
		// non-glob address. No client-supplied username or command reaches this path.
		for address := range pending {
			kickCtx, stop := context.WithTimeout(ctx, time.Second)
			kickErr := run(kickCtx, "/usr/bin/doveadm", doveadmKickArgs(dovecotConfig, address)...)
			stop()
			var exitErr *exec.ExitError
			if kickErr == nil || (errors.As(kickErr, &exitErr) && exitErr.ExitCode() == 68) {
				if credential, ok := pendingCredentials[address]; ok && acknowledge != nil {
					ackCtx, ackCancel := context.WithTimeout(ctx, time.Second)
					ackErr := acknowledge(ackCtx, credential)
					ackCancel()
					if ackErr != nil {
						logger.Error("mail credential revocation acknowledgement failed")
						continue
					}
				}
				delete(pendingCredentials, address)
				delete(pending, address)
			} else {
				logger.Error("mail access session disconnect failed")
			}
		}
	}
}

func safeKickAddress(address string) bool {
	parts := strings.Split(address, "@")
	return len(parts) == 2 && len(parts[0]) > 0 && len(parts[0]) <= 64 &&
		validation.LocalPartRegex.MatchString(parts[0]) && !strings.ContainsAny(parts[0], "*?\\/") &&
		validation.IsValidHostname(parts[1])
}

func (m *ApplyManager) dovecotKickConfigPath() string {
	if m.cfg != nil && strings.TrimSpace(m.cfg.RenderedConfigDir) != "" {
		return filepath.Join(strings.TrimSpace(m.cfg.RenderedConfigDir), "dovecot", "dovecot.conf")
	}
	return ""
}

// StartMailAccessWatcher observes the same platform database used by the
// generated SQL userdb; no secondary entitlement store is introduced.
func (m *ApplyManager) StartMailAccessWatcher(ctx context.Context, logger *slog.Logger) func() {
	if m.cfg != nil && m.cfg.DNSSecondaryOnly {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	q := db.Queries(m.pool)
	dovecotConfig := m.dovecotKickConfigPath()
	go func() {
		defer close(done)
		watchMailAccess(ctx, func(queryCtx context.Context) ([]MailAccess, time.Time, error) {
			platCtx := isolation.WithScope(queryCtx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
			rows, err := q.PlatformMailboxAccessStates(platCtx)
			if err != nil {
				return nil, time.Time{}, err
			}
			boundary, err := q.PlatformNextMailAccessBoundary(platCtx)
			if err != nil {
				return nil, time.Time{}, err
			}
			states := make([]MailAccess, 0, len(rows))
			for _, row := range rows {
				states = append(states, MailAccess{Address: row.Address, Allowed: row.Allowed, TenantID: row.TenantID, MailboxID: row.MailboxID, PasswordVersion: row.PasswordVersion, PasswordRevokePending: row.PasswordRevokePending})
			}
			var next time.Time
			if boundary != 0 {
				next = timeutil.FromMicro(boundary)
			}
			return states, next, nil
		}, m.run, logger, func(ackCtx context.Context, row MailAccess) error {
			platCtx := isolation.WithScope(ackCtx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
			_, err := q.PlatformAckMailboxPasswordRevocation(platCtx, store.PlatformAckMailboxPasswordRevocationParams{TenantID: row.TenantID, MailboxID: row.MailboxID, Address: row.Address, ExpectedVersion: row.PasswordVersion})
			return err
		}, dovecotConfig)
	}()
	return func() { cancel(); <-done }
}
