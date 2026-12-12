package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/webmail"
)

// Arrival 是一封新到达收件箱的邮件（水位线推进事务里的一项）。
type Arrival struct {
	TenantID    int64
	MailboxID   int64
	Email       string
	Folder      string
	UIDValidity uint32
	Message     webmail.MessageSummary
}

// TaskMessage 是任务载荷里的邮件快照：只有元数据，没有正文，没有附件内容。
type TaskMessage struct {
	plugingo.PipelineMessage
	Email string `json:"email"`
}

func formatAddress(list []webmail.Address) string {
	if len(list) == 0 {
		return ""
	}
	return strings.TrimSpace(list[0].Email)
}

// BuildTaskMessage 把到达的邮件摘要转换成管线载荷。
func BuildTaskMessage(a Arrival) TaskMessage {
	m := a.Message
	to := make([]string, 0, len(m.To))
	for _, addr := range m.To {
		if e := strings.TrimSpace(addr.Email); e != "" {
			to = append(to, e)
		}
	}
	when := m.Date
	if when == nil {
		when = m.InternalDate
	}
	received := time.Now().UTC()
	if when != nil {
		received = when.UTC()
	}
	return TaskMessage{
		Email: a.Email,
		PipelineMessage: plugingo.PipelineMessage{
			MessageID:      MessageKey(m.MessageID, a.UIDValidity, m.UID),
			MailboxID:      a.MailboxID,
			Folder:         a.Folder,
			UID:            m.UID,
			UIDValidity:    a.UIDValidity,
			From:           formatAddress(m.From),
			To:             to,
			Subject:        truncateBytes(m.Subject, 500),
			ReceivedAt:     received.Format(time.RFC3339),
			Size:           m.Size,
			HasAttachments: m.HasAttachments,
			Flags:          m.Flags,
		},
	}
}

// Enqueuer 在到达事务内为一封邮件创建管线任务。它只做入队，不调用任何应用；失败由调用方
// 用保存点隔离，绝不能让邮件到达 / 通知失败。
type Enqueuer struct {
	Tasks    *TaskStore
	Settings SettingsStore
	Auth     *Authorizer
	Logger   *zap.Logger
}

// EnqueueArrival 实现 watcher.ArrivalSink。
func (e *Enqueuer) EnqueueArrival(ctx context.Context, tx pgx.Tx, a Arrival) error {
	if e == nil || e.Tasks == nil || e.Settings == nil || e.Auth == nil {
		return nil
	}
	msg := BuildTaskMessage(a)
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	key := DeliveryKey(a.MailboxID, a.Folder, a.UIDValidity, a.Message.UID, msg.MessageID)
	insert := func(kind, pluginID, ref string) error {
		_, err := e.Tasks.InsertTx(ctx, tx, Task{
			TenantID: a.TenantID, MailboxID: a.MailboxID, PluginID: pluginID, Kind: kind, Ref: ref,
			IdempotencyKey: IdempotencyKey(kind, a.TenantID, a.MailboxID, pluginID, ref, key), Payload: payload,
		})
		return err
	}

	// 1) after_store：每个已启用阶段、已授权的应用的每个声明各一个任务。
	apps, err := queryAllSettings(ctx, tx, StageAfterStore)
	if err != nil {
		return err
	}
	for _, st := range apps {
		g, err := e.Auth.App(ctx, st.PluginID, StageAfterStore)
		if err != nil {
			continue
		}
		if e.Auth.Mailbox(ctx, g, a.TenantID, a.MailboxID, "mail:read") != nil {
			continue
		}
		for id := range Declarations(g.Record.Manifest, plugingo.ProviderAfterStore) {
			if err := insert(KindAfterStore, st.PluginID, id); err != nil {
				return err
			}
		}
	}

	// 2) 规则：邮箱有启用的应用规则时才创建一个 rule_eval 任务。
	var hasRules bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.pipeline_rules
		WHERE tenant_id=$1 AND mailbox_id=$2 AND enabled)`, a.TenantID, a.MailboxID).Scan(&hasRules); err != nil {
		return err
	}
	if hasRules {
		if err := insert(KindRuleEval, "", ""); err != nil {
			return err
		}
	}

	// 3) 附件扫描（deferred）：只有带附件的邮件、启用了该阶段的应用。
	if msg.HasAttachments {
		scanners, err := queryAllSettings(ctx, tx, StageAttachmentScan)
		if err != nil {
			return err
		}
		for _, st := range scanners {
			g, err := e.Auth.App(ctx, st.PluginID, StageAttachmentScan)
			if err != nil || e.Auth.Mailbox(ctx, g, a.TenantID, a.MailboxID) != nil {
				continue
			}
			for id, raw := range Declarations(g.Record.Manifest, plugingo.ProviderAttachmentScan) {
				if !declSupportsMode(raw, "deferred") {
					continue
				}
				if err := insert(KindAttachmentScan, st.PluginID, id); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// declSupportsMode 判断 attachment.scan 声明是否支持某模式；未写 modes 时默认只支持 deferred。
func declSupportsMode(raw []byte, mode string) bool {
	var d struct {
		Modes []string `json:"modes"`
	}
	_ = json.Unmarshal(raw, &d)
	if len(d.Modes) == 0 {
		return mode == "deferred"
	}
	for _, m := range d.Modes {
		if m == mode {
			return true
		}
	}
	return false
}
