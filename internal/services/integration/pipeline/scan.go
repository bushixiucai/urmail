package pipeline

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// maxScanPayloadContent 限制一次扫描请求携带的附件内容总量。
const maxScanPayloadContent = 16 << 20

// ScanHandler 是 attachment.scan@1 的 deferred 模式：邮件落盘后异步扫描附件，
// 裁决 suspicious / infected 时把邮件移入垃圾邮件文件夹隔离（复用既有垃圾邮件流程）并记录发现。
//
// 内容外泄边界：
//   - 核心自己下载附件并计算 SHA256，应用默认只拿到文件名 / 类型 / 大小 / SHA256；
//   - 只有同时满足「清单声明 content=true」「scope attachment:scan_content 已被批准」
//     「管理员为该应用显式授予 content_granted」三项，才会带上内容（base64）；
//   - 按 (租户, 应用, sha256) 缓存裁决，缓存不跨租户。
type ScanHandler struct{ S *Service }

// Handle 实现 TaskHandler。
func (h *ScanHandler) Handle(ctx context.Context, t Task) error {
	s := h.S
	var msg TaskMessage
	if err := json.Unmarshal(t.Payload, &msg); err != nil {
		return &TaskError{Code: CodeInvalid, Permanent: true}
	}
	g, err := s.Auth.App(ctx, t.PluginID, StageAttachmentScan)
	if err != nil {
		return cancelUnauthorized(err)
	}
	if err := s.Auth.Mailbox(ctx, g, t.TenantID, t.MailboxID); err != nil {
		return cancelUnauthorized(err)
	}
	raw, ok := Declarations(g.Record.Manifest, plugingo.ProviderAttachmentScan)[t.Ref]
	if !ok || !declSupportsMode(raw, "deferred") {
		return &TaskError{Code: CodeNotAuthorized, Cancel: true}
	}
	var decl struct {
		MaxBytes int64 `json:"max_bytes"`
		Content  bool  `json:"content"`
	}
	_ = json.Unmarshal(raw, &decl)
	maxBytes := decl.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultScanMaxBytes
	}
	withContent := decl.Content && g.Settings.ContentGranted && slices.Contains(g.Record.ApprovedScopes, contracts.ScopeAttachmentContent)
	if s.Mail == nil {
		return &TaskError{Code: CodeMailAccess, Err: errors.New("mail access is not configured")}
	}
	sess, err := s.Mail.Open(ctx, t.TenantID, t.MailboxID, msg.Email)
	if err != nil {
		return &TaskError{Code: CodeMailAccess, Err: err}
	}
	defer func() { _ = sess.Close() }()
	atts, err := sess.Attachments(ctx, msg.Folder, msg.UID, msg.UIDValidity, maxBytes, withContent)
	if err != nil {
		if errors.Is(err, ErrMailIdentityChanged) {
			return &TaskError{Code: CodeInvalid, Cancel: true}
		}
		return &TaskError{Code: CodeMailAccess, Err: err}
	}
	if len(atts) == 0 {
		return nil
	}
	if err := s.budgetDefer(ctx, g, KindAttachmentScan); err != nil {
		return err
	}

	verdicts := map[string]plugingo.AttachmentVerdict{}
	var request []plugingo.HookAttachment
	budget := int64(maxScanPayloadContent)
	for _, a := range atts {
		if a.SHA256 == "" {
			continue // 超限：没有哈希，按 error 处理
		}
		if v, ok := h.cached(ctx, t, a.SHA256); ok {
			verdicts[a.SHA256] = v
			continue
		}
		if _, dup := verdicts[a.SHA256]; dup || slices.ContainsFunc(request, func(r plugingo.HookAttachment) bool { return r.SHA256 == a.SHA256 }) {
			continue
		}
		item := plugingo.HookAttachment{PartID: a.PartID, Filename: a.Filename, ContentType: a.ContentType, Size: a.Size, SHA256: a.SHA256}
		if withContent && a.Size <= budget {
			item.ContentBase64 = base64.StdEncoding.EncodeToString(a.Content)
			budget -= a.Size
		}
		request = append(request, item)
	}

	var callErr error
	if len(request) > 0 {
		payload, _ := json.Marshal(plugingo.AttachmentScanRequest{Mode: "deferred", Message: msg.PipelineMessage, Attachments: request})
		var data json.RawMessage
		data, callErr = s.callProvider(ctx, t.PluginID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
			Contract: plugingo.ProviderAttachmentScan, ID: t.Ref, Operation: "scan", RequestID: t.IdempotencyKey,
			MailboxID: t.MailboxID, Payload: payload,
		})
		if callErr == nil {
			var res plugingo.AttachmentScanResult
			if json.Unmarshal(data, &res) != nil {
				callErr = &TaskError{Code: CodeInvalid, Permanent: true}
			}
			for _, v := range res.Verdicts {
				verdicts[v.SHA256] = v
			}
		}
	}
	var te *TaskError
	_ = errors.As(callErr, &te)
	final := callErr != nil && (t.Attempt >= t.MaxAttempts || (te != nil && te.Permanent))
	if callErr != nil && !final {
		return callErr
	}

	quarantine := false
	for _, a := range atts {
		v, have := verdicts[a.SHA256]
		if a.SHA256 == "" || !have {
			v = plugingo.AttachmentVerdict{SHA256: a.SHA256, Verdict: plugingo.ScanVerdictError, Reason: "no verdict"}
		}
		switch v.Verdict {
		case plugingo.ScanVerdictClean:
			h.remember(ctx, t, v)
		case plugingo.ScanVerdictSuspicious, plugingo.ScanVerdictInfected:
			h.remember(ctx, t, v)
			quarantine = true
			h.finding(ctx, t, msg, a, v, "quarantined")
		default:
			// error / 未知裁决：fail closed 时隔离，fail open 时只记录。
			act := "none"
			if g.Settings.ScanFailMode == FailClosed {
				quarantine = true
				act = "quarantined"
			}
			if a.SHA256 != "" {
				h.finding(ctx, t, msg, a, plugingo.AttachmentVerdict{SHA256: a.SHA256, Verdict: plugingo.ScanVerdictError, Reason: v.Reason}, act)
			}
		}
	}
	if quarantine {
		if dest, qerr := sess.Quarantine(ctx, msg.Folder, msg.UID, msg.UIDValidity); qerr != nil {
			if !errors.Is(qerr, ErrMailIdentityChanged) {
				s.logger().Error("pipeline attachment quarantine failed", zap.String("plugin_id", t.PluginID), zap.Error(qerr))
				return &TaskError{Code: CodeMailAccess, Err: qerr}
			}
		} else {
			s.logger().Warn("pipeline attachment quarantined message", zap.Bool("audit", true),
				zap.String("plugin_id", t.PluginID), zap.Int64("tenant_id", t.TenantID), zap.Int64("mailbox_id", t.MailboxID), zap.String("folder", dest))
		}
	}
	return callErr
}

func (h *ScanHandler) cached(ctx context.Context, t Task, sha string) (plugingo.AttachmentVerdict, bool) {
	var v plugingo.AttachmentVerdict
	err := tenantTx(ctx, h.S.Pool, t.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT sha256, verdict, reason FROM integration.pipeline_scan_cache
			WHERE tenant_id=$1 AND plugin_id=$2 AND sha256=$3 AND expires_at > now()`, t.TenantID, t.PluginID, sha).
			Scan(&v.SHA256, &v.Verdict, &v.Reason)
	})
	return v, err == nil
}

func (h *ScanHandler) remember(ctx context.Context, t Task, v plugingo.AttachmentVerdict) {
	if v.SHA256 == "" {
		return
	}
	err := tenantTx(ctx, h.S.Pool, t.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO integration.pipeline_scan_cache (tenant_id, plugin_id, sha256, verdict, reason, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (tenant_id, plugin_id, sha256) DO UPDATE SET verdict=EXCLUDED.verdict, reason=EXCLUDED.reason,
				scanned_at=now(), expires_at=EXCLUDED.expires_at`,
			t.TenantID, t.PluginID, v.SHA256, v.Verdict, truncateBytes(v.Reason, 200), h.S.now().Add(ScanCacheTTL))
		return err
	})
	if err != nil {
		h.S.logger().Warn("pipeline scan cache write failed", zap.Error(err))
	}
}

func (h *ScanHandler) finding(ctx context.Context, t Task, msg TaskMessage, a ScannedAttachment, v plugingo.AttachmentVerdict, action string) {
	err := tenantTx(ctx, h.S.Pool, t.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO integration.pipeline_scan_findings
			(tenant_id, mailbox_id, plugin_id, message_key, filename, sha256, verdict, reason, action)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (tenant_id, mailbox_id, plugin_id, message_key, sha256) DO NOTHING`,
			t.TenantID, t.MailboxID, t.PluginID, truncateBytes(msg.MessageID, 255), a.Filename, v.SHA256, v.Verdict, truncateBytes(v.Reason, 200), action)
		return err
	})
	if err != nil {
		h.S.logger().Warn("pipeline scan finding write failed", zap.Error(err))
	}
}

// Finding 是控制台展示的扫描发现（不含附件内容）。
type Finding struct {
	ID        int64     `json:"id"`
	MailboxID int64     `json:"mailbox_id"`
	Filename  string    `json:"filename"`
	SHA256    string    `json:"sha256"`
	Verdict   string    `json:"verdict"`
	Reason    string    `json:"reason"`
	Action    string    `json:"action"`
	CreatedAt time.Time `json:"created_at"`
}

// RecentFindings 返回租户内某应用最近的扫描发现。
func (s *Service) RecentFindings(ctx context.Context, tenantID int64, pluginID string, limit int) ([]Finding, error) {
	out := []Finding{}
	err := tenantTx(ctx, s.Pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, mailbox_id, filename, sha256, verdict, reason, action, created_at
			FROM integration.pipeline_scan_findings WHERE tenant_id=$1 AND plugin_id=$2 ORDER BY id DESC LIMIT $3`, tenantID, pluginID, min(max(limit, 1), 200))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Finding
			if err := rows.Scan(&f.ID, &f.MailboxID, &f.Filename, &f.SHA256, &f.Verdict, &f.Reason, &f.Action, &f.CreatedAt); err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}
