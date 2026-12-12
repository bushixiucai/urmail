package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// Keep generated display metadata below the notification envelope limit even
// for unusual MIME headers. Truncation always preserves UTF-8 boundaries.
func notificationHeader(s string) string {
	if len(s) <= 1024 {
		return s
	}
	end := 1024
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

type notificationResource struct {
	ResourceID int64      `json:"resource_id,omitempty"`
	SpaceID    int64      `json:"space_id,omitempty"`
	CommentID  int64      `json:"comment_id,omitempty"`
	DueAt      *time.Time `json:"due_at,omitempty"`
}

func (s Notifications) resourceVisible(ctx context.Context, tenantID, mailboxID int64, n Notification) (bool, error) {
	if n.SourceApp != "core:tasks" && n.SourceApp != "core:notes" {
		return true, nil
	}
	var resource notificationResource
	if err := json.Unmarshal(n.Params, &resource); err != nil {
		return false, err
	}
	if resource.ResourceID == 0 {
		return true, nil
	}
	st := NewPGStore(s.Pool.Pool)
	svc := NewService(st)
	var err error
	switch n.SourceApp {
	case "core:tasks":
		task, getErr := st.GetTask(ctx, tenantID, resource.ResourceID)
		err = getErr
		if err == nil {
			recipient := task.CreatorMailboxID
			if task.AssigneeMailboxID != nil {
				recipient = *task.AssigneeMailboxID
			}
			if recipient != mailboxID {
				return false, nil
			}
			if n.TypeID == "task.due" && (task.DueAt == nil || resource.DueAt == nil || !task.DueAt.Equal(*resource.DueAt) || task.Status == TaskStatusDone || task.Status == TaskStatusArchived) {
				return false, nil
			}
			err = svc.authorizeScope(ctx, tenantID, mailboxID, task.ScopeType, task.ScopeID, task.CreatorMailboxID)
		}
	case "core:notes":
		_, err = svc.GetNote(ctx, tenantID, mailboxID, resource.ResourceID)
		if err == nil && resource.CommentID > 0 {
			_, err = st.GetComment(ctx, tenantID, resource.ResourceID, resource.CommentID)
		}
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrForbidden) {
		return false, nil
	}
	return err == nil, err
}

// ConsumeEvent converts core events to member notifications. Internal jobs never
// leave the core outbox relay. Delivery retries reuse a stable event identity.
func (s Notifications) ConsumeEvent(ctx context.Context, ev outbox.Event) error {
	var m struct {
		notificationResource
		From        string   `json:"from"`
		Subject     string   `json:"subject"`
		MailboxID   int64    `json:"mailbox_id"`
		Folder      string   `json:"folder"`
		UID         uint32   `json:"uid"`
		UIDValidity uint32   `json:"uid_validity"`
		Email       string   `json:"email"`
		Attendees   []string `json:"attendees"`
		CalendarUID string   `json:"calendar_uid"`
		Organizer   string   `json:"organizer"`
	}
	n := NewNotification{EventKey: strconv.FormatInt(ev.ID, 10)}
	switch ev.EventType {
	case "workspace.notification.mail_received", "message.received.v1", "workspace.notification.task_assigned", "workspace.notification.task_due", "workspace.notification.note_comment", "workspace.notification.calendar_invitation", "auth.login_failed_anomaly.v1":
	case "workspace.notification.sync.notify_failed", "workspace.notification.sync.notify_uncertain", "workspace.notification.sync.scheduling_locked", "workspace.notification.sync.scheduling_unverified":
		return s.consumeSyncSchedEvent(ctx, ev)
	default:
		return nil
	}
	if err := json.Unmarshal(ev.Payload, &m); err != nil {
		return err
	}
	tenantID := ev.TenantID
	switch ev.EventType {
	case "workspace.notification.mail_received", "message.received.v1":
		if m.UID == 0 || m.UIDValidity == 0 || m.Folder == "" {
			return nil
		}
		n.SourceApp, n.TypeID = "core:mail", "mail.received"
		n.SuppressInApp = true
		folder := webmail.EncodeFolderName(m.Folder)
		n.EventKey = fmt.Sprintf("%s/%d/%d", folder, m.UIDValidity, m.UID)
		n.Link = "/workspace/mail/read?" + url.Values{"folder": {folder}, "uid": {fmt.Sprint(m.UID)}, "uid_validity": {fmt.Sprint(m.UIDValidity)}}.Encode()
		n.Params, _ = json.Marshal(map[string]any{"folder": m.Folder, "uid": m.UID, "uid_validity": m.UIDValidity, "from": notificationHeader(m.From), "subject": notificationHeader(m.Subject)})
	case "workspace.notification.task_assigned", "workspace.notification.task_due", "workspace.notification.note_comment":
		n.SourceApp, n.TypeID = "core:tasks", "task.assigned"
		n.Link = fmt.Sprintf("/workspace/tasks?task=%d", m.ResourceID)
		if ev.EventType == "workspace.notification.task_due" {
			n.TypeID = "task.due"
			if m.DueAt == nil {
				return nil
			}
			n.EventKey = fmt.Sprintf("%d/%s", m.ResourceID, m.DueAt.UTC().Format(time.RFC3339Nano))
		}
		if ev.EventType == "workspace.notification.note_comment" {
			n.SourceApp, n.TypeID = "core:notes", "note.comment"
			n.Link = fmt.Sprintf("/workspace/notes?note=%d&space=%d", m.ResourceID, m.SpaceID)
		}
		n.Params, _ = json.Marshal(m.notificationResource)
		ok, err := s.resourceVisible(ctx, tenantID, m.MailboxID, Notification{SourceApp: n.SourceApp, TypeID: n.TypeID, Params: n.Params})
		if err != nil || !ok {
			return err
		}
	case "workspace.notification.calendar_invitation":
		n.SourceApp, n.TypeID, n.Link = "core:calendar", "calendar.invitation", "/workspace/calendar"
		n.TitleKey = "workspace.notifications.calendar.invitation"
		for _, address := range m.Attendees {
			var mailbox, tenant int64
			var id *int64
			var starts *time.Time
			err := s.Pool.QueryRow(ctx, `SELECT m.id,m.tenant_id,e.id,e.starts_at FROM public.mailboxes m
				LEFT JOIN LATERAL (SELECT id,starts_at FROM public.mailbox_events
				  WHERE tenant_id=m.tenant_id AND mailbox_id=m.id AND uid=$2 AND $2<>'' AND organizer=$3 AND $3<>''
					AND deleted_at IS NULL ORDER BY id LIMIT 1) e ON true
				WHERE m.address=$1 AND m.status='active'`, strings.ToLower(strings.TrimSpace(address)), m.CalendarUID, m.Organizer).Scan(&mailbox, &tenant, &id, &starts)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			notice := n
			if id != nil && starts != nil {
				notice.Link = fmt.Sprintf("/workspace/calendar?event=%d&date=%s", *id, starts.UTC().Format(time.DateOnly))
			}
			if _, err = s.Create(ctx, tenant, mailbox, notice); err != nil && !errors.Is(err, ErrForbidden) {
				return err
			}
		}
		return nil
	case "auth.login_failed_anomaly.v1":
		// Global unknown-user alerts are resolved only to an exact active local mailbox.
		err := s.Pool.QueryRow(ctx, `SELECT id,tenant_id FROM public.mailboxes WHERE address=$1 AND status='active' AND ($2::bigint=0 OR tenant_id=$2)`, m.Email, tenantID).Scan(&m.MailboxID, &tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		n.SourceApp, n.TypeID = "core:security", "security.alert"
		n.Link = "/workspace/notifications"
	}
	if m.MailboxID <= 0 || tenantID <= 0 {
		return nil
	}
	n.TitleKey = "workspace.notifications." + n.TypeID
	_, err := s.Create(ctx, tenantID, m.MailboxID, n)
	if errors.Is(err, ErrForbidden) {
		return nil
	}
	return err
}

// consumeSyncSchedEvent 把 M5 调度闸（sync/sched）的告警事件转成成员通知。载荷只含链路 id、计数与锁因枚举，
// 不含参会人地址 / 日程内容；事件 id 作为稳定去重键，重试不会重复通知。
func (s Notifications) consumeSyncSchedEvent(ctx context.Context, ev outbox.Event) error {
	var m struct {
		MailboxID int64  `json:"mailbox_id"`
		SourceID  int64  `json:"source_id"`
		Failed    int    `json:"failed"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(ev.Payload, &m); err != nil {
		return err
	}
	if m.MailboxID <= 0 || ev.TenantID <= 0 {
		return nil
	}
	typeID := strings.TrimPrefix(ev.EventType, "workspace.notification.")
	params, _ := json.Marshal(map[string]any{"source_id": m.SourceID, "failed": m.Failed, "reason": notificationHeader(m.Reason)})
	_, err := s.Create(ctx, ev.TenantID, m.MailboxID, NewNotification{
		SourceApp: "core:calendar", TypeID: typeID, EventKey: strconv.FormatInt(ev.ID, 10),
		TitleKey: "workspace.notification." + typeID, Link: "/workspace/calendar", Params: params,
	})
	if errors.Is(err, ErrForbidden) {
		return nil
	}
	return err
}
