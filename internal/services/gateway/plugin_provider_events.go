package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
)

// authorizeProviderEvent runs against current state just before delivery,
// including retries that were originally authorized under an older policy.
func (s *pgPluginDeliveryStore) authorizeProviderEvent(ctx context.Context, delivery webhook.PluginDelivery) (bool, error) {
	record, err := plugin.NewPGStore(s.pool).GetPlugin(ctx, delivery.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !record.Enabled || !record.ApprovedByOperator || !slices.Contains(record.Manifest.DeclaredEvents(), delivery.EventType) {
		return false, nil
	}
	if record.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion {
		return !delivery.ProviderOnly, nil
	}
	if contracts.IsExtensionEventID(delivery.EventType) {
		// 自定义事件（M1-C）：每次投递前（含重试）按当前状态复核发布方 / 订阅方与邮箱启用范围。
		ext := pluginExtFor(s.pool, nil)
		if ext == nil {
			return false, nil
		}
		return ext.events.AuthorizeDelivery(ctx, record, delivery.TenantID, delivery.EventType, delivery.Payload)
	}
	var meta struct {
		MailboxID      int64     `json:"mailbox_id"`
		UserID         int64     `json:"user_id"`
		ChallengeID    string    `json:"challenge_id"`
		ChallengeToken string    `json:"challenge_token"`
		TargetPluginID string    `json:"target_plugin_id"`
		ExpiresAt      time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(delivery.Payload, &meta); err != nil {
		return false, nil
	}
	if delivery.EventType == "auth.login_challenge.v1" {
		if meta.TargetPluginID != delivery.PluginID || !time.Now().Before(meta.ExpiresAt) ||
			!slices.Contains(record.Manifest.Provides, "approval.channel@1") ||
			!slices.Contains(record.ApprovedScopes, "auth:challenge:respond") {
			return false, nil
		}
		// Approval bindings are independent of Workspace member grants. A response,
		// rotated token, expiration or removed link cancels delayed challenges.
		hash := sha256.Sum256([]byte(meta.ChallengeToken))
		var active bool
		err = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.approval_challenges c
			JOIN identity.approval_challenge_tokens t ON t.challenge_id=c.id AND t.plugin_id=$3
			WHERE c.id=$1 AND c.user_id=$2 AND c.status='pending' AND c.expires_at>now() AND t.token_hash=$4
			AND EXISTS(SELECT 1 FROM integration.plugin_account_links l WHERE l.user_id=c.user_id AND l.plugin_id=t.plugin_id
				AND l.revoked_at IS NULL AND 'auth:challenge:respond'=ANY(l.delegated_scopes)))`,
			meta.ChallengeID, meta.UserID, delivery.PluginID, hex.EncodeToString(hash[:])).Scan(&active)
		return active, err
	}
	scope, builtinApp := providerEventMailboxScope(delivery.EventType)
	if scope == "" {
		switch delivery.EventType {
		case "auth.login_failed_anomaly.v1", "domain.dns_error.v1", "quota.warning.v1", "bounce_rate.high.v1", "backup.failed.v1":
			return record.DomainScope == "all" && slices.Contains(record.ApprovedScopes, "ops:read"), nil
		default:
			return false, nil
		}
	}
	if meta.MailboxID <= 0 || !slices.Contains(record.ApprovedScopes, scope) {
		return false, nil
	}
	access := plugin.NewPGWorkspaceAccessStore(s.pool)
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, delivery.PluginID, delivery.TenantID, meta.MailboxID)
	if err != nil || !enabled {
		return false, err
	}
	if builtinApp != "" {
		enabled, err := access.IsEnabled(ctx, plugin.AppBuiltin, builtinApp, delivery.TenantID, meta.MailboxID)
		if err != nil || !enabled {
			return false, err
		}
	}
	granted, err := access.HasDelegatedScopes(ctx, delivery.TenantID, meta.MailboxID, delivery.PluginID, []string{scope})
	if err != nil || !granted {
		return false, err
	}
	if record.Manifest.AccountLinking != nil && *record.Manifest.AccountLinking {
		var linked bool
		err = s.pool.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM integration.plugin_account_links
			WHERE tenant_id=$1 AND mailbox_id=$2 AND plugin_id=$3
			  AND revoked_at IS NULL AND $4=ANY(delegated_scopes))`,
			delivery.TenantID, meta.MailboxID, delivery.PluginID, scope).Scan(&linked)
		if err != nil || !linked {
			return false, err
		}
	}
	return true, nil
}

// recordEventDelivery 是 PluginDispatcher.OnAttempt：为自定义事件的每次投递尝试（成功 / 失败）
// 写一条 event_deliver 运行记录，驱动控制台运行状态面板的「事件投递」计数。
// 只记元数据（发布方 / 订阅方 / 事件 ID / 结果码 / 耗时 / 字节数），不含载荷；内置事件不记录。
func (s *pgPluginDeliveryStore) recordEventDelivery(ctx context.Context, delivery webhook.PluginDelivery, attempt webhook.PluginDeliveryAttempt) {
	if !contracts.IsExtensionEventID(delivery.EventType) {
		return
	}
	ext := pluginExtFor(s.pool, nil)
	if ext == nil || ext.activity == nil {
		return
	}
	if a, ok := appext.DeliveryActivity(delivery.TenantID, delivery.PluginID, delivery.EventType, delivery.Payload, attempt.Outcome, attempt.Duration); ok {
		ext.activity.Record(ctx, a)
	}
}

func providerEventMailboxScope(event string) (scope, builtinApp string) {
	switch event {
	case "message.received.v1", "message.sent.v1", "message.bounced.v1":
		return "mail:read", "mail"
	case "calendar.event.created.v1", "calendar.event.updated.v1":
		return "calendar:read", "calendar"
	case "contact.updated.v1":
		return "contacts:read", "contacts"
	case "task.created.v1", "task.completed.v1":
		return "tasks:read", "tasks"
	case "note.updated.v1":
		return "notes:read", "notes"
	default:
		return "", ""
	}
}
