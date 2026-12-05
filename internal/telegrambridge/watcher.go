package telegrambridge

import (
	"context"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/webmail"
)

const DefaultWatchInterval = 15 * time.Second

// Watcher polls active bound mailboxes via IMAP every 15s and emits
// metadata-only message.received.v1 events into integration.outbox_events.
type Watcher struct {
	Store    *Store
	Dialer   webmail.Dialer
	Secrets  SecretsBox
	Logger   *zap.Logger
	Interval time.Duration
}

// Run starts the background polling loop until ctx is canceled.
func (w *Watcher) Run(ctx context.Context) {
	if w == nil || w.Store == nil || w.Dialer == nil {
		return
	}
	interval := w.Interval
	if interval <= 0 {
		interval = DefaultWatchInterval
	}
	logger := w.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		w.PollOnce(ctx, logger)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// PollOnce runs one polling pass across all active bound mailboxes.
func (w *Watcher) PollOnce(ctx context.Context, logger *zap.Logger) {
	if w == nil || w.Store == nil || w.Dialer == nil {
		return
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	rt, err := w.Store.GetRuntimeConfig(ctx)
	if err != nil || !rt.Enabled {
		return
	}
	bindings, err := w.Store.ListActiveWatcherMailboxes(ctx)
	if err != nil {
		logger.Warn("telegram watcher list active mailboxes failed", zap.Error(err))
		return
	}
	for _, b := range bindings {
		if ctx.Err() != nil {
			return
		}
		w.pollMailbox(ctx, b, logger)
	}
}

func (w *Watcher) pollMailbox(ctx context.Context, b MailboxBinding, logger *zap.Logger) {
	if w.Secrets == nil || strings.TrimSpace(b.SealedMailSecret) == "" {
		return
	}
	secret, err := w.Secrets.DecryptString(b.SealedMailSecret)
	if err != nil || strings.TrimSpace(secret) == "" {
		return
	}
	client, err := w.Dialer.Dial(ctx, b.MailboxAddress, secret)
	if err != nil {
		logger.Debug("telegram watcher IMAP dial failed", zap.Int64("mailbox_id", b.MailboxID), zap.Error(err))
		return
	}
	defer func() { _ = client.Close() }()

	folders, err := client.ListFolders(ctx)
	if err != nil {
		return
	}
	folderFlags := make(map[string][]string, len(folders))
	for _, f := range folders {
		folderFlags[strings.ToLower(f.Name)] = f.Flags
	}

	targets := []string{"INBOX"}
	seen := map[string]struct{}{"inbox": {}}
	for _, f := range b.Filters.Folders {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		targets = append(targets, trimmed)
	}

	for _, folder := range targets {
		flags := folderFlags[strings.ToLower(folder)]
		if IsExcludedFolder(folder, flags) {
			continue
		}
		w.pollFolder(ctx, client, b, folder, logger)
	}
}

func (w *Watcher) pollFolder(ctx context.Context, client webmail.Client, b MailboxBinding, folder string, logger *zap.Logger) {
	res, err := client.ListMessages(ctx, folder, webmail.ListOpts{Limit: 50, SortBy: "arrival", SortDesc: true})
	if err != nil {
		return
	}
	uidValidity := int64(res.UIDValidity)
	var maxUID int64
	for _, m := range res.Messages {
		if int64(m.UID) > maxUID {
			maxUID = int64(m.UID)
		}
	}

	wm, err := w.Store.GetUIDWatermark(ctx, b.TenantID, b.MailboxID, folder)
	if err != nil {
		return
	}
	// First sight of (mailbox_id, folder, uid_validity): anchor last_uid to current max UID without emitting events.
	if wm == nil || wm.UIDValidity != uidValidity {
		_ = w.Store.UpsertUIDWatermark(ctx, b.TenantID, b.MailboxID, folder, uidValidity, maxUID)
		return
	}

	if maxUID <= wm.LastUID {
		return
	}

	// Process new UIDs in ascending order.
	var newMsgs []webmail.MessageSummary
	for _, m := range res.Messages {
		if int64(m.UID) > wm.LastUID {
			newMsgs = append(newMsgs, m)
		}
	}
	// Reverse to ascending UID order (ListMessages returns descending).
	for i, j := 0, len(newMsgs)-1; i < j; i, j = i+1, j-1 {
		newMsgs[i], newMsgs[j] = newMsgs[j], newMsgs[i]
	}

	highestEmitted := wm.LastUID
	for _, summary := range newMsgs {
		if int64(summary.UID) > highestEmitted {
			highestEmitted = int64(summary.UID)
		}
		if !senderMatchesFilter(summary.From, b.Filters.Senders) {
			continue
		}
		msg, err := client.GetMessage(ctx, folder, summary.UID)
		if err != nil || msg == nil {
			continue
		}
		payload := BuildMessageReceivedPayload(b, folder, msg)
		if err := w.Store.EmitOutboxEvent(ctx, b.TenantID, "message.received.v1", payload); err != nil {
			logger.Warn("telegram watcher emit outbox event failed", zap.Error(err))
		}
	}

	if highestEmitted > wm.LastUID {
		_ = w.Store.UpsertUIDWatermark(ctx, b.TenantID, b.MailboxID, folder, uidValidity, highestEmitted)
	}
}

func senderMatchesFilter(from []webmail.Address, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, addr := range from {
		email := strings.ToLower(strings.TrimSpace(addr.Email))
		if email == "" {
			continue
		}
		for _, pattern := range allowed {
			p := strings.ToLower(strings.TrimSpace(pattern))
			if p == "" {
				continue
			}
			if strings.HasPrefix(p, "@") {
				if strings.HasSuffix(email, p) {
					return true
				}
			} else if email == p {
				return true
			}
		}
	}
	return false
}
