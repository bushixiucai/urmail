package appext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 自定义事件（EX-14、EX-28）：应用在清单 events_published[] 声明，经 core:broker@1 publish 或核心内部的
// PublishPluginEvent 发布到事务性 outbox（事件 ID 即 outbox 的 event_type）；订阅方沿用既有的
// plugin_event_subscriptions → plugin_event_deliveries 管线投递，并在每次投递前（含重试）复核授权。

// MaxEventPayloadBytes 是自定义事件载荷（data）的上限。
const MaxEventPayloadBytes = 64 << 10

// EventSubject 是自定义事件的主体：mailbox（带邮箱 ID）或 admin。
type EventSubject struct {
	Kind      string `json:"kind"`
	MailboxID int64  `json:"mailbox_id,omitempty"`
}

// EventEnvelope 是自定义事件写入 outbox 的载荷，也是订阅方 on_event 收到的 payload。
// 发布者（publisher）、主体（subject）与深度（depth）由核心填写，应用只提供 data。
type EventEnvelope struct {
	Event     string          `json:"event"`
	Publisher string          `json:"publisher"`
	Subject   EventSubject    `json:"subject"`
	Depth     int             `json:"depth"`
	Data      json.RawMessage `json:"data"`
}

// ResolvePublication 校验一次发布并返回完整事件 ID 与要写入 outbox 的信封。纯函数。
//
// 拒绝：他人命名空间（NAMESPACE_VIOLATION）、核心事件或未在 events_published 声明的事件
// （EVENT_NOT_DECLARED）、主体与声明不符、载荷过大 / 不满足声明的 JSON Schema、调用链过深。
func ResolvePublication(pluginID string, m plugin.Manifest, eventName string, subject EventSubject, data json.RawMessage, depth int) (string, EventEnvelope, error) {
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		return "", EventEnvelope{}, NewError(CodeInvalidRequest, "event is required")
	}
	if depth < 0 {
		depth = 0
	}
	if depth+1 > MaxCallDepth {
		return "", EventEnvelope{}, NewError(CodeDepthExceeded, "event chain would exceed depth %d", MaxCallDepth)
	}
	if contracts.IsExtensionEventID(eventName) && !contracts.HasEventNamespace(eventName, pluginID) {
		return "", EventEnvelope{}, NewError(CodeNamespaceViolation, "event %q is outside this application's namespace", eventName)
	}
	declared, id, ok := findPublishedEvent(pluginID, m, eventName)
	if !ok {
		return "", EventEnvelope{}, NewError(CodeEventNotDeclared, "event %q is not declared in events_published", eventName)
	}
	switch declared.Subject {
	case contracts.EventSubjectMailbox:
		if subject.Kind != contracts.EventSubjectMailbox || subject.MailboxID <= 0 {
			return "", EventEnvelope{}, NewError(CodeSubjectInvalid, "event %q requires a mailbox subject", id)
		}
	case contracts.EventSubjectAdmin:
		if subject.Kind != contracts.EventSubjectAdmin || subject.MailboxID != 0 {
			return "", EventEnvelope{}, NewError(CodeSubjectInvalid, "event %q has an admin subject", id)
		}
	default:
		return "", EventEnvelope{}, NewError(CodeSubjectInvalid, "event %q has an unknown subject", id)
	}
	data = json.RawMessage(bytes.TrimSpace(data))
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	if !json.Valid(data) {
		return "", EventEnvelope{}, NewError(CodePayloadInvalid, "payload must be valid JSON")
	}
	if len(data) > MaxEventPayloadBytes {
		return "", EventEnvelope{}, NewError(CodePayloadTooLarge, "payload exceeds %d bytes", MaxEventPayloadBytes)
	}
	if len(bytes.TrimSpace(declared.Schema)) > 0 {
		if err := contracts.ValidateAgainstSchema(declared.Schema, data); err != nil {
			// 错误文本可能引用载荷中的值，只返回稳定码。
			return "", EventEnvelope{}, NewError(CodePayloadInvalid, "payload does not satisfy the declared schema")
		}
	}
	return id, EventEnvelope{Event: id, Publisher: pluginID, Subject: subject, Depth: depth + 1, Data: data}, nil
}

// findPublishedEvent 在清单中按完整 ID 或事件名（不含 plugin.<app>. 前缀与 .vN 后缀）查找声明。
// 同名事件有多个版本时，事件名有歧义，必须使用完整 ID。
func findPublishedEvent(pluginID string, m plugin.Manifest, name string) (contracts.PublishedEvent, string, bool) {
	var (
		found   contracts.PublishedEvent
		foundID string
		matches int
	)
	prefix := "plugin." + pluginID + "."
	for _, e := range m.EventsPublished {
		id, err := contracts.ResolvePublishedEventID(pluginID, e)
		if err != nil {
			continue
		}
		if name == id {
			return e, id, true
		}
		if contracts.IsExtensionEventID(name) {
			continue
		}
		bare := strings.TrimPrefix(id, prefix)
		if i := strings.LastIndex(bare, ".v"); i > 0 {
			bare = bare[:i]
		}
		if bare == name {
			found, foundID = e, id
			matches++
		}
	}
	if matches == 1 {
		return found, foundID, true
	}
	return contracts.PublishedEvent{}, "", false
}

// PublishPluginEvent 在调用方事务 tx 中把应用 pluginID 的自定义事件写入 outbox，返回 outbox 事件 ID。
// 调用方负责先完成主体授权（成员委托 / 应用启用范围）；投递前核心还会对订阅方与发布方的启用范围
// 再复核一次。eventName 可以是 events_published 声明的事件名或完整事件 ID。
//
// 调用链深度为 0；在事件 / 任务 / 能力调用的处理过程中发布请使用 PublishPluginEventAtDepth。
func PublishPluginEvent(ctx context.Context, tx pgx.Tx, pluginID, eventName string, subject EventSubject, payload json.RawMessage) (int64, error) {
	id, _, err := PublishPluginEventAtDepth(ctx, tx, pluginID, eventName, subject, payload, 0)
	return id, err
}

// PublishPluginEventAtDepth 与 PublishPluginEvent 相同，但带入当前调用链深度（防止 事件 → 事件 的无限广播）。
// 返回 outbox 事件 ID 与完整的自定义事件 ID。
func PublishPluginEventAtDepth(ctx context.Context, tx pgx.Tx, pluginID, eventName string, subject EventSubject, payload json.RawMessage, depth int) (int64, string, error) {
	var (
		manifestRaw   []byte
		approved, on  bool
		status        string
		activeVersion string
	)
	err := tx.QueryRow(ctx, `SELECT manifest, approved_by_operator, enabled,
		COALESCE(NULLIF(status, ''), CASE WHEN enabled THEN 'running' ELSE 'stopped' END), COALESCE(active_version, '')
		FROM integration.plugins WHERE id = $1`, pluginID).Scan(&manifestRaw, &approved, &on, &status, &activeVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", NewError(CodeNotFound, "application %q not found", pluginID)
	}
	if err != nil {
		return 0, "", err
	}
	var m plugin.Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		return 0, "", NewError(CodeInternal, "application manifest is unreadable")
	}
	if m.SchemaVersion != contracts.AppPlatformManifestVersion || !approved || !on || !statusServes(status, activeVersion) {
		return 0, "", NewError(CodeAccessDenied, "application is not allowed to publish events")
	}
	id, env, err := ResolvePublication(pluginID, m, eventName, subject, payload, depth)
	if err != nil {
		return 0, "", err
	}
	outboxID, err := outbox.NewPublisher().PublishTx(ctx, tx, plugin.BuiltinTenantID, id, env)
	if err != nil {
		return 0, "", err
	}
	return outboxID, id, nil
}

// statusServes 判断应用状态是否仍在对外提供服务（运行 / 降级 / 等待重新批准但仍有活动版本）。
func statusServes(status, activeVersion string) bool {
	switch status {
	case plugin.StatusRunning, plugin.StatusDegraded:
		return true
	case plugin.StatusPendingReapproval:
		return activeVersion != ""
	default:
		return false
	}
}

// EventAuthorizer 在每次投递前（含重试）按当前状态复核订阅方的授权。
type EventAuthorizer struct {
	Plugins PluginSource
	Access  AccessChecker
}

// AuthorizeDelivery 判断是否允许把自定义事件投递给订阅方 subscriber。
//
// 全部条件满足才放行（任何一项不满足 → 拒绝，且不重试）：
//  1. 信封自洽：event 与投递的事件类型一致，发布者与事件 ID 的命名空间一致（防止伪造他人命名空间）；
//  2. 发布方存在、已批准、启用、在 events_published 中声明了该事件且主体种类一致；
//  3. 订阅方已批准、启用、已在 providers.event_subscriptions 声明该事件（由调用方的 DeclaredEvents 检查保证）；
//  4. mailbox 主体：订阅方与发布方当前都对该邮箱启用（audience / 域范围 / 应用运行），被撤权或移出范围的邮箱不再收到事件；
//     admin 主体：订阅方的域范围为 all 且已批准 ops:read。
func (a *EventAuthorizer) AuthorizeDelivery(ctx context.Context, subscriber plugin.PluginRecord, tenantID int64, eventType string, payload []byte) (bool, error) {
	if !contracts.IsExtensionEventID(eventType) {
		return false, nil
	}
	if subscriber.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion || !subscriber.ApprovedByOperator || !subscriber.Enabled ||
		!statusServes(subscriber.Status, subscriber.ActiveVersion) {
		return false, nil
	}
	var env EventEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return false, nil
	}
	if env.Event != eventType || env.Publisher == "" || !contracts.HasEventNamespace(eventType, env.Publisher) {
		return false, nil
	}
	publisher, err := a.Plugins.GetPlugin(ctx, env.Publisher)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if publisher.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion || !publisher.ApprovedByOperator || !publisher.Enabled ||
		!statusServes(publisher.Status, publisher.ActiveVersion) {
		return false, nil
	}
	declared, _, ok := findPublishedEvent(publisher.ID, publisher.Manifest, eventType)
	if !ok || declared.Subject != env.Subject.Kind {
		return false, nil
	}
	tenant := max(tenantID, 1)
	switch env.Subject.Kind {
	case contracts.EventSubjectMailbox:
		if env.Subject.MailboxID <= 0 {
			return false, nil
		}
		for _, id := range []string{subscriber.ID, publisher.ID} {
			enabled, err := a.Access.IsEnabled(ctx, plugin.AppPlugin, id, tenant, env.Subject.MailboxID)
			if err != nil {
				return false, err
			}
			if !enabled {
				return false, nil
			}
		}
		return true, nil
	case contracts.EventSubjectAdmin:
		return subscriber.DomainScope == "all" && slices.Contains(subscriber.ApprovedScopes, "ops:read"), nil
	default:
		return false, nil
	}
}

// DeliveryActivity 由一次自定义事件投递尝试构造 event_deliver 运行记录（EX-28）。
//
// 归属：plugin_id 是发布方（运行面板里为「向外」），target_plugin_id 是订阅方（订阅方侧为「收到」）；
// 主体邮箱与调用链深度取自信封元数据。记录只含元数据与载荷字节数，绝不含 data 内容。
// 信封不自洽（无法解析、事件 ID 与发布者命名空间不符、非自定义事件）时返回 ok=false，不记录。
func DeliveryActivity(tenantID int64, subscriberID, eventType string, payload []byte, outcome string, took time.Duration) (Activity, bool) {
	if !contracts.IsExtensionEventID(eventType) || subscriberID == "" {
		return Activity{}, false
	}
	// 只解析信封元数据；Data 字段不在此结构里，不会被保留。
	var env struct {
		Event     string       `json:"event"`
		Publisher string       `json:"publisher"`
		Subject   EventSubject `json:"subject"`
		Depth     int          `json:"depth"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return Activity{}, false
	}
	if env.Event != eventType || env.Publisher == "" || !contracts.HasEventNamespace(eventType, env.Publisher) {
		return Activity{}, false
	}
	if outcome == "" {
		outcome = CodeInternal
	}
	return Activity{
		TenantID: max(tenantID, 1), Kind: ActivityEventDeliver, PluginID: env.Publisher, TargetPluginID: subscriberID,
		Subject: eventType, MailboxID: env.Subject.MailboxID, Depth: env.Depth,
		Outcome: outcome, Duration: took, Bytes: len(payload),
	}, true
}
