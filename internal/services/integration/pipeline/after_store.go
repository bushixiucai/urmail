package pipeline

import (
	"context"
	"encoding/json"
	"slices"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// AfterStoreHandler 把「邮件已落盘」通知投递给应用（message.after_store@1）。
//
// 语义：至少一次 + 幂等键。重试复用同一个 idempotency_key，应用据此去重；
// 失败退避重试，耗尽后进入死信；授权被撤销则取消任务。通知与邮件投递完全解耦——
// 入队发生在水位线事务内，但这里的任何失败都不会影响邮件或其它通知。
type AfterStoreHandler struct{ S *Service }

// Handle 实现 TaskHandler。
func (h *AfterStoreHandler) Handle(ctx context.Context, t Task) error {
	s := h.S
	var msg TaskMessage
	if err := json.Unmarshal(t.Payload, &msg); err != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	g, err := s.Auth.App(ctx, t.PluginID, StageAfterStore)
	if err != nil {
		return cancelUnauthorized(err)
	}
	// 授权以任务里的租户/邮箱为准，而不是载荷里的任何字段：载荷是核心自己写入的，但仍然不信任。
	if err := s.Auth.Mailbox(ctx, g, t.TenantID, t.MailboxID, contracts.ScopePipelineMailRead); err != nil {
		return cancelUnauthorized(err)
	}
	raw, ok := Declarations(g.Record.Manifest, plugingo.ProviderAfterStore)[t.Ref]
	if !ok {
		return &TaskError{Code: CodeNotAuthorized, Cancel: true}
	}
	var decl struct {
		IncludeSnippet bool     `json:"include_snippet"`
		Folders        []string `json:"folders"`
	}
	_ = json.Unmarshal(raw, &decl)
	if len(decl.Folders) > 0 && !slices.Contains(decl.Folders, msg.Folder) {
		return nil
	}
	if err := s.budgetDefer(ctx, g, KindAfterStore); err != nil {
		return err
	}

	m := msg.PipelineMessage
	m.MailboxID = t.MailboxID
	if decl.IncludeSnippet && slices.Contains(g.Record.ApprovedScopes, contracts.ScopePipelineSnippet) &&
		s.Auth.Mailbox(ctx, g, t.TenantID, t.MailboxID, contracts.ScopePipelineMailRead, contracts.ScopePipelineSnippet) == nil {
		m.Snippet = h.snippet(ctx, t, msg)
	}
	payload, err := json.Marshal(plugingo.AfterStoreRequest{IdempotencyKey: t.IdempotencyKey, Attempt: t.Attempt, Message: m})
	if err != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	_, err = s.callProvider(ctx, t.PluginID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
		Contract: plugingo.ProviderAfterStore, ID: t.Ref, Operation: "deliver", RequestID: t.IdempotencyKey,
		MailboxID: t.MailboxID, Payload: payload,
	})
	return err
}

// snippet 取摘要片段；任何失败都只是不带摘要，不影响通知本身。
func (h *AfterStoreHandler) snippet(ctx context.Context, t Task, msg TaskMessage) string {
	if h.S.Mail == nil {
		return ""
	}
	sess, err := h.S.Mail.Open(ctx, t.TenantID, t.MailboxID, msg.Email)
	if err != nil {
		return ""
	}
	defer func() { _ = sess.Close() }()
	text, err := sess.Snippet(ctx, msg.Folder, msg.UID, msg.UIDValidity)
	if err != nil {
		return ""
	}
	return text
}
