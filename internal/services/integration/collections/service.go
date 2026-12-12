// Package collections 是声明式集合 core:collections@1（M1-A，EX-12 / EX-13 / 设计 §5.4）的服务层。
//
// 访问模型：
//   - 成员路径（读写记录）在事务内 `SET LOCAL ROLE urmail_app` 并发布 urmail.tenant_id / urmail.mailbox_id，
//     因此可见性完全由数据库的 RLS 策略（0225）决定：应用服务层即便有 bug，也无法越过
//     owner / app / scoped 的边界；配额、不可变列、只读 / 退役与变更事件由 0226 的触发器强制。
//   - 管理路径（reconcile、保留期清理、显式清除）使用平台角色（BYPASSRLS），只在安装 / 运维流程里使用。
//
// 本包只依赖纯领域包 internal/domain/collections，不依赖 HTTP 与网关；
// 网关侧的 PluginCallHandler 在 internal/services/gateway/plugin_call_collections.go。
package collections

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// Capability 是网关 / 清单里的能力标识。
const Capability = "core:collections@1"

// Pool 是服务需要的最小连接池接口（*pgxpool.Pool 与 *db.Pool 都满足）。
// 池的数据库角色可以是平台角色：成员路径会在事务内降权到 urmail_app。
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Caller 是一次成员路径调用的主体。邮箱必须来自网关已校验的上下文，绝不来自请求体。
type Caller struct {
	TenantID  int64
	AppID     string
	MailboxID int64
}

func (c Caller) validate() error {
	if c.TenantID <= 0 || c.MailboxID <= 0 || c.AppID == "" {
		return dc.NewError(dc.CodeForbidden, "a mailbox principal is required")
	}
	return nil
}

// Service 是集合服务。零值不可用，请用 NewService。
type Service struct {
	pool Pool
	now  func() time.Time
}

// Option 调整 Service。
type Option func(*Service)

// WithClock 注入时钟（测试用）。
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService 构造服务。
func NewService(pool Pool, opts ...Option) *Service {
	s := &Service{pool: pool, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

const (
	memberStatementTimeout = "8000" // 毫秒；查询 / 聚合 / 搜索的硬上限
	maxRequestIDLength     = 128
)

// memberTx 开启成员事务：事务级发布租户与邮箱，并降权到 urmail_app（失败即拒绝，fail closed）。
func (s *Service) memberTx(ctx context.Context, c Caller) (pgx.Tx, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	return s.scopedMemberTx(ctx, c.TenantID, c.MailboxID, memberStatementTimeout)
}

func (s *Service) scopedMemberTx(ctx context.Context, tenantID, mailboxID int64, timeoutMillis string) (pgx.Tx, error) {
	if tenantID <= 0 || mailboxID <= 0 {
		return nil, dc.NewError(dc.CodeForbidden, "a mailbox principal is required")
	}
	if s == nil || s.pool == nil {
		return nil, dc.NewError(dc.CodeUnavailable, "collections service is not configured")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, dc.NewError(dc.CodeUnavailable, "database is unavailable")
	}
	fail := func(msg string) (pgx.Tx, error) {
		_ = tx.Rollback(ctx)
		return nil, dc.NewError(dc.CodeUnavailable, "%s", msg)
	}
	if _, err = tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true), set_config('urmail.mailbox_id', $2, true), set_config('statement_timeout', $3, true)`,
		fmt.Sprint(tenantID), fmt.Sprint(mailboxID), timeoutMillis); err != nil {
		return fail("cannot publish the request scope")
	}
	if _, err = tx.Exec(ctx, `SET LOCAL ROLE urmail_app`); err != nil {
		return fail("cannot enter the tenant role")
	}
	return tx, nil
}

// platformTx 开启平台事务（BYPASSRLS），仅用于 reconcile / 清理 / 清除。
func (s *Service) platformTx(ctx context.Context) (pgx.Tx, error) {
	if s == nil || s.pool == nil {
		return nil, dc.NewError(dc.CodeUnavailable, "collections service is not configured")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, dc.NewError(dc.CodeUnavailable, "database is unavailable")
	}
	return tx, nil
}

func rollback(ctx context.Context, tx pgx.Tx) { _ = tx.Rollback(context.WithoutCancel(ctx)) }

// mapError 把数据库错误映射为稳定错误码；未识别的错误统一为 CodeUnavailable，细节不外泄。
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := dc.AsError(err); ok {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return dc.NewError(dc.CodeUnavailable, "request was cancelled")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "UR001":
			return dc.NewError(dc.CodeQuotaRecords, "the collection record quota is exhausted")
		case "UR002":
			return dc.NewError(dc.CodeQuotaBytes, "the collection byte quota is exhausted")
		case "UR003":
			return dc.NewError(dc.CodeCollectionNotFound, "the collection is not declared")
		case "UR004":
			return dc.NewError(dc.CodeReadOnly, "the collection is read-only")
		case "UR005":
			return dc.NewError(dc.CodeRetired, "the collection is retired")
		case "UR006":
			return dc.NewError(dc.CodeVisibilityNotAllowed, "the visibility mode is not allowed by this collection")
		case "UR007", "UR008":
			return dc.NewError(dc.CodeForbidden, "the operation is not permitted")
		case "42501": // insufficient_privilege：含 RLS WITH CHECK 拒绝
			return dc.NewError(dc.CodeForbidden, "the operation is not permitted")
		case "23505":
			if strings.Contains(pgErr.TableName, "unique_keys") || strings.Contains(pgErr.ConstraintName, "unique_keys") {
				return dc.NewError(dc.CodeUniqueViolation, "a unique index constraint was violated")
			}
		case "57014":
			return dc.NewError(dc.CodeUnavailable, "the query exceeded its time budget")
		case "22021", "22P05", "22P02", "22001", "22003", "22007", "22008", "22023", "22P04": // 数据异常：输入无法被数据库表示
			return dc.NewError(dc.CodeInvalidRequest, "the request contains a value the store cannot represent")
		}
	}
	return dc.NewError(dc.CodeUnavailable, "the collection store is unavailable")
}

// Scope 是 scoped 记录的范围。
type Scope struct {
	Kind dc.ScopeKind `json:"kind"`
	Ref  int64        `json:"ref"`
}

// Record 是对外返回的记录。
type Record struct {
	ID             string          `json:"id"`
	Collection     string          `json:"collection"`
	Data           json.RawMessage `json:"data,omitempty"`
	Version        int             `json:"version"`
	Visibility     dc.Visibility   `json:"visibility"`
	Scope          *Scope          `json:"scope,omitempty"`
	OwnerMailboxID int64           `json:"owner_mailbox_id"`
	SchemaVersion  int             `json:"schema_version"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	// Deleted 仅在 delete 结果（含幂等重放）里为 true。
	Deleted bool `json:"deleted,omitempty"`
	// Replayed 表示这是 request_id 幂等重放的结果。
	Replayed bool `json:"replayed,omitempty"`
}

// Definition 是已解析的集合定义（来自 collection_defs）。
type Definition struct {
	AppID          string
	Name           string
	SchemaVersion  int
	Collection     *dc.Collection
	Slots          dc.SlotMap
	Pending        []string
	ReadOnly       bool
	ReadOnlyReason string
	Retired        bool
	AppVersion     string
}

func (d *Definition) resolver() *dc.Resolver {
	return dc.NewResolver(d.Collection, d.Slots, d.Pending)
}

// loadDefinition 读取集合定义。成员路径下受 RLS 约束：应用对该邮箱不可用时等同于「未声明」。
func loadDefinition(ctx context.Context, tx pgx.Tx, tenantID int64, appID, name string) (*Definition, error) {
	var (
		declaration, slotMap json.RawMessage
		d                    Definition
	)
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return nil, dc.NewError(dc.CodeCollectionNotFound, "collection is not declared by this app")
	}
	err := tx.QueryRow(ctx, `
		SELECT schema_version, declaration, slot_map, pending_fields, read_only, read_only_reason, retired, app_version
		  FROM integration.collection_defs
		 WHERE tenant_id = $1 AND app_id = $2 AND name = $3`, tenantID, appID, name).
		Scan(&d.SchemaVersion, &declaration, &slotMap, &d.Pending, &d.ReadOnly, &d.ReadOnlyReason, &d.Retired, &d.AppVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, dc.NewError(dc.CodeCollectionNotFound, "collection %q is not declared by this app", name)
	}
	if err != nil {
		return nil, mapError(err)
	}
	d.AppID, d.Name = appID, name
	coll, err := dc.ParseCanonical(declaration)
	if err != nil {
		return nil, dc.NewError(dc.CodeUnavailable, "the stored collection declaration is unreadable")
	}
	d.Collection = coll
	d.Slots = dc.SlotMap{}
	if err := json.Unmarshal(slotMap, &d.Slots); err != nil {
		return nil, dc.NewError(dc.CodeUnavailable, "the stored slot map is unreadable")
	}
	return &d, nil
}

// requireWritable 在写入前给出友好的错误；数据库触发器仍是最终防线。
func (d *Definition) requireWritable() error {
	if d.Retired {
		return dc.NewError(dc.CodeRetired, "collection %q is retired by the current app version", d.Name)
	}
	if d.ReadOnly {
		return dc.NewError(dc.CodeReadOnly, "collection %q is read-only: %s", d.Name, d.ReadOnlyReason)
	}
	return nil
}

func (d *Definition) requireReadable() error {
	if d.Retired {
		return dc.NewError(dc.CodeRetired, "collection %q is retired by the current app version", d.Name)
	}
	return nil
}

// hashRequest 计算幂等账本里的请求摘要：同一 request_id 必须对应同一份请求内容。
func hashRequest(op string, parts ...any) []byte {
	h := sha256.New()
	h.Write([]byte(op))
	for _, p := range parts {
		b, _ := json.Marshal(p)
		h.Write([]byte{0})
		h.Write(b)
	}
	return h.Sum(nil)
}

func validateRequestID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > maxRequestIDLength || !utf8.ValidString(id) || strings.ContainsFunc(id, unicode.IsControl) {
		return dc.NewError(dc.CodeInvalidRequest, "request_id is required (1 to %d characters)", maxRequestIDLength)
	}
	return nil
}
