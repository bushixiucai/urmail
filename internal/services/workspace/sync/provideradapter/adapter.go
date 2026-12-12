// Package provideradapter 实现 M5 可写来源的「提供方适配器」：把同步引擎的 synctypes.SpokeAdapter 接口
// 翻译成 source.calendar.sync@1 / source.contacts.sync@1 的 ProviderRequest 调用（设计 §11.3、附录 C·T3b）。
//
// 传输透明：适配器只依赖 Caller（plugin.ProviderClient 满足它）。同一个调用既可以落到 WASM 插件宿主，
// 也可以被 M3 的远程调度器（plugin.SetRemoteDispatcher）代理到应用声明的远程 HTTPS 服务——
// SSRF 防护、熔断、签名、体积限制由对应传输自己负责，适配器不重复，也不绕过。
//
// 适配器是核心与**不可信**提供方之间的边界，所以：
//   - 授权在每次调用前后各复核一次（GrantChecker）；撤权 / 移出启用范围 / 声明改指 / 安全模式后的下一次调用被拒；
//   - 响应一律当作恶意输入：限长、限条数、键与游标校验、重复 / 越界键、`full_complete=false` 保守、
//     畸形数据整批拒收（不部分应用）；
//   - 通知只有一个发送方：调度类写入必须带核心确认令牌（confirm_id），否则在调用之前就被拒绝；
//   - 收件人地址只在适配器内短暂存在：哈希（租户盐）后立即丢弃，不进日志、不进错误。
package provideradapter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Caller 调用应用声明的 Provider 导出（plugin.ProviderClient 满足；M3 远程调度器经它透明接入）。
type Caller interface {
	Call(ctx context.Context, pluginID string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

// Deps 是 NewFactory 的依赖。Caller 与 Grants 必填（缺失时 Open 恒失败：fail closed）。
type Deps struct {
	Caller Caller
	Grants GrantChecker
	// SaltFor 返回租户的收件人哈希盐（sched.TenantSalt 派生，与 ical 补丁器、调度闸同源）。
	// 缺失时 schedule_results 被丢弃（不返回任何收件人证据，调度闸按「无证据」处理）。
	SaltFor func(tenantID int64) []byte
	// SafeMode 报告核心是否处于安全模式；为 true 时拒绝调用任何应用代码。nil = 不检查。
	SafeMode func(ctx context.Context) (bool, error)
	Now      func() time.Time
}

// Factory 实现 synctypes.AdapterFactory：为 provider://<plugin_id>/<source_id> 链路创建适配器。
type Factory struct {
	deps  Deps
	quota *quota
}

var _ synctypes.AdapterFactory = (*Factory)(nil)

// NewFactory 创建工厂。
func NewFactory(deps Deps) *Factory {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Factory{deps: deps, quota: newQuota(deps.Now)}
}

// ParseEndpoint 解析链路端点 provider://<plugin_id>/<source_id>。
func ParseEndpoint(endpoint string) (pluginID, sourceID string, ok bool) {
	rest, found := strings.CutPrefix(endpoint, "provider://")
	if !found {
		return "", "", false
	}
	pluginID, sourceID, found = strings.Cut(rest, "/")
	if !found || !plugin.IsValidAppID(pluginID) || sourceID == "" || strings.Contains(sourceID, "/") || hasControl(sourceID) {
		return "", "", false
	}
	return pluginID, sourceID, true
}

// Open 实现 synctypes.AdapterFactory。授权失败 → SOURCE_FORBIDDEN；其它失败 → TEMPORARY。
func (f *Factory) Open(ctx context.Context, link synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	if f.deps.Caller == nil || f.deps.Grants == nil {
		return nil, adapterErr(synctypes.ErrTemporary, errors.New("provideradapter: not configured"))
	}
	if link.Kind != synctypes.KindCalendar && link.Kind != synctypes.KindContacts {
		return nil, adapterErr(synctypes.ErrUnsupported, errors.New("provideradapter: unsupported kind"))
	}
	pluginID, sourceID, ok := ParseEndpoint(link.Endpoint)
	if !ok {
		return nil, adapterErr(synctypes.ErrRejected, errors.New("provideradapter: malformed provider endpoint"))
	}
	if aerr := f.safeModeCheck(ctx); aerr != nil {
		return nil, aerr
	}
	b, err := f.deps.Grants.Resolve(ctx, link.Owner, link.Kind, pluginID, sourceID)
	if err != nil {
		return nil, f.grantError(err, false)
	}
	a := &adapter{f: f, link: link, b: b}
	if err := f.deps.Grants.Check(ctx, link.Owner, b, false); err != nil {
		return nil, f.grantError(err, false)
	}
	return a, nil
}

func (f *Factory) grantError(err error, uncertain bool) *synctypes.AdapterError {
	if errors.Is(err, ErrGrantRevoked) {
		return &synctypes.AdapterError{Code: synctypes.ErrSourceForbidden, Cause: ErrGrantRevoked, Uncertain: uncertain}
	}
	return &synctypes.AdapterError{Code: synctypes.ErrTemporary, Cause: err, Uncertain: uncertain}
}

func (f *Factory) safeModeCheck(ctx context.Context) *synctypes.AdapterError {
	if f.deps.SafeMode == nil {
		return nil
	}
	active, err := f.deps.SafeMode(ctx)
	if err != nil {
		return adapterErr(synctypes.ErrTemporary, err) // 读不到状态：fail closed
	}
	if active {
		return adapterErr(synctypes.ErrTemporary, ErrSafeMode)
	}
	return nil
}

type adapter struct {
	f    *Factory
	link synctypes.LinkRef
	b    Binding

	itemLimit    int  // 当前生效的单条上限（声明，describe 之后进一步收紧）
	suppressOK   bool // describe 声明了 suppress_notifications
	describeDone bool // 本实例是否已 describe 过
}

var _ synctypes.SpokeAdapter = (*adapter)(nil)

func (a *adapter) limit() int {
	if a.itemLimit > 0 {
		return a.itemLimit
	}
	return declItemBytes(a.b.Decl)
}

func isWriteOp(op string) bool {
	return op == plugingo.SourceSyncOpUpsert || op == plugingo.SourceSyncOpDelete
}

// invoke 完成一次完整的受控调用：安全模式 → 授权 → 配额 → 调用（带契约超时）→ 授权复核 → 错误映射 → 解码。
func (a *adapter) invoke(ctx context.Context, op string, payload, out any) error {
	write := isWriteOp(op)
	if err := ctx.Err(); err != nil {
		return err
	}
	if aerr := a.f.safeModeCheck(ctx); aerr != nil {
		return aerr
	}
	if err := a.f.deps.Grants.Check(ctx, a.link.Owner, a.b, write); err != nil {
		return a.f.grantError(err, false)
	}
	if wait, ok := a.f.quota.take(a.quotaKey(), declOps(a.b.Decl)); !ok {
		return &synctypes.AdapterError{Code: synctypes.ErrRateLimited, RetryAfter: wait}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return adapterErr(synctypes.ErrRejected, err)
	}
	cctx, cancel := context.WithTimeout(ctx, contracts.ProviderTimeout(a.b.Contract))
	defer cancel()
	resp, err := a.f.deps.Caller.Call(cctx, a.b.PluginID, plugingo.ProviderRequest{
		Contract: a.b.Contract, ID: a.b.Decl.ID, Operation: op, RequestID: newCallID(),
		MailboxID: a.link.Owner.MailboxID, Payload: raw,
	})
	if err != nil {
		return a.mapCallError(ctx, err, write)
	}
	// 调用返回后再复核一次：撤权发生在调用期间时，结果作废（写操作可能已落地 → Uncertain）。
	if gerr := a.f.deps.Grants.Check(ctx, a.link.Owner, a.b, write); gerr != nil {
		return a.f.grantError(gerr, write)
	}
	if aerr := a.mapResponseError(resp); aerr != nil {
		return aerr
	}
	// 写请求已经成功应答之后才发现响应畸形：写可能已落地，标 Uncertain，下一轮读回对账。
	if len(resp.Data) > maxResponseBytes {
		aerr := tooLarge(errTooLargeBody)
		aerr.Uncertain = write
		return aerr
	}
	if aerr := decodeData(resp.Data, out); aerr != nil {
		aerr.Uncertain = write
		return aerr
	}
	return nil
}

func (a *adapter) quotaKey() string {
	return strings.Join([]string{itoa(a.link.Owner.TenantID), itoa(a.link.Owner.MailboxID), a.b.PluginID, a.b.SourceID}, "|")
}

func itoa(n int64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = digits[n%10]
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func newCallID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		sum := sha256.Sum256([]byte(time.Now().String()))
		copy(b[:], sum[:])
	}
	return "sync-" + hex.EncodeToString(b[:])
}

// mapCallError 折算传输层错误。写请求一旦可能已发出就标 Uncertain（核心不会盲目重放，下一轮读回对账）。
func (a *adapter) mapCallError(ctx context.Context, err error, write bool) error {
	// 调用方自己取消：原样返回，引擎按「未发出 / 本地取消」处理，不计入主机故障。
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return err
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return &synctypes.AdapterError{Code: synctypes.ErrTimeout, Uncertain: write, Cause: context.DeadlineExceeded}
	case errors.Is(err, remote.ErrRateLimited):
		return &synctypes.AdapterError{Code: synctypes.ErrRateLimited, Cause: err}
	case errors.Is(err, remote.ErrBreakerOpen), errors.Is(err, remote.ErrBusy), errors.Is(err, remote.ErrBlocked),
		errors.Is(err, remote.ErrDisabled), errors.Is(err, remote.ErrNotConfigured), errors.Is(err, remote.ErrUnsupported),
		errors.Is(err, remote.ErrOfficialOnly), errors.Is(err, remote.ErrNoActiveKey), errors.Is(err, remote.ErrInvalid):
		// 请求根本没有发出：安全重试，不是 Uncertain。
		return &synctypes.AdapterError{Code: synctypes.ErrTemporary, Cause: err}
	}
	// 其余（宿主 5xx、连接中断、远程应答畸形……）：请求可能已被对端应用。
	return &synctypes.AdapterError{Code: synctypes.ErrTemporary, Uncertain: write, Cause: err}
}

const maxRetryAfter = 6 * time.Hour

// mapResponseError 把提供方的 error 码折算成 AdapterError。未知码一律按 TEMPORARY（不信任任意文本）。
func (a *adapter) mapResponseError(resp plugingo.ProviderResponse) *synctypes.AdapterError {
	if resp.OK && resp.Error == "" {
		return nil
	}
	if resp.Error == "" {
		return adapterErr(synctypes.ErrTemporary, errBadBody)
	}
	switch resp.Error {
	case plugingo.SourceSyncErrSourceForbidden:
		return adapterErr(synctypes.ErrSourceForbidden, nil)
	case plugingo.SourceSyncErrWriteForbidden:
		return adapterErr(synctypes.ErrWriteForbidden, nil)
	case plugingo.SourceSyncErrAuthExpired:
		// 凭据失效：核心码是 AUTH_FAILED（→ API SYNC_AUTH_FAILED），链路 needs_attention，不吊销授权。
		return adapterErr(synctypes.ErrAuthFailed, nil)
	case plugingo.SourceSyncErrPreconditionFailed:
		return adapterErr(synctypes.ErrPreconditionFailed, nil)
	case plugingo.SourceSyncErrRateLimited:
		return &synctypes.AdapterError{Code: synctypes.ErrRateLimited, RetryAfter: retryAfter(resp.Data)}
	case plugingo.SourceSyncErrTooLarge:
		return adapterErr(synctypes.ErrTooLarge, nil)
	case plugingo.SourceSyncErrRejected:
		return adapterErr(synctypes.ErrRejected, nil)
	case plugingo.SourceSyncErrUnsupported:
		return adapterErr(synctypes.ErrUnsupported, nil)
	case "EXPORT_MISSING":
		// 未实现 on_source_sync：视为未声明该能力（不是故障，也不应计入熔断）。
		return adapterErr(synctypes.ErrUnsupported, ErrExportMissing)
	default: // TEMPORARY 与一切未知码
		return adapterErr(synctypes.ErrTemporary, nil)
	}
}

func retryAfter(data json.RawMessage) time.Duration {
	if len(data) == 0 || len(data) > 1024 {
		return 0
	}
	var v struct {
		RetryAfterMS int64 `json:"retry_after_ms"`
	}
	if json.Unmarshal(data, &v) != nil || v.RetryAfterMS <= 0 {
		return 0
	}
	d := time.Duration(v.RetryAfterMS) * time.Millisecond
	if d <= 0 || d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

// Describe 实现 synctypes.SpokeAdapter。
func (a *adapter) Describe(ctx context.Context) (synctypes.Capabilities, error) {
	var r plugingo.SourceSyncDescribeResult
	if err := a.invoke(ctx, plugingo.SourceSyncOpDescribe, struct{}{}, &r); err != nil {
		return synctypes.Capabilities{}, err
	}
	caps, aerr := convertDescribe(r, a.b)
	if aerr != nil {
		return synctypes.Capabilities{}, aerr
	}
	a.itemLimit = caps.MaxItemBytes
	a.suppressOK = caps.Scheduling.SuppressNotifications
	a.describeDone = true
	return caps, nil
}

// Changes 实现 synctypes.SpokeAdapter。
func (a *adapter) Changes(ctx context.Context, cursor string, limit int) (synctypes.Delta, error) {
	if limit <= 0 || limit > plugingo.SourceSyncMaxChangesLimit {
		limit = plugingo.SourceSyncMaxChangesLimit
	}
	if !validCursor(cursor) {
		return synctypes.Delta{}, adapterErr(synctypes.ErrRejected, errBadCursor)
	}
	var r plugingo.SourceSyncChangesResult
	if err := a.invoke(ctx, plugingo.SourceSyncOpChanges, plugingo.SourceSyncChangesRequest{Cursor: cursor, Limit: limit}, &r); err != nil {
		return synctypes.Delta{}, err
	}
	d, aerr := convertChanges(r, a.limit())
	if aerr != nil {
		return synctypes.Delta{}, aerr
	}
	return d, nil
}

// Fetch 实现 synctypes.SpokeAdapter。超过批大小的请求被切成多批；任一批被拒整个调用失败（不部分返回）。
func (a *adapter) Fetch(ctx context.Context, keys []string) ([]synctypes.RemoteItem, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	asked := make(map[string]struct{}, len(keys))
	order := make([]string, 0, len(keys))
	for _, k := range keys {
		if !validKey(k) {
			return nil, adapterErr(synctypes.ErrRejected, errBadKey)
		}
		if _, dup := asked[k]; !dup {
			asked[k] = struct{}{}
			order = append(order, k)
		}
	}
	batch := min(declBatch(a.b.Decl), maxFetchKeys)
	var out []synctypes.RemoteItem
	for start := 0; start < len(order); start += batch {
		chunk := order[start:min(start+batch, len(order))]
		want := make(map[string]struct{}, len(chunk))
		for _, k := range chunk {
			want[k] = struct{}{}
		}
		var r plugingo.SourceSyncFetchResult
		if err := a.invoke(ctx, plugingo.SourceSyncOpFetch, plugingo.SourceSyncFetchRequest{Keys: chunk}, &r); err != nil {
			return nil, err
		}
		items, aerr := convertFetch(r, want, a.limit())
		if aerr != nil {
			return nil, aerr
		}
		out = append(out, items...)
	}
	return out, nil
}

// intent 校验并转换调度意图。无意图（nil）= 非调度类条目：线上不带 scheduling 字段，提供方不得通知任何人。
func (a *adapter) intent(ctx context.Context, s *synctypes.SchedulingIntent, withScope bool) (*plugingo.SourceSyncSchedulingIntent, error) {
	if s == nil {
		return nil, nil //nolint:nilnil // nil 意图是合法结果（非调度类写入）
	}
	if a.b.Kind != synctypes.KindCalendar {
		return nil, adapterErr(synctypes.ErrRejected, errNoScheduling)
	}
	// 提供方不得在核心未确认时自行发送通知：没有核心确认令牌的调度类写入在调用之前就被拒绝。
	if s.ConfirmID <= 0 {
		return nil, adapterErr(synctypes.ErrRejected, errConfirmMissing)
	}
	notify := s.Notify
	switch notify {
	case "", "default":
		notify = "default"
	case "suppress":
		ok, err := a.suppressAllowed(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, adapterErr(synctypes.ErrUnsupported, nil)
		}
	default:
		return nil, adapterErr(synctypes.ErrRejected, nil)
	}
	out := &plugingo.SourceSyncSchedulingIntent{Notify: notify, ConfirmID: s.ConfirmID}
	if withScope {
		switch s.Scope {
		case "", "this", "all":
			out.Scope = s.Scope
		default:
			return nil, adapterErr(synctypes.ErrRejected, nil)
		}
	}
	return out, nil
}

// suppressAllowed 只在提供方声明了 suppress_notifications 时才放行（必要时先 describe 一次确认）。
func (a *adapter) suppressAllowed(ctx context.Context) (bool, error) {
	if !a.describeDone {
		if _, err := a.Describe(ctx); err != nil {
			return false, err
		}
	}
	return a.suppressOK, nil
}

func (a *adapter) scheduleResults(in []plugingo.SourceSyncScheduleResult, intent *plugingo.SourceSyncSchedulingIntent) ([]synctypes.ScheduleResult, *synctypes.AdapterError) {
	// 「scheduling 字段只在调度类条目出现」：没有调度意图的写入不应带投递结果，直接忽略。
	if intent == nil || len(in) == 0 {
		return nil, nil
	}
	if len(in) > maxScheduleRes {
		return nil, tooLarge(errTooManyItems)
	}
	var salt []byte
	if a.f.deps.SaltFor != nil {
		salt = a.f.deps.SaltFor(a.link.Owner.TenantID)
	}
	var out []synctypes.ScheduleResult
	for _, r := range in {
		code, ok := scheduleStatus(r.Status)
		if !ok {
			return nil, incomplete(errBadStatus)
		}
		addr := normAddress(r.Address)
		// 明文地址只在此处短暂存在：哈希后丢弃；提供方自带的 address_hash 不可信（它没有租户盐），一律忽略。
		if code == "" || addr == "" || len(addr) > maxAddressBytes || len(salt) == 0 {
			continue
		}
		out = append(out, synctypes.ScheduleResult{AddressHash: hashAddress(salt, addr), Status: code})
	}
	return out, nil
}

func hashAddress(salt []byte, normalized string) [32]byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(normalized))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Upsert 实现 synctypes.SpokeAdapter。
func (a *adapter) Upsert(ctx context.Context, op synctypes.UpsertOp) (synctypes.UpsertResult, error) {
	if op.RequestID == "" || len(op.RequestID) > 256 || hasControl(op.RequestID) {
		return synctypes.UpsertResult{}, adapterErr(synctypes.ErrRejected, nil)
	}
	if op.Key != "" && !validKey(op.Key) {
		return synctypes.UpsertResult{}, adapterErr(synctypes.ErrRejected, errBadKey)
	}
	if !validETag(op.IfMatch) {
		return synctypes.UpsertResult{}, adapterErr(synctypes.ErrRejected, errBadETag)
	}
	if len(op.Content) == 0 || strings.ContainsRune(string(op.Content), 0) {
		return synctypes.UpsertResult{}, adapterErr(synctypes.ErrRejected, errBadContent)
	}
	if len(op.Content) > a.limit() {
		return synctypes.UpsertResult{}, tooLarge(errTooLargeItem)
	}
	intent, err := a.intent(ctx, op.Scheduling, true)
	if err != nil {
		return synctypes.UpsertResult{}, err
	}
	var r plugingo.SourceSyncUpsertResult
	req := plugingo.SourceSyncUpsertRequest{Key: op.Key, IfMatch: op.IfMatch, IfNoneMatch: op.IfNoneMatch,
		Content: string(op.Content), RequestID: op.RequestID, Scheduling: intent}
	if err := a.invoke(ctx, plugingo.SourceSyncOpUpsert, req, &r); err != nil {
		return synctypes.UpsertResult{}, err
	}
	if !validKey(r.Key) || !validETag(r.ETag) {
		return synctypes.UpsertResult{}, a.uncertain(incomplete(errBadKey))
	}
	if op.Key != "" && r.Key != op.Key {
		return synctypes.UpsertResult{}, a.uncertain(incomplete(errKeyMoved))
	}
	switch r.Status {
	case "created", "updated", "unchanged":
	default:
		return synctypes.UpsertResult{}, a.uncertain(incomplete(errBadStatus))
	}
	if aerr := checkContent(r.Content, a.limit()); aerr != nil {
		return synctypes.UpsertResult{}, a.uncertain(aerr)
	}
	results, aerr := a.scheduleResults(r.ScheduleResults, intent)
	if aerr != nil {
		return synctypes.UpsertResult{}, a.uncertain(aerr)
	}
	out := synctypes.UpsertResult{Key: r.Key, ETag: r.ETag, Status: r.Status, ScheduleResults: results}
	if r.Content != "" {
		out.Content = []byte(r.Content)
	}
	return out, nil
}

// uncertain 把写请求之后才发现的响应畸形标记为「写可能已落地」：引擎保持 inflight，下一轮读回对账，不盲目重放。
func (a *adapter) uncertain(e *synctypes.AdapterError) *synctypes.AdapterError {
	e.Uncertain = true
	return e
}

// Delete 实现 synctypes.SpokeAdapter。
func (a *adapter) Delete(ctx context.Context, op synctypes.DeleteOp) (synctypes.DeleteResult, error) {
	if op.RequestID == "" || len(op.RequestID) > 256 || hasControl(op.RequestID) {
		return synctypes.DeleteResult{}, adapterErr(synctypes.ErrRejected, nil)
	}
	if !validKey(op.Key) {
		return synctypes.DeleteResult{}, adapterErr(synctypes.ErrRejected, errBadKey)
	}
	if !validETag(op.IfMatch) {
		return synctypes.DeleteResult{}, adapterErr(synctypes.ErrRejected, errBadETag)
	}
	intent, err := a.intent(ctx, op.Scheduling, false)
	if err != nil {
		return synctypes.DeleteResult{}, err
	}
	var r plugingo.SourceSyncDeleteResult
	req := plugingo.SourceSyncDeleteRequest{Key: op.Key, IfMatch: op.IfMatch, RequestID: op.RequestID, Scheduling: intent}
	if err := a.invoke(ctx, plugingo.SourceSyncOpDelete, req, &r); err != nil {
		return synctypes.DeleteResult{}, err
	}
	if r.Status != "deleted" && r.Status != "already_deleted" {
		return synctypes.DeleteResult{}, a.uncertain(incomplete(errBadStatus))
	}
	results, aerr := a.scheduleResults(r.ScheduleResults, intent)
	if aerr != nil {
		return synctypes.DeleteResult{}, a.uncertain(aerr)
	}
	return synctypes.DeleteResult{Status: r.Status, ScheduleResults: results}, nil
}
