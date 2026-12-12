package pluginapi

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 审计动作后缀。动作形如 workspace.tasks.create；被拒绝的调用追加 .denied。
const auditActionPrefix = "workspace."

// ActorKind 标注审计行的行为主体。
const (
	ActorMember = "member" // 成员委托或应用发起：on_behalf_of 为成员邮箱
	ActorSystem = "system" // 应用服务主体：on_behalf_of 为空
)

// AuditEvent 是一条数据访问审计。只含动作与资源标识，绝不含任务 / 笔记 /
// 日程 / 联系人的标题、正文或任何用户内容。
type AuditEvent struct {
	TenantID   int64
	ActingApp  string
	OnBehalfOf string
	ActorKind  string
	Principal  PrincipalKind
	Action     string
	Detail     string
}

// AuditSink 写入审计。实现必须不返回错误给业务路径：审计失败不应使已生效的写入看起来失败，
// 但实现应自行记录日志。
type AuditSink interface {
	Record(ctx context.Context, e AuditEvent)
}

// PGAuditSink 写入 compliance.plugin_audit_logs（含 acting_app / on_behalf_of 列，迁移 0229）。
type PGAuditSink struct{ Pool *pgxpool.Pool }

var _ AuditSink = (*PGAuditSink)(nil)

// Record implements AuditSink.
func (s *PGAuditSink) Record(ctx context.Context, e AuditEvent) {
	if s == nil || s.Pool == nil {
		return
	}
	_, _ = s.Pool.Exec(ctx, `INSERT INTO compliance.plugin_audit_logs
        (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail, acting_app, on_behalf_of, actor_kind)
        VALUES (0, $1, $2, $3, '', $4, $5, $6, $7, $8)`,
		e.TenantID, e.Action, e.ActingApp, string(e.Principal), e.Detail, e.ActingApp, e.OnBehalfOf, e.ActorKind)
}

type auditDetail struct {
	Op           string `json:"op"`
	Principal    string `json:"principal"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	RequestID    string `json:"request_id,omitempty"`
	MailboxID    int64  `json:"mailbox_id,omitempty"`
	Code         string `json:"code,omitempty"`
	HighRisk     bool   `json:"high_risk,omitempty"`
}

func (a *API) emit(ctx context.Context, c Caller, op *OpDef, onBehalfOf string, mailboxID int64, ref resourceRef, requestID, code string, denied bool) {
	if a.d.Audit == nil {
		return
	}
	kind := ActorMember
	if c.Kind == PrincipalAppService {
		kind = ActorSystem
		onBehalfOf = ""
	}
	action := auditActionPrefix + op.Name
	if denied {
		action += ".denied"
	}
	detail, _ := json.Marshal(auditDetail{
		Op: op.Name, Principal: string(c.Kind), ResourceType: ref.Type, ResourceID: ref.ID,
		RequestID: requestID, MailboxID: mailboxID, Code: code, HighRisk: op.HighRisk,
	})
	a.d.Audit.Record(ctx, AuditEvent{
		TenantID: c.TenantID, ActingApp: c.AppID, OnBehalfOf: onBehalfOf, ActorKind: kind,
		Principal: c.Kind, Action: action, Detail: string(detail),
	})
}

// auditOK 记录成功的调用：所有写入与所有应用服务主体访问（跨邮箱，必须可追溯）。
// 成员委托的普通读取量大且只触及主体自己的数据，不逐条审计。
func (a *API) auditOK(ctx context.Context, s *subject, ref resourceRef, requestID string) {
	if s.op.ReadOnly && s.caller.Kind != PrincipalAppService {
		return
	}
	a.emit(ctx, s.caller, s.op, s.onBehalfOf, s.viewer, ref, requestID, "", false)
}

// auditDenied 记录被拒绝的调用（越权尝试对排查与告警最有价值）。
func (a *API) auditDenied(ctx context.Context, c Caller, op *OpDef, e *Error) {
	a.emit(ctx, c, op, "", c.MailboxID, resourceRef{}, "", e.Code, true)
}

func int64Str(v int64) string { return strconv.FormatInt(v, 10) }
