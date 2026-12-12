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
	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	defaultPollInterval = 15 * time.Second
	defaultFolder       = "INBOX"
	defaultMasterUser   = "urmail-master"
)

// DialMailboxFunc opens an IMAP session for the given mailbox.
type DialMailboxFunc func(ctx context.Context, tenantID, mailboxID int64, email string) (webmail.Client, error)

// ArrivalSink 在水位线推进的事务里接收新到达的邮件。实现只能入队，不得调用外部系统；
// 它的失败由保存点隔离，既不会回滚邮件到达事件，也不会卡住水位线。
type ArrivalSink interface {
	EnqueueArrival(ctx context.Context, tx pgx.Tx, a pipeline.Arrival) error
}

// Watcher receives mailbox arrivals for member notifications and subscribed extensions.
type Watcher struct {
	AppPool      *db.Pool
	PlatformPool *db.Pool
	Dialer       webmail.Dialer
	Secrets      interface{ DecryptString(string) (string, error) }
	MasterUser   string
	MasterSecret string
	DialMailbox  DialMailboxFunc
	// Pipeline 接收每封新到达的邮件，在水位线事务内为 M4 邮件管线入队（可为空）。
	Pipeline ArrivalSink
	Interval time.Duration
	Logger   *zap.Logger
}

type watchedMailbox struct {
	CoreOnly     bool
	TenantID     int64
	MailboxID    int64
	Email        string
	SealedSecret string
}

// Run starts the polling loop until ctx is canceled.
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

// PollOnce checks every available mailbox for new messages.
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
	rows, err := w.PlatformPool.Pool.Query(ctx, `
	SELECT m.tenant_id,m.id,m.address,COALESCE(link.secret,''),link.id IS NULL
	FROM public.mailboxes m
	JOIN public.tenants t ON t.id=m.tenant_id AND t.status='active'
	JOIN public.domains d ON d.id=m.domain_id AND d.tenant_id=m.tenant_id AND d.status='active'
	LEFT JOIN LATERAL (
		SELECT l.id,l.preferences->>'sealed_mail_secret' AS secret FROM integration.plugin_account_links l
		JOIN integration.plugins p ON p.id=l.plugin_id AND p.enabled
		WHERE l.tenant_id=m.tenant_id AND l.mailbox_id=m.id AND l.revoked_at IS NULL
		ORDER BY l.is_active_selection DESC,l.id LIMIT 1
	) link ON true
	WHERE m.status='active'
	  AND urmail_domain_mail_ready(m.tenant_id,m.domain_id)
	  AND ($1 OR link.id IS NOT NULL)
	ORDER BY m.tenant_id,m.id`, w.DialMailbox != nil || strings.TrimSpace(w.MasterSecret) != "")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []watchedMailbox
	for rows.Next() {
		var mb watchedMailbox
		if err := rows.Scan(&mb.TenantID, &mb.MailboxID, &mb.Email, &mb.SealedSecret, &mb.CoreOnly); err != nil {
			return nil, err
		}
		out = append(out, mb)
	}
	return out, rows.Err()
}

// DialMailboxClient 以 master 身份打开邮箱的 IMAP 会话，供 M4 邮件管线读取 / 整理单封邮件。
// 邮箱密码不落地：与到达监视共用同一套 master 登录。
func (w *Watcher) DialMailboxClient(ctx context.Context, tenantID, mailboxID int64, email string) (webmail.Client, error) {
	return w.dial(ctx, watchedMailbox{TenantID: tenantID, MailboxID: mailboxID, Email: email})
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

	if inventory, ok := client.(interface {
		SourceUIDExists(context.Context, string, uint32, uint32) (bool, error)
	}); ok {
		cleanup, cancel := context.WithTimeout(ctx, 4*time.Second)
		e := aitask.New(w.PlatformPool, nil, nil).VerifyNativeMailbox(cleanup, aitask.Owner{TenantID: mb.TenantID, MailboxID: mb.MailboxID}, inventory.SourceUIDExists)
		cancel()
		if e != nil && w.Logger != nil {
			w.Logger.Warn("AI source retention check deferred", zap.Int64("mailbox_id", mb.MailboxID))
		}
	}
	return w.collectArrivals(ctx, mb, client)
}

type inboundCursor struct {
	uid, validity uint32
}

func (w *Watcher) collectArrivals(ctx context.Context, mb watchedMailbox, client webmail.Client) error {
	var before inboundCursor
	err := w.PlatformPool.QueryRow(ctx, `SELECT last_uid,uid_validity FROM mailbox.inbound_watermarks
		WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3`, mb.TenantID, mb.MailboxID, defaultFolder).Scan(&before.uid, &before.validity)
	exists := !errors.Is(err, pgx.ErrNoRows)
	if exists && err != nil {
		return err
	}
	opts := webmail.ListOpts{Limit: webmail.MaxPageSize, ArrivalsAfterUID: &before.uid}
	if before.validity == 0 {
		opts = webmail.ListOpts{Limit: 1}
	}
	res, err := client.ListMessages(ctx, defaultFolder, opts)
	if err != nil {
		return err
	}
	if before.validity != 0 && before.validity != res.UIDValidity {
		res, err = client.ListMessages(ctx, defaultFolder, webmail.ListOpts{Limit: 1})
		if err != nil {
			return err
		}
	}
	if res.UIDValidity == 0 {
		return errors.New("watcher: mailbox generation unavailable")
	}
	after := inboundCursor{validity: res.UIDValidity}
	var messages []webmail.MessageSummary
	if before.validity == 0 || before.validity != res.UIDValidity {
		// Seed a new generation without replaying historical mail. For a pre-upgrade
		// cursor within the current UID range, keep its position and tag its generation.
		if len(res.Messages) > 0 {
			after.uid = res.Messages[0].UID
		}
		if exists && before.validity == 0 && after.uid >= before.uid {
			after.uid = before.uid
		}
	} else {
		after.uid = before.uid
		sort.Slice(res.Messages, func(i, j int) bool { return res.Messages[i].UID < res.Messages[j].UID })
		for _, m := range res.Messages {
			if m.UID > after.uid {
				after.uid = m.UID
				messages = append(messages, m)
			}
		}
	}
	if exists && after == before {
		return nil
	}

	// Commit both the cursor and its events under one compare-and-swap. Any
	// failed insert rolls back the complete batch. Competing pollers simply retry.
	tx, err := w.PlatformPool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if !exists {
		_, err = tx.Exec(ctx, `INSERT INTO mailbox.inbound_watermarks(tenant_id,mailbox_id,folder,last_uid,uid_validity)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, mb.TenantID, mb.MailboxID, defaultFolder, after.uid, after.validity)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	tag, err := tx.Exec(ctx, `UPDATE mailbox.inbound_watermarks SET last_uid=$4,uid_validity=$5,updated_at=now()
		WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3 AND last_uid=$6 AND uid_validity=$7`,
		mb.TenantID, mb.MailboxID, defaultFolder, after.uid, after.validity, before.uid, before.validity)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	kind := "message.received.v1"
	if mb.CoreOnly {
		kind = "workspace.notification.mail_received"
	}
	for _, m := range messages {
		payload, err := arrivalPayload(mb, m, after.validity)
		if err != nil {
			return err
		}
		if _, err = outbox.NewPublisher().PublishTx(ctx, tx, mb.TenantID, kind, json.RawMessage(payload)); err != nil {
			return err
		}
		w.enqueuePipeline(ctx, tx, mb, m, after.validity)
	}
	return tx.Commit(ctx)
}

func arrivalPayload(mb watchedMailbox, m webmail.MessageSummary, validity uint32) ([]byte, error) {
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
	return json.Marshal(map[string]any{
		"tenant_id":       mb.TenantID,
		"mailbox_id":      mb.MailboxID,
		"mailbox_address": mb.Email,
		"email":           mb.Email,
		"folder":          defaultFolder,
		"uid":             m.UID,
		"uid_validity":    validity,
		"message_id":      m.MessageID,
		"from":            fromStr,
		"to":              toStrs,
		"subject":         m.Subject,
		"received_at":     recAt.Format(time.RFC3339),
	})
}

// enqueuePipeline 在保存点里为邮件管线入队：入队失败只记录日志，邮件到达与通知照常提交（M4：不阻塞投递）。
func (w *Watcher) enqueuePipeline(ctx context.Context, tx pgx.Tx, mb watchedMailbox, m webmail.MessageSummary, validity uint32) {
	if w.Pipeline == nil {
		return
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		if w.Logger != nil {
			w.Logger.Warn("inbound watcher: pipeline savepoint failed", zap.Int64("mailbox_id", mb.MailboxID), zap.Error(err))
		}
		return
	}
	arrival := pipeline.Arrival{TenantID: mb.TenantID, MailboxID: mb.MailboxID, Email: mb.Email, Folder: defaultFolder, UIDValidity: validity, Message: m}
	if err := w.Pipeline.EnqueueArrival(ctx, sp, arrival); err != nil {
		_ = sp.Rollback(ctx)
		if w.Logger != nil {
			w.Logger.Warn("inbound watcher: pipeline enqueue failed", zap.Int64("mailbox_id", mb.MailboxID), zap.Error(err))
		}
		return
	}
	if err := sp.Commit(ctx); err != nil && w.Logger != nil {
		w.Logger.Warn("inbound watcher: pipeline savepoint release failed", zap.Int64("mailbox_id", mb.MailboxID), zap.Error(err))
	}
}
