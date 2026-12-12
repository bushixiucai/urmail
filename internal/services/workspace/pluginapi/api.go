// Package pluginapi 是面向插件的工作台数据 API（core:workspace@1，EX-10 / EX-11 / EX-31）。
//
// 它不是第二套数据层：所有读写都走与工作台 UI 相同的服务层
// （workspace.Service、internal/collab.Service、identity/org.Service），
// 因此 RBAC、范围、行级安全与既有业务校验与 UI 完全一致。本包只负责：
//
//   - 判定调用主体（成员委托 / 应用服务主体 / 应用发起）并逐次复核授权；
//   - 写操作的幂等（request_id）、限速与批量上限；
//   - 审计（acting_app / on_behalf_of，不含正文）。
//
// 首期不提供「代他人写入」：成员委托与应用发起的写入 owner 恒为主体邮箱；
// 应用服务主体只开放读，写一律拒绝。
package pluginapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

// Capability 是本 API 对应的宿主能力。
const Capability = "core:workspace@1"

// PrincipalKind 是调用主体类型（EX-31）。
type PrincipalKind string

// 三类主体。
const (
	// PrincipalDelegated 核心发起、携带邮箱主体（Provider / 事件 / jobs）：成员委托。
	PrincipalDelegated PrincipalKind = "delegated"
	// PrincipalAppService 应用服务主体：管理员批准的组织级 scope + 范围。
	PrincipalAppService PrincipalKind = "app_service"
	// PrincipalAppInitiated 应用发起、携带邮箱 ID，由核心按 authorizeMailboxOperation 同等校验。
	PrincipalAppInitiated PrincipalKind = "app_initiated"
)

// Caller 是一次调用的主体。TenantID 与 MailboxID 必须由核心填入（委托）或经核心校验
// （应用发起），绝不能直接信任应用自述。
type Caller struct {
	Kind     PrincipalKind
	AppID    string
	TenantID int64
	// MailboxID 在 delegated / app_initiated 下是主体邮箱；app_service 下为 0。
	MailboxID int64
	// GateChecked 表示调用方（gateway）已对 app_initiated 主体逐项执行过
	// authorizeMailboxScope（可见性 / 域名范围 / Consent / scope 交集）。
	// 只有 gateway 可以置位；未置位时必须经 Deps.Gate 校验，否则 fail-closed。
	GateChecked bool
}

// Request 是一次调用的输入。
type Request struct {
	// RequestID 是写操作必带的幂等键。
	RequestID string
	// Payload 是 JSON 对象；空则视为 {}。
	Payload json.RawMessage
}

// Result 是一次调用的输出。
type Result struct {
	Data json.RawMessage
	// Replayed 为 true 表示命中幂等记录，未重复执行写入。
	Replayed bool
}

// Limits 是按应用的限速与批量上限。零值取默认。
type Limits struct {
	ReadPerMinute  int
	WritePerMinute int
	MaxPageSize    int
	DefaultPage    int
	MaxBatch       int
}

// 默认限额。
const (
	DefaultReadPerMinute  = 600
	DefaultWritePerMinute = 120
	DefaultMaxPageSize    = 200
	DefaultPageSize       = 50
	DefaultMaxBatch       = 50
)

func (l Limits) withDefaults() Limits {
	if l.ReadPerMinute <= 0 {
		l.ReadPerMinute = DefaultReadPerMinute
	}
	if l.WritePerMinute <= 0 {
		l.WritePerMinute = DefaultWritePerMinute
	}
	if l.MaxPageSize <= 0 {
		l.MaxPageSize = DefaultMaxPageSize
	}
	if l.DefaultPage <= 0 || l.DefaultPage > l.MaxPageSize {
		l.DefaultPage = min(DefaultPageSize, l.MaxPageSize)
	}
	if l.MaxBatch <= 0 {
		l.MaxBatch = DefaultMaxBatch
	}
	return l
}

// AppInfo 是授权判定需要的应用事实（来自已批准的应用记录，不信任调用方自述）。
type AppInfo struct {
	ID string
	// Active 表示应用已启用、已获管理员批准且处于可运行状态。
	Active          bool
	ApprovedScopes  []string
	DeclaredScopes  []string
	DelegatedScopes []string
	DomainScope     string
	DomainIDs       []int64
}

// AppDirectory 查询应用记录。
type AppDirectory interface {
	GetApp(ctx context.Context, appID string) (AppInfo, error)
}

// AppAccess 是 plugin.PGWorkspaceAccessStore 的子集：启用范围与成员授予的 delegated scope。
type AppAccess interface {
	IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error)
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
	ResolveMailboxAudience(ctx context.Context, tenantID, mailboxID int64) (domainID int64, depts, groups []int64, err error)
}

// MailboxGate 是应用发起主体额外经过的「authorizeMailboxOperation 同等校验」
// （可见性、域名范围、成员 Consent、账号绑定的 delegated scope）。由 gateway 提供实现。
// 返回的错误应为 *Error；nil 表示放行。
type MailboxGate interface {
	AuthorizeMailbox(ctx context.Context, appID string, mailboxID int64, scope string) error
}

// MailboxDirectory 提供邮箱状态与地址（审计的 on_behalf_of）。
type MailboxDirectory interface {
	// MailboxAddress 返回活跃邮箱的地址；邮箱不存在、不属于租户或非活跃时 ok 为 false。
	MailboxAddress(ctx context.Context, tenantID, mailboxID int64) (address string, ok bool, err error)
}

// DirectoryStore 是组织目录存储的子集（应用服务主体读目录用）。
type DirectoryStore interface {
	ListActiveDirectoryMembers(ctx context.Context, tenantID int64, departmentID, groupID *int64, query string) ([]org.DirectoryMember, error)
	ListGroupMembers(ctx context.Context, groupID int64) ([]org.GroupMember, error)
}

// MailboxScoper 开启绑定租户 + 邮箱的事务（*db.Pool 满足）。联系人 / 日程表在
// 缺少 urmail.mailbox_id 时对非旁路角色全部拒绝，因此必须经它访问。
type MailboxScoper interface {
	MailboxTx(ctx context.Context, tenantID, mailboxID int64) (pgx.Tx, error)
}

// Deps 是 API 的依赖。必填项缺失时对应操作 fail-closed（503），不会放行。
type Deps struct {
	Apps      AppDirectory
	Access    AppAccess
	Gate      MailboxGate
	Mailboxes MailboxDirectory
	Grants    GrantStore
	Idem      IdempotencyStore
	Audit     AuditSink
	Workspace *workspace.Service
	Org       *org.Service
	OrgStore  DirectoryStore
	Scoper    MailboxScoper
	Limits    Limits
	Now       func() time.Time
}

// API 是 PluginWorkspaceAPI。并发安全。
type API struct {
	d       Deps
	limits  Limits
	limiter *limiter
	now     func() time.Time
}

// New 构造 API。
func New(d Deps) *API {
	lim := d.Limits.withDefaults()
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &API{d: d, limits: lim, limiter: newLimiter(now), now: now}
}

// subject 是授权通过后的执行主体。
type subject struct {
	caller Caller
	op     *OpDef
	// viewer 是执行服务层调用所用的邮箱：委托 / 应用发起为主体邮箱；
	// 应用服务主体为被读取的目标邮箱（只读）。
	viewer int64
	// onBehalfOf 是审计的成员邮箱地址；服务主体为空。
	onBehalfOf string
	grant      *Grant
	app        AppInfo
	// inRange 缓存同一次调用内的范围判定（仅应用服务主体）。
	rangeCache map[int64]bool
}

// OpDef 描述一个操作。
type OpDef struct {
	Name     string
	Resource plugin.WorkspaceResource
	// Scope 是成员 scope（delegated_scopes 中的名字）；应用服务主体使用其组织级映射。
	Scope    string
	ReadOnly bool
	HighRisk bool
	// TargetsMailbox 为 true 表示应用服务主体必须在 payload 指定 mailbox_id（被读取的邮箱）。
	TargetsMailbox bool

	exec   func(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error)
	replay func(ctx context.Context, a *API, s *subject, ref resourceRef) (any, error)
}

// OpMeta 是对外暴露的操作元数据（供 PluginCall 注册与文档生成）。
type OpMeta struct {
	Name           string
	Resource       plugin.WorkspaceResource
	ReadOnly       bool
	HighRisk       bool
	RequiredScopes []string
	// OrgScope 是应用服务主体使用的组织级 scope。
	OrgScope string
}

type resourceRef struct {
	Type string
	ID   string
}

// Ops 返回全部操作的元数据（按名称排序）。
func Ops() []OpMeta {
	out := make([]OpMeta, 0, len(opTable))
	for _, op := range opTable {
		org, _ := plugin.OrgScopeFor(op.Scope)
		out = append(out, OpMeta{Name: op.Name, Resource: op.Resource, ReadOnly: op.ReadOnly, HighRisk: op.HighRisk,
			RequiredScopes: []string{op.Scope}, OrgScope: org})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LookupOp 返回操作元数据。
func LookupOp(name string) (OpMeta, bool) {
	op, ok := opTable[name]
	if !ok {
		return OpMeta{}, false
	}
	org, _ := plugin.OrgScopeFor(op.Scope)
	return OpMeta{Name: op.Name, Resource: op.Resource, ReadOnly: op.ReadOnly, HighRisk: op.HighRisk,
		RequiredScopes: []string{op.Scope}, OrgScope: org}, true
}

// Execute 执行一次调用：限速 → 授权 → 幂等 → 业务 → 审计。
// 任何失败都返回 *Error；成功时 Result.Data 是 JSON。
func (a *API) Execute(ctx context.Context, c Caller, opName string, req Request) (Result, error) {
	op, ok := opTable[opName]
	if !ok {
		return Result{}, ErrUnknownOp
	}
	if c.AppID == "" || c.TenantID <= 0 {
		return Result{}, ErrForbidden
	}
	switch c.Kind {
	case PrincipalDelegated, PrincipalAppInitiated:
		if c.MailboxID <= 0 {
			return Result{}, ErrMailboxIDRequired
		}
	case PrincipalAppService:
		if c.MailboxID != 0 {
			// 服务主体不携带邮箱身份；混用即视为构造错误，拒绝而不是忽略。
			return Result{}, ErrForbidden
		}
	default:
		return Result{}, ErrForbidden
	}
	if !a.limiter.allow(c.AppID, op.ReadOnly, a.limits) {
		e := *ErrRateLimited
		e.RetryAfter = time.Second
		// 限速拒绝不写审计：洪泛时会把审计表本身变成放大器。
		return Result{}, &e
	}
	if !op.ReadOnly {
		if c.Kind == PrincipalAppService {
			a.auditDenied(ctx, c, op, ErrServiceWriteDenied)
			return Result{}, ErrServiceWriteDenied
		}
		if !validRequestID(req.RequestID) {
			return Result{}, ErrRequestIDRequired
		}
	}
	payload := req.Payload
	if len(payload) == 0 || string(payload) == "null" {
		payload = json.RawMessage(`{}`)
	}
	s, err := a.authorize(ctx, c, op, payload)
	if err != nil {
		e := asError(err)
		a.auditDenied(ctx, c, op, e)
		return Result{}, e
	}

	if op.ReadOnly {
		data, _, err := op.exec(ctx, a, s, payload)
		if err != nil {
			return Result{}, asError(err)
		}
		a.auditOK(ctx, s, resourceRef{}, req.RequestID)
		return marshalResult(data, false)
	}
	return a.executeWrite(ctx, s, op, req.RequestID, payload)
}

func (a *API) executeWrite(ctx context.Context, s *subject, op *OpDef, requestID string, payload json.RawMessage) (Result, error) {
	if a.d.Idem == nil {
		return Result{}, ErrUnavailable
	}
	rec := IdempotencyRecord{
		TenantID: s.caller.TenantID, AppID: s.caller.AppID, RequestID: requestID, Op: op.Name,
		MailboxID: s.viewer, RequestHash: requestHash(op.Name, s.viewer, payload),
	}
	claim, err := a.d.Idem.Claim(ctx, rec, a.now())
	if err != nil {
		return Result{}, ErrUnavailable
	}
	switch claim.State {
	case ClaimReused:
		return Result{}, ErrIdempotencyReused
	case ClaimInFlight:
		return Result{}, ErrIdempotencyBusy
	case ClaimDone:
		ref := resourceRef{Type: claim.ResourceType, ID: claim.ResourceID}
		var data any = map[string]any{"replayed": true, "resource_type": ref.Type, "resource_id": ref.ID}
		if op.replay != nil && ref.ID != "" {
			// 重放经同一授权路径重新读取资源，不保存也不回放历史响应正文。
			if got, rerr := op.replay(ctx, a, s, ref); rerr == nil {
				data = got
			}
		}
		return marshalResult(data, true)
	}
	data, ref, err := op.exec(ctx, a, s, payload)
	if err != nil {
		// 失败不占用幂等键：调用方修正后可用同一 request_id 重试。
		_ = a.d.Idem.Release(ctx, rec)
		return Result{}, asError(err)
	}
	if cerr := a.d.Idem.Complete(ctx, rec, ref.Type, ref.ID, a.now()); cerr != nil {
		// 写入已生效；记录失败只会让重试重复执行，必须让调用方知道结果未知。
		return Result{}, ErrUnavailable
	}
	a.auditOK(ctx, s, ref, requestID)
	return marshalResult(data, false)
}

func marshalResult(data any, replayed bool) (Result, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Result{}, ErrUnavailable
	}
	return Result{Data: raw, Replayed: replayed}, nil
}

func validRequestID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func requestHash(op string, mailboxID int64, payload json.RawMessage) string {
	var canonical any
	var body []byte
	if err := json.Unmarshal(payload, &canonical); err == nil {
		// json.Marshal 对 map 键排序，保证等价载荷得到同一哈希。
		body, _ = json.Marshal(canonical)
	} else {
		body = payload
	}
	h := sha256.New()
	h.Write([]byte(op))
	h.Write([]byte{0})
	h.Write([]byte(int64Str(mailboxID)))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// authorize 逐次复核主体授权，返回执行主体。每一步失败都 fail-closed。
func (a *API) authorize(ctx context.Context, c Caller, op *OpDef, payload json.RawMessage) (*subject, error) {
	if a.d.Apps == nil || a.d.Access == nil || a.d.Mailboxes == nil {
		return nil, ErrUnavailable
	}
	app, err := a.d.Apps.GetApp(ctx, c.AppID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			return nil, ErrAppDisabled
		}
		return nil, ErrUnavailable
	}
	if !app.Active {
		return nil, ErrAppDisabled
	}
	s := &subject{caller: c, op: op, app: app}
	var target struct {
		MailboxID *int64 `json:"mailbox_id"`
	}
	if err := json.Unmarshal(payload, &target); err != nil {
		return nil, ErrInvalidParams
	}

	switch c.Kind {
	case PrincipalDelegated, PrincipalAppInitiated:
		// 主体邮箱之外的任何目标一律视为跨邮箱访问，而不是静默忽略。
		if target.MailboxID != nil && *target.MailboxID != c.MailboxID {
			return nil, ErrCrossMailbox
		}
		if !slices.Contains(app.ApprovedScopes, op.Scope) || !slices.Contains(app.DelegatedScopes, op.Scope) {
			return nil, ErrScopeDenied
		}
		addr, ok, err := a.d.Mailboxes.MailboxAddress(ctx, c.TenantID, c.MailboxID)
		if err != nil {
			return nil, ErrUnavailable
		}
		if !ok {
			return nil, ErrMailboxDenied
		}
		enabled, err := a.d.Access.IsEnabled(ctx, plugin.AppPlugin, c.AppID, c.TenantID, c.MailboxID)
		if err != nil {
			return nil, ErrUnavailable
		}
		if !enabled {
			return nil, ErrAppDisabled
		}
		granted, err := a.d.Access.HasDelegatedScopes(ctx, c.TenantID, c.MailboxID, c.AppID, []string{op.Scope})
		if err != nil {
			return nil, ErrUnavailable
		}
		if !granted {
			return nil, ErrDelegatedDenied
		}
		if c.Kind == PrincipalAppInitiated && !c.GateChecked {
			if a.d.Gate == nil {
				return nil, ErrUnavailable
			}
			if err := a.d.Gate.AuthorizeMailbox(ctx, c.AppID, c.MailboxID, op.Scope); err != nil {
				return nil, asError(err)
			}
		}
		s.viewer = c.MailboxID
		s.onBehalfOf = addr
		return s, nil

	case PrincipalAppService:
		return a.authorizeService(ctx, s, target.MailboxID)
	}
	return nil, ErrForbidden
}

func (a *API) authorizeService(ctx context.Context, s *subject, targetMailbox *int64) (*subject, error) {
	op, c, app := s.op, s.caller, s.app
	orgScope, ok := plugin.OrgScopeFor(op.Scope)
	if !ok || !plugin.IsOrgScope(orgScope) {
		return nil, ErrServiceScope
	}
	if !slices.Contains(app.ApprovedScopes, orgScope) || !slices.Contains(app.DeclaredScopes, orgScope) {
		return nil, ErrScopeDenied
	}
	if a.d.Grants == nil {
		return nil, ErrUnavailable
	}
	grant, err := a.d.Grants.ActiveGrant(ctx, c.TenantID, c.AppID)
	if err != nil {
		return nil, ErrUnavailable
	}
	if grant == nil {
		return nil, ErrServiceGrant
	}
	if !slices.Contains(grant.AllowedScopes, orgScope) {
		return nil, ErrServiceScope
	}
	s.grant = grant
	s.rangeCache = map[int64]bool{}
	if !op.TargetsMailbox {
		// 目录：不针对单个邮箱，结果由服务层按范围过滤。
		return s, nil
	}
	if targetMailbox == nil || *targetMailbox <= 0 {
		return nil, ErrMailboxIDRequired
	}
	mb := *targetMailbox
	if _, ok, err := a.d.Mailboxes.MailboxAddress(ctx, c.TenantID, mb); err != nil {
		return nil, ErrUnavailable
	} else if !ok {
		return nil, ErrMailboxDenied
	}
	inRange, err := a.mailboxInRange(ctx, s, mb)
	if err != nil {
		return nil, ErrUnavailable
	}
	if !inRange {
		return nil, ErrOutOfRange
	}
	// 每次访问重新检查应用对该邮箱仍然启用（启用范围 + 安装域名范围）。
	enabled, err := a.d.Access.IsEnabled(ctx, plugin.AppPlugin, c.AppID, c.TenantID, mb)
	if err != nil {
		return nil, ErrUnavailable
	}
	if !enabled {
		return nil, ErrAppDisabled
	}
	s.viewer = mb
	return s, nil
}

// mailboxInRange 判定邮箱是否落在应用服务主体被批准的范围内（同一次调用内缓存）。
func (a *API) mailboxInRange(ctx context.Context, s *subject, mailboxID int64) (bool, error) {
	if s.grant == nil {
		return false, nil
	}
	if v, ok := s.rangeCache[mailboxID]; ok {
		return v, nil
	}
	domainID, depts, groups, err := a.d.Access.ResolveMailboxAudience(ctx, s.caller.TenantID, mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.rangeCache[mailboxID] = false
		return false, nil
	}
	if err != nil {
		return false, err
	}
	in := s.grant.Contains(domainID, depts, groups)
	s.rangeCache[mailboxID] = in
	return in, nil
}

// domainAllowedByInstall 复核应用安装时的 domain_scope（目录等非单邮箱操作使用）。
func (s *subject) domainAllowedByInstall(domainID int64) bool {
	if s.app.DomainScope == "" || s.app.DomainScope == "all" {
		return true
	}
	return slices.Contains(s.app.DomainIDs, domainID)
}

// 公共的分页与载荷解码辅助。

func (a *API) pageSize(requested int) (int, error) {
	if requested < 0 {
		return 0, ErrInvalidParams
	}
	if requested == 0 {
		return a.limits.DefaultPage, nil
	}
	return min(requested, a.limits.MaxPageSize), nil
}

func clampInt32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < math.MinInt32 {
		return math.MinInt32
	}
	return int32(n)
}

func decodePayload(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytesReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return ErrInvalidParams
	}
	return nil
}

// pageOf 按 ID 升序切出游标页：cursor 为上一页最后一个 ID（0 表示从头），
// 返回 next 为 0 表示没有更多。
func pageOf[T any](items []T, id func(T) int64, cursor int64, limit int) (page []T, next int64) {
	sort.Slice(items, func(i, j int) bool { return id(items[i]) < id(items[j]) })
	start := 0
	for start < len(items) && id(items[start]) <= cursor {
		start++
	}
	items = items[start:]
	if len(items) > limit {
		return items[:limit], id(items[limit-1])
	}
	return items, 0
}
