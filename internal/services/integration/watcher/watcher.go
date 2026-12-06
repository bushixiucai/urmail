// Package watcher implements the generic core inbound mail watcher that tracks
// IMAP UID watermarks in mailbox.inbound_watermarks and emits metadata-only
// message.received.v1 outbox events for subscribed plugins and webhooks.
package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	defaultPollInterval = 15 * time.Second
	defaultFolder       = "INBOX"
	defaultMasterUser   = "urmail-master"
)

// DialMailboxFunc opens an IMAP session for the given mailbox.
type DialMailboxFunc func(ctx context.Context, tenantID, mailboxID int64, email string) (webmail.Client, error)

// Watcher polls mailboxes that have active plugin account links and emits
// message.received.v1 outbox events when new UIDs arrive.
type Watcher struct {
	AppPool      *db.Pool
	PlatformPool *db.Pool
	Dialer       webmail.Dialer
	Secrets      interface{ DecryptString(string) (string, error) }
	MasterUser   string
	MasterSecret string
	DialMailbox  DialMailboxFunc
	Interval     time.Duration
	Logger       *zap.Logger
}

type watchedMailbox struct {
	TenantID     int64
	MailboxID    int64
	Email        string
	SealedSecret string
}

// Run starts the polling loop until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context) {
	if w == nil || w.PlatformPool == nil || w.AppPool == nil {
		return
	}
	interval := w.Interval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.PollOnce(ctx)
		}
	}
}

// PollOnce checks all active linked mailboxes for new messages and emits
// message.received.v1 events for newly arrived UIDs.
func (w *Watcher) PollOnce(ctx context.Context) {
	if w == nil || w.PlatformPool == nil || w.AppPool == nil {
		return
	}
	if w.DialMailbox == nil && (w.Dialer == nil || (strings.TrimSpace(w.MasterSecret) == "" && w.Secrets == nil)) {
		return
	}

	mailboxes, err := w.listWatchedMailboxes(ctx)
	if err != nil {
		if w.Logger != nil {
			w.Logger.Warn("inbound watcher: list watched mailboxes failed", zap.Error(err))
		}
		return
	}

	for _, mb := range mailboxes {
		if ctx.Err() != nil {
			return
		}
		if err := w.checkMailbox(ctx, mb); err != nil && w.Logger != nil {
			w.Logger.Debug("inbound watcher: check mailbox failed", zap.Int64("mailbox_id", mb.MailboxID), zap.Error(err))
		}
	}
}

func (w *Watcher) listWatchedMailboxes(ctx context.Context) ([]watchedMailbox, error) {
	rows, err := w.PlatformPool.Pool.Query(ctx,
		`SELECT DISTINCT ON (l.tenant_id, l.mailbox_id)
		        l.tenant_id, l.mailbox_id, m.address, COALESCE(l.preferences->>'sealed_mail_secret', '')
		 FROM integration.plugin_account_links l
		 JOIN integration.plugins p ON p.id = l.plugin_id
		 JOIN public.mailboxes m ON m.id = l.mailbox_id AND m.tenant_id = l.tenant_id
		 WHERE l.revoked_at IS NULL
		   AND l.mailbox_id > 0
		   AND p.enabled = true
		   AND m.status = 'active'
		 ORDER BY l.tenant_id, l.mailbox_id, l.is_active_selection DESC, l.id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []watchedMailbox
	for rows.Next() {
		var mb watchedMailbox
		if err := rows.Scan(&mb.TenantID, &mb.MailboxID, &mb.Email, &mb.SealedSecret); err != nil {
			return nil, err
		}
		out = append(out, mb)
	}
	return out, rows.Err()
}

func (w *Watcher) dial(ctx context.Context, mb watchedMailbox) (webmail.Client, error) {
	if w.DialMailbox != nil {
		return w.DialMailbox(ctx, mb.TenantID, mb.MailboxID, mb.Email)
	}
	if strings.TrimSpace(w.MasterSecret) != "" {
		masterUser := strings.TrimSpace(w.MasterUser)
		if masterUser == "" {
			masterUser = defaultMasterUser
		}
		return w.Dialer.Dial(ctx, mb.Email+"*"+masterUser, w.MasterSecret)
	}
	if w.Secrets != nil && strings.TrimSpace(mb.SealedSecret) != "" {
		plainSecret, err := w.Secrets.DecryptString(mb.SealedSecret)
		if err != nil {
			return nil, err
		}
		return w.Dialer.Dial(ctx, mb.Email, plainSecret)
	}
	return nil, errors.New("watcher: missing mailbox credentials")
}

func (w *Watcher) checkMailbox(ctx context.Context, mb watchedMailbox) error {
	client, err := w.dial(ctx, mb)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	res, err := client.ListMessages(ctx, defaultFolder, webmail.ListOpts{Limit: 20, SortDesc: true})
	if err != nil || len(res.Messages) == 0 {
		return err
	}

	var maxUID uint32
	for _, m := range res.Messages {
		if m.UID > maxUID {
			maxUID = m.UID
		}
	}
	if maxUID == 0 {
		return nil
	}

	lastUID, exists, err := w.getWatermark(ctx, mb.TenantID, mb.MailboxID, defaultFolder)
	if err != nil {
		return err
	}
	if !exists {
		// Seed initial watermark without replaying historical messages.
		return w.upsertWatermark(ctx, mb.TenantID, mb.MailboxID, defaultFolder, int64(maxUID))
	}
	if int64(maxUID) <= lastUID {
		return nil
	}

	var fresh []webmail.MessageSummary
	for _, m := range res.Messages {
		if int64(m.UID) > lastUID {
			fresh = append(fresh, m)
		}
	}
	sort.Slice(fresh, func(i, j int) bool {
		return fresh[i].UID < fresh[j].UID
	})

	emitted := false
	for _, m := range fresh {
		fromStr := ""
		if len(m.From) > 0 {
			if strings.TrimSpace(m.From[0].Name) != "" {
				fromStr = m.From[0].Name + " <" + m.From[0].Email + ">"
			} else {
				fromStr = m.From[0].Email
			}
		}
		toStrs := make([]string, 0, len(m.To))
		for _, a := range m.To {
			if strings.TrimSpace(a.Email) != "" {
				toStrs = append(toStrs, a.Email)
			}
		}
		dt := m.Date
		if dt == nil {
			dt = m.InternalDate
		}
		recAt := time.Now().UTC()
		if dt != nil {
			recAt = dt.UTC()
		}
		payload, err := json.Marshal(map[string]any{
			"tenant_id":       mb.TenantID,
			"mailbox_id":      mb.MailboxID,
			"mailbox_address": mb.Email,
			"email":           mb.Email,
			"folder":          defaultFolder,
			"uid":             m.UID,
			"uid_validity":    res.UIDValidity,
			"message_id":      m.MessageID,
			"from":            fromStr,
			"to":              toStrs,
			"subject":         m.Subject,
			"received_at":     recAt.Format(time.RFC3339),
		})
		if err != nil {
			continue
		}
		if _, err := w.PlatformPool.Pool.Exec(ctx,
			`INSERT INTO integration.outbox_events (tenant_id, event_type, payload) VALUES ($1, 'message.received.v1', $2)`,
			mb.TenantID, payload,
		); err == nil {
			emitted = true
		}
	}
	if emitted {
		_, _ = w.PlatformPool.Pool.Exec(ctx, `NOTIFY urmail_outbox_wakeup`)
	}

	return w.upsertWatermark(ctx, mb.TenantID, mb.MailboxID, defaultFolder, int64(maxUID))
}

func (w *Watcher) getWatermark(ctx context.Context, tenantID, mailboxID int64, folder string) (int64, bool, error) {
	tx, err := w.AppPool.TenantTx(ctx, tenantID)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lastUID int64
	err = tx.QueryRow(ctx,
		`SELECT last_uid FROM mailbox.inbound_watermarks WHERE tenant_id = $1 AND mailbox_id = $2 AND folder = $3`,
		tenantID, mailboxID, folder,
	).Scan(&lastUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return lastUID, true, tx.Commit(ctx)
}

func (w *Watcher) upsertWatermark(ctx context.Context, tenantID, mailboxID int64, folder string, lastUID int64) error {
	tx, err := w.AppPool.TenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx,
		`INSERT INTO mailbox.inbound_watermarks (tenant_id, mailbox_id, folder, last_uid, updated_at)
		 VALUES ($1, $2, $3, $4, now())
		 ON CONFLICT (tenant_id, mailbox_id, folder) DO UPDATE
		 SET last_uid = GREATEST(mailbox.inbound_watermarks.last_uid, EXCLUDED.last_uid),
		     updated_at = now()`,
		tenantID, mailboxID, folder, lastUID,
	)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
