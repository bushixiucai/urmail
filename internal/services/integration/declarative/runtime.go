// Package declarative 是纯声明式应用（runtime:"declarative"，EX-08 / EX-27 / EX-30）的运行时。
//
// 声明式应用没有进程，也没有任何可执行内容；它的「执行」全部由核心完成：
//   - 数据面（本文件、query.go、action.go）：成员会话驱动的视图清单、数据查询与白名单操作。
//     客户端只能引用「已批准清单里声明过的」视图 / 数据源 / 操作 ID，集合名、过滤字段、写入字段一律由服务端
//     从已批准的清单与 DSL 文档里取出；客户端自述的集合或过滤条件会被拒绝而不是被忽略。
//   - 提醒（reminders.go）：核心定时扫描到期记录并经 core:jobs@1 排队，执行时再次复核。
//
// 授权口径与 Host Bridge（workspace_bridge）一致：应用必须已启用、已获管理员批准且处于可运行状态；
// 所需 scope 同时满足「管理员批准 ∩ 清单（由核心推导）∩ 成员授予」；应用对该邮箱启用（受众 / 域名范围）。
// 每次调用都重新校验，没有任何缓存授权。
package declarative

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// PluginSource 读取应用记录（*plugin.PGStore 满足）。
type PluginSource interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

// Access 复核启用范围与成员授予的 scope（*plugin.PGWorkspaceAccessStore 满足）。
type Access interface {
	IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error)
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
}

// Collections 是集合服务的成员路径子集（*collectionsvc.Service 满足）。RLS 由服务在成员事务内强制。
type Collections interface {
	Query(ctx context.Context, c collectionsvc.Caller, collection string, spec dc.QuerySpec) (*collectionsvc.QueryResult, error)
	Aggregate(ctx context.Context, c collectionsvc.Caller, collection string, spec dc.AggregateSpec) (*collectionsvc.AggregateResult, error)
	Get(ctx context.Context, c collectionsvc.Caller, collection, id string) (*collectionsvc.Record, error)
	Insert(ctx context.Context, c collectionsvc.Caller, in collectionsvc.InsertInput) (*collectionsvc.Record, error)
	Update(ctx context.Context, c collectionsvc.Caller, in collectionsvc.UpdateInput) (*collectionsvc.Record, error)
	Delete(ctx context.Context, c collectionsvc.Caller, in collectionsvc.DeleteInput) (*collectionsvc.Record, error)
}

// WorkspaceAPI 是 *pluginapi.API 的子集。
type WorkspaceAPI interface {
	Execute(ctx context.Context, c pluginapi.Caller, opName string, req pluginapi.Request) (pluginapi.Result, error)
}

// Notifier 以声明式应用身份创建站内通知（workspace.Notifications 满足）。
type Notifier interface {
	CreateFromDeclarativeApp(ctx context.Context, appID string, tenantID, mailboxID int64, n workspace.NewNotification) (int64, error)
}

// Directory 提供成员目录信息。
type Directory interface {
	// MailboxAddress 返回活跃邮箱的地址（审计 on_behalf_of 与 DSL user.mailbox 使用）。
	MailboxAddress(ctx context.Context, tenantID, mailboxID int64) (address string, ok bool, err error)
	// MemberTimezone 返回成员的时区（IANA 名；未设置返回空串，调用方按 UTC 处理）。
	MemberTimezone(ctx context.Context, tenantID, mailboxID int64) (string, error)
}

// Auditor 记录审计（pluginapi.PGAuditSink 满足）。写入审计失败不得使已生效的写入看起来失败。
type Auditor interface {
	Record(ctx context.Context, e pluginapi.AuditEvent)
}

// Limits 是数据面限速。零值取默认。
type Limits struct {
	QueriesPerMinute int
	WritesPerMinute  int
}

func (l Limits) withDefaults() Limits {
	if l.QueriesPerMinute <= 0 {
		l.QueriesPerMinute = 120
	}
	if l.WritesPerMinute <= 0 {
		l.WritesPerMinute = 30
	}
	return l
}

// Runtime 是声明式应用的数据面。
type Runtime struct {
	Plugins     PluginSource
	Access      Access
	Collections Collections
	Workspace   WorkspaceAPI
	Notifier    Notifier
	Directory   Directory
	Audit       Auditor
	Limits      Limits
	Now         func() time.Time

	limiter limiter
}

func (r *Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// 请求体 / 载荷的上限（超出即拒绝，不截断）。
const (
	maxStateKeys      = 32
	maxScalarBytes    = 2048
	maxParamKeys      = 64
	maxRequestIDBytes = 128
)

// authorize 复核应用与授权：应用存在、是声明式自建应用、运行中且已获批；scope 为
// 「管理员批准 ∩ 清单 ∩ 成员授予」；应用对该邮箱启用。返回应用记录供调用方读取已批准的清单。
func (r *Runtime) authorize(ctx context.Context, tenantID, mailboxID int64, appID string, scopes ...string) (plugin.PluginRecord, error) {
	rec, err := r.authorizeApp(ctx, tenantID, mailboxID, appID)
	if err != nil {
		return plugin.PluginRecord{}, err
	}
	if err = r.checkScopes(ctx, rec, tenantID, mailboxID, scopes); err != nil {
		return plugin.PluginRecord{}, err
	}
	return rec, nil
}

// authorizeApp 复核应用状态与对该邮箱的启用范围（不含 scope）。
func (r *Runtime) authorizeApp(ctx context.Context, tenantID, mailboxID int64, appID string) (plugin.PluginRecord, error) {
	if tenantID <= 0 || mailboxID <= 0 {
		return plugin.PluginRecord{}, newErr(http.StatusForbidden, CodeAppDisabled)
	}
	if !plugin.IsValidLocalAppID(appID) {
		return plugin.PluginRecord{}, newErr(http.StatusBadRequest, "INVALID_PLUGIN_ID")
	}
	if r.Plugins == nil || r.Access == nil {
		return plugin.PluginRecord{}, newErr(http.StatusServiceUnavailable, CodeAccessUnavailable)
	}
	rec, err := r.Plugins.GetPlugin(ctx, appID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			return plugin.PluginRecord{}, newErr(http.StatusForbidden, CodeAppDisabled)
		}
		return plugin.PluginRecord{}, newErr(http.StatusServiceUnavailable, CodeAccessUnavailable)
	}
	if !IsActive(rec) {
		return plugin.PluginRecord{}, newErr(http.StatusForbidden, CodeAppDisabled)
	}
	enabled, err := r.Access.IsEnabled(ctx, plugin.AppPlugin, appID, tenantID, mailboxID)
	if err != nil {
		return plugin.PluginRecord{}, newErr(http.StatusServiceUnavailable, CodeAccessUnavailable)
	}
	if !enabled {
		return plugin.PluginRecord{}, newErr(http.StatusForbidden, CodeAppDisabled)
	}
	return rec, nil
}

// checkScopes 要求每个 scope 同时被管理员批准、出现在清单（由核心推导）里，并已由成员授予。
func (r *Runtime) checkScopes(ctx context.Context, rec plugin.PluginRecord, tenantID, mailboxID int64, scopes []string) error {
	for _, scope := range scopes {
		if !slices.Contains(rec.ApprovedScopes, scope) || !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
			return newErr(http.StatusForbidden, CodeScopeDenied)
		}
	}
	if len(scopes) == 0 {
		return nil
	}
	granted, err := r.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, rec.ID, scopes)
	if err != nil {
		return newErr(http.StatusServiceUnavailable, CodeAccessUnavailable)
	}
	if !granted {
		return newErr(http.StatusForbidden, CodeDelegatedScopeDenied)
	}
	return nil
}

// IsActive 报告记录是否是「可对外服务的声明式自建应用」：声明式、发布者 local、已启用、已获批准、可运行。
func IsActive(rec plugin.PluginRecord) bool {
	if !rec.Manifest.IsDeclarative() || rec.Publisher != plugin.LocalPublisher || !plugin.IsLocalAppID(rec.ID) {
		return false
	}
	if !rec.Enabled || !rec.ApprovedByOperator {
		return false
	}
	switch rec.Status {
	case plugin.StatusRunning:
		return true
	case plugin.StatusPendingReapproval:
		// 升级待批准期间旧的已批准版本继续运行。
		return rec.ActiveVersion != ""
	}
	return false
}

// ---------------------------------------------------------------------------
// 限速
// ---------------------------------------------------------------------------

type limiter struct {
	mu      sync.Mutex
	windows map[string]*limitWindow
}

type limitWindow struct {
	start time.Time
	count int
}

func (l *limiter) allow(now time.Time, mailboxID int64, appID string, write bool, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = map[string]*limitWindow{}
	}
	kind := "q"
	if write {
		kind = "w"
	}
	key := appID + "\x00" + kind + "\x00" + itoa(mailboxID)
	w := l.windows[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		if len(l.windows) >= 4096 {
			for k, v := range l.windows {
				if now.Sub(v.start) >= time.Minute {
					delete(l.windows, k)
				}
			}
		}
		w = &limitWindow{start: now}
		l.windows[key] = w
	}
	if w.count >= limit {
		return false
	}
	w.count++
	return true
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (r *Runtime) checkRate(mailboxID int64, appID string, write bool) error {
	lim := r.Limits.withDefaults()
	limit := lim.QueriesPerMinute
	if write {
		limit = lim.WritesPerMinute
	}
	if !r.limiter.allow(r.now(), mailboxID, appID, write, limit) {
		e := newErr(http.StatusTooManyRequests, CodeRateLimited)
		e.RetryAfter = time.Minute
		return e
	}
	return nil
}

// ---------------------------------------------------------------------------
// views：已批准清单里的界面部分
// ---------------------------------------------------------------------------

// AppSummary 描述应用本身。Unsigned 恒为 true：自建应用没有发布者签名，界面据此显示「自建（未签名）」。
type AppSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher"`
	Unsigned    bool   `json:"unsigned"`
	Digest      string `json:"digest,omitempty"`
}

// ViewInfo 是一个视图（DSL 文档原样返回，由核心渲染器渲染；数据由 query 取得）。
type ViewInfo struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	DSL         json.RawMessage `json:"dsl"`
}

// OperationInfo 是白名单操作的客户端可见部分（不含 fixed：那是服务端强制写入的值）。
type OperationInfo struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Collection string   `json:"collection,omitempty"`
	Fields     []string `json:"fields,omitempty"`
	Target     string   `json:"target,omitempty"`
	Title      string   `json:"title,omitempty"`
	// Confirm 为 true 表示该操作必须经确认框（删除）。
	Confirm bool `json:"confirm,omitempty"`
}

// GrantInfo 告诉界面成员是否已授予应用读 / 写权限（未授予时界面引导去授权，而不是让请求失败）。
type GrantInfo struct {
	Read  bool `json:"read"`
	Write bool `json:"write"`
}

// ViewsResponse 是 GET views 的响应。
type ViewsResponse struct {
	App        AppSummary                  `json:"app"`
	Views      []ViewInfo                  `json:"views"`
	Forms      []plugin.DeclarativeForm    `json:"forms"`
	Nav        []plugin.DeclarativeNavItem `json:"nav"`
	Widgets    []plugin.DeclarativeWidget  `json:"dashboard_widgets"`
	Operations []OperationInfo             `json:"operations"`
	Search     []string                    `json:"search_collections"`
	Granted    GrantInfo                   `json:"granted"`
}

// Views 返回成员可见的应用界面声明。只需要应用对该邮箱启用，不要求已授予 scope（授予状态随响应返回）。
func (r *Runtime) Views(ctx context.Context, tenantID, mailboxID int64, appID string) (*ViewsResponse, error) {
	rec, err := r.authorize(ctx, tenantID, mailboxID, appID)
	if err != nil {
		return nil, err
	}
	m := rec.Manifest
	out := &ViewsResponse{
		App: AppSummary{
			ID: rec.ID, Name: m.Name, Version: rec.ActiveVersion, Description: m.Description,
			Publisher: plugin.LocalPublisher, Unsigned: true, Digest: rec.ImageDigest,
		},
		Views:      make([]ViewInfo, 0, len(m.Views)),
		Forms:      nonNil(m.Forms),
		Nav:        nonNil(m.Nav),
		Widgets:    nonNil(m.DashboardWidgets),
		Operations: make([]OperationInfo, 0, len(m.Operations)),
		Search:     []string{},
	}
	if out.App.Version == "" {
		out.App.Version = m.Version
	}
	for _, v := range m.Views {
		out.Views = append(out.Views, ViewInfo{ID: v.ID, Title: v.Title, Description: v.Description, DSL: v.DSL})
	}
	for _, op := range m.Operations {
		out.Operations = append(out.Operations, OperationInfo{
			ID: op.ID, Kind: op.Kind, Collection: op.Collection, Fields: slices.Clone(op.Fields),
			Target: op.Target, Title: op.Title, Confirm: op.Kind == plugin.OpCollectionDelete,
		})
	}
	if m.Search != nil {
		out.Search = nonNil(m.Search.Collections)
	}
	if read, rerr := r.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, appID, []string{"collections:read"}); rerr == nil {
		out.Granted.Read = read && slices.Contains(rec.ApprovedScopes, "collections:read")
	}
	if write, werr := r.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, appID, []string{"collections:write"}); werr == nil {
		out.Granted.Write = write && slices.Contains(rec.ApprovedScopes, "collections:write")
	}
	return out, nil
}

func nonNil[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}
