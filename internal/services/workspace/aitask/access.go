package aitask

import (
	"context"
	"strconv"
	"strings"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// NativeMessage creates the same source identity for workspace and channel callers.
func NativeMessage(folder string, uid, validity uint32) Message {
	if strings.EqualFold(folder, "INBOX") {
		folder = "INBOX"
	}
	return Message{Source: "imap", Account: "native", Folder: folder, NativeID: strconv.FormatUint(uint64(uid), 10), Version: strconv.FormatUint(uint64(validity), 10)}
}

// MailboxAccess supplies the current audience and mailbox delegation for a task.
type MailboxAccess interface {
	IsEnabled(context.Context, string, string, int64, int64) (bool, error)
	HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error)
}

// NewMailboxService assumes the entry point proved source ownership with a
// mailbox-bound IMAP read. Both member and channel callers share the remaining checks.
func NewMailboxService(pool *db.Pool, p Provider, access MailboxAccess) *Service {
	return New(pool, p, func(ctx context.Context, who Owner, app, task string, _ *Message) (bool, error) {
		if access == nil {
			return false, ErrDenied
		}
		if app == "" {
			return true, nil
		}
		ok, e := access.IsEnabled(ctx, plugin.AppAITask, task, who.TenantID, who.MailboxID)
		if !ok || e != nil {
			return ok, e
		}
		ok, e = access.IsEnabled(ctx, plugin.AppPlugin, app, who.TenantID, who.MailboxID)
		if !ok || e != nil {
			return ok, e
		}
		return access.HasDelegatedScopes(ctx, who.TenantID, who.MailboxID, app, []string{"mail:read"})
	})
}
