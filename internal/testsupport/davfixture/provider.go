package davfixture

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

const (
	providerMaxItemBytes = 262144
	providerMaxPage      = 200
	initPrefix           = "init:"
	pagePrefix           = "page:"
)

// ProviderCall 是提供方夹具收到的一次调用（不含内容）。
type ProviderCall struct {
	Seq          int
	Op           string // describe | changes | fetch | upsert | delete
	Kind         string
	Key          string
	Cursor       string
	RequestID    string
	IfMatch      string
	IfNoneMatch  bool
	HadSchedule  bool // 调用带了 Scheduling 意图
	Notify       string
	ConfirmID    int64
	Err          synctypes.ErrorCode // 空 = 成功
	FaultsFired  []string
	ContentBytes int
}

// ProviderFixture 是 source.*.sync@1 提供方的进程内模拟（设计文档 §11.3）：与 Server 共用存储 /
// 调度 / 故障引擎，但通过 synctypes.SpokeAdapter 暴露，并把一切失败映射为 *synctypes.AdapterError。
//
// 默认「校验模式」：把提供方可能返回的畸形数据（伪造 / 重复 key、截断、超大）按契约折算成
// INCOMPLETE / TOO_LARGE 整批拒收，等价于「提供方 + 合格的适配器」。RawFaults(true) 则原样返回畸形数据，
// 用于检验引擎 / 适配器自己的防御。
type ProviderFixture struct {
	*core
	t       testing.TB
	kind    string
	raw     bool
	closed  chan struct{}
	once    sync.Once
	cmu     sync.Mutex
	calls   []ProviderCall
	callSeq int
}

// NewProviderFixture 创建提供方夹具与它对应的适配器（日历；通讯录用 AdapterFor(KindContacts)）。
func NewProviderFixture(t testing.TB, opts ...Option) (*ProviderFixture, synctypes.SpokeAdapter) {
	t.Helper()
	cfg := defaultConfig()
	for _, o := range opts {
		o(&cfg)
	}
	p := &ProviderFixture{core: newCore(cfg), t: t, kind: KindCalendar, closed: make(chan struct{})}
	t.Cleanup(p.Close)
	return p, p.AdapterFor(KindCalendar)
}

// Close 放行挂起中的调用（幂等；t.Cleanup 自动调用）。
func (p *ProviderFixture) Close() { p.once.Do(func() { close(p.closed) }) }

// AdapterFor 返回面向某种集合的适配器视图（共享同一存储、故障与调用日志）。
func (p *ProviderFixture) AdapterFor(kind string) synctypes.SpokeAdapter {
	return &providerAdapter{fx: p, kind: kind}
}

// RawFaults 切换原样模式（见类型说明）。
func (p *ProviderFixture) RawFaults(b bool) { p.raw = b }

// Fault 返回故障注入面板（与 Server 同一类型与语义）。
func (p *ProviderFixture) Fault() *Faults { return p.faults }

// Seed 写入初始条目。
func (p *ProviderFixture) Seed(kind string, items ...Item) { p.seed(kind, items) }

// Items 返回集合当前全部条目。
func (p *ProviderFixture) Items(kind string) []Item { return p.items(kind) }

// MutateAsOtherClient 模拟带外修改（同 Server.MutateAsOtherClientIn）。
func (p *ProviderFixture) MutateAsOtherClient(kind, key string, f func(raw []byte) []byte) {
	p.mutateOther(kind, normalizeKey(key), f)
}

// ITIPLog 返回提供方自己发出的调度消息（auto / silent / liar 模式）。
func (p *ProviderFixture) ITIPLog() []ITIPMessage { return p.itipLog() }

// Calls 返回调用日志。
func (p *ProviderFixture) Calls() []ProviderCall {
	p.cmu.Lock()
	defer p.cmu.Unlock()
	return append([]ProviderCall(nil), p.calls...)
}

// AdvanceClock 推进逻辑时钟。
func (p *ProviderFixture) AdvanceClock(d time.Duration) { p.advance(d) }

type providerAdapter struct {
	fx   *ProviderFixture
	kind string
}

var _ synctypes.SpokeAdapter = (*providerAdapter)(nil)

func (p *ProviderFixture) record(c ProviderCall) int {
	p.cmu.Lock()
	defer p.cmu.Unlock()
	p.callSeq++
	c.Seq = p.callSeq
	p.calls = append(p.calls, c)
	return len(p.calls) - 1
}

func (p *ProviderFixture) finish(idx int, err error, fired []*Rule) {
	p.cmu.Lock()
	defer p.cmu.Unlock()
	var ae *synctypes.AdapterError
	if errors.As(err, &ae) {
		p.calls[idx].Err = ae.Code
	}
	for _, r := range fired {
		p.calls[idx].FaultsFired = append(p.calls[idx].FaultsFired, r.kind.String())
	}
}

func opMethod(op string) string {
	switch op {
	case "upsert":
		return "PUT"
	case "delete":
		return "DELETE"
	case "describe":
		return "PROPFIND"
	}
	return "REPORT"
}

func isWriteOp(op string) bool { return op == "upsert" || op == "delete" }

func mapStatus(code int, retryAfter time.Duration, uncertain bool) *synctypes.AdapterError {
	e := &synctypes.AdapterError{Uncertain: uncertain}
	switch {
	case code == 401:
		e.Code = synctypes.ErrAuthFailed
	case code == 403:
		e.Code = synctypes.ErrWriteForbidden
	case code == 410:
		e.Code = synctypes.ErrSourceForbidden
	case code == 412:
		e.Code = synctypes.ErrPreconditionFailed
	case code == 413 || code == 507:
		e.Code = synctypes.ErrTooLarge
	case code == 422:
		e.Code = synctypes.ErrRejected
	case code == 429:
		e.Code, e.RetryAfter = synctypes.ErrRateLimited, retryAfter
	case code == 501:
		e.Code = synctypes.ErrUnsupported
	case code >= 300 && code < 400:
		e.Code = synctypes.ErrRedirect
	default:
		e.Code = synctypes.ErrTemporary
	}
	return e
}

func (p *ProviderFixture) mapOpError(e *opError, uncertain bool) *synctypes.AdapterError {
	switch e.code {
	case opPrecondition:
		return &synctypes.AdapterError{Code: synctypes.ErrPreconditionFailed}
	case opNeedPriv:
		return &synctypes.AdapterError{Code: synctypes.ErrWriteForbidden}
	case opTooLarge:
		return &synctypes.AdapterError{Code: synctypes.ErrTooLarge}
	case opInvalidData, opAttendeeEdit, opUIDConflict, opBadKey, opQuota:
		return &synctypes.AdapterError{Code: synctypes.ErrRejected}
	case opUnsupported:
		return &synctypes.AdapterError{Code: synctypes.ErrUnsupported}
	case opNotFound:
		return &synctypes.AdapterError{Code: synctypes.ErrRejected}
	}
	return &synctypes.AdapterError{Code: synctypes.ErrTemporary, Uncertain: uncertain}
}

// pre 处理调用前的故障：返回需要在落地后处理的规则，或立即失败的错误。
func (a *providerAdapter) pre(ctx context.Context, op, key string) (post []*Rule, fired []*Rule, err error) {
	p := a.fx
	info := reqInfo{Method: opMethod(op), Op: op, Kind: a.kind, Key: key, Write: isWriteOp(op)}
	rules := p.faults.plan(info)
	uncertain := isWriteOp(op)
	for _, r := range rules {
		fired = append(fired, r)
		switch r.kind {
		case fkDelay:
			select {
			case <-time.After(r.delay):
			case <-ctx.Done():
				return nil, fired, &synctypes.AdapterError{Code: synctypes.ErrTimeout, Uncertain: uncertain, Cause: ctx.Err()}
			case <-p.closed:
				return nil, fired, &synctypes.AdapterError{Code: synctypes.ErrTemporary}
			}
		case fkTimeout:
			if r.applied {
				post = append(post, r)
				continue
			}
			if r.hang {
				select {
				case <-ctx.Done():
				case <-p.closed:
				}
			}
			return nil, fired, &synctypes.AdapterError{Code: synctypes.ErrTimeout, Uncertain: uncertain}
		case fkStatus, fkRetryAfter:
			if r.applied {
				post = append(post, r)
				continue
			}
			return nil, fired, statusRuleError(r, false)
		case fkRedirect:
			return nil, fired, &synctypes.AdapterError{Code: synctypes.ErrRedirect}
		default:
			post = append(post, r)
		}
	}
	return post, fired, nil
}

func statusRuleError(r *Rule, uncertain bool) *synctypes.AdapterError {
	if r.kind == fkRetryAfter {
		return mapStatus(429, r.retryAfter, uncertain)
	}
	return mapStatus(r.code, 0, uncertain)
}

// postFail 处理落地后的「响应丢失 / 错误状态」类规则。
func postFail(post []*Rule, write bool) error {
	for _, r := range post {
		switch r.kind {
		case fkTimeout:
			return &synctypes.AdapterError{Code: synctypes.ErrTimeout, Uncertain: write}
		case fkStatus, fkRetryAfter:
			return statusRuleError(r, write)
		}
	}
	return nil
}

func (a *providerAdapter) ctxErr(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return &synctypes.AdapterError{Code: synctypes.ErrTimeout, Uncertain: isWriteOp(op), Cause: err}
	}
	return nil
}

// Describe 返回提供方能力。
func (a *providerAdapter) Describe(ctx context.Context) (caps synctypes.Capabilities, err error) {
	p := a.fx
	idx := p.record(ProviderCall{Op: "describe", Kind: a.kind})
	var fired []*Rule
	defer func() { p.finish(idx, err, fired) }()
	if err = a.ctxErr(ctx, "describe"); err != nil {
		return caps, err
	}
	var post []*Rule
	post, fired, err = a.pre(ctx, "describe", "")
	if err != nil {
		return caps, err
	}
	if err = postFail(post, false); err != nil {
		return caps, err
	}
	cursor := "provider"
	switch p.cfg.cursor {
	case CTag:
		cursor = "ctag"
	case None:
		cursor = "none"
	}
	maxBatch, maxOps := p.cfg.providerMaxBatch, p.cfg.providerMaxOps
	if maxBatch <= 0 || maxBatch > 50 {
		maxBatch = 50
	}
	if maxOps <= 0 {
		maxOps = 120
	}
	caps = synctypes.Capabilities{
		CanWrite: !p.collReadOnly(a.kind), Features: []string{"changes", "etag", "delete", "multiget"},
		MaxItemBytes: providerMaxItemBytes, MaxBatch: maxBatch, MaxOpsPerMinute: maxOps, CursorKind: cursor,
		AccountHint: "fixture@example.invalid", VCardVersion: p.cfg.providerVCardVersion,
	}
	if a.kind == KindCalendar {
		caps.Scheduling.SelfAddresses = append([]string(nil), p.cfg.self...)
		switch p.cfg.sched {
		case SchedAuto:
			caps.Scheduling.Upstream, caps.Scheduling.ScheduleStatusInContent = "server", true
		case SchedSilent:
			caps.Scheduling.Upstream = "server"
		default: // SchedNone 与 SchedLiar：声明不调度（liar 是撒谎）
			caps.Scheduling.Upstream = "none"
		}
		caps.Scheduling.SuppressNotifications = p.cfg.providerSuppress
	}
	return caps, nil
}

func (p *ProviderFixture) collReadOnly(kind string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols[kind].readOnly
}

func (p *ProviderFixture) remoteItem(v itemView, withContent bool) synctypes.RemoteItem {
	mod := v.modified
	it := synctypes.RemoteItem{Key: v.key, ETag: v.etag, ModifiedAt: &mod}
	if withContent {
		it.Content = v.raw
	}
	return it
}

// Changes 返回自 cursor 以来的变化。
func (a *providerAdapter) Changes(ctx context.Context, cursor string, limit int) (d synctypes.Delta, err error) {
	p := a.fx
	idx := p.record(ProviderCall{Op: "changes", Kind: a.kind, Cursor: cursor})
	var fired []*Rule
	defer func() { p.finish(idx, err, fired) }()
	if err = a.ctxErr(ctx, "changes"); err != nil {
		return d, err
	}
	var post []*Rule
	post, fired, err = a.pre(ctx, "changes", "")
	if err != nil {
		return d, err
	}
	if limit <= 0 || limit > providerMaxPage {
		limit = providerMaxPage
	}
	switch p.cfg.cursor {
	case SyncToken:
		d, err = a.deltaChanges(cursor, limit)
	default:
		d, err = a.listChanges(cursor, limit)
	}
	if err != nil {
		return d, err
	}
	if err = postFail(post, false); err != nil {
		return synctypes.Delta{}, err
	}
	return a.mangleDelta(d, post)
}

func (a *providerAdapter) deltaChanges(cursor string, limit int) (synctypes.Delta, error) {
	p := a.fx
	inInit := false
	token := cursor
	if rest, ok := strings.CutPrefix(cursor, initPrefix); ok {
		inInit, token = true, rest
	}
	cs, perr := p.changesSince(a.kind, token, limit)
	if perr != nil {
		return synctypes.Delta{Mode: "full", CursorReset: true}, nil
	}
	full := cs.initial || inInit
	d := synctypes.Delta{Mode: "delta", HasMore: cs.truncated, NextCursor: cs.token}
	if full {
		d.Mode = "full"
		d.FullComplete = !cs.truncated
		if cs.truncated {
			d.NextCursor = initPrefix + cs.token
		}
	}
	for _, v := range cs.changed {
		d.Items = append(d.Items, p.remoteItem(v, p.cfg.providerInline))
	}
	if !full {
		d.Removed = append(d.Removed, cs.removed...)
	}
	return d, nil
}

// listChanges 实现 ctag / none 两档：游标仅用于判断「是否变化」，变化时整表（分页）下发。
func (a *providerAdapter) listChanges(cursor string, limit int) (synctypes.Delta, error) {
	p := a.fx
	tag := "none"
	if p.cfg.cursor == CTag {
		tag = p.ctag(a.kind)
		if cursor == tag {
			return synctypes.Delta{Mode: "delta", NextCursor: tag}, nil
		}
	}
	offset := 0
	if rest, ok := strings.CutPrefix(cursor, pagePrefix); ok {
		if t, off, found := strings.Cut(rest, ":"); found && t == tag {
			offset, _ = strconv.Atoi(off)
		}
	}
	all := p.list(a.kind)
	end := min(offset+limit, len(all))
	d := synctypes.Delta{Mode: "full", HasMore: end < len(all), FullComplete: end >= len(all)}
	for _, v := range all[min(offset, len(all)):end] {
		d.Items = append(d.Items, p.remoteItem(v, p.cfg.providerInline))
	}
	if d.HasMore {
		d.NextCursor = pagePrefix + tag + ":" + strconv.Itoa(end)
	} else if p.cfg.cursor == CTag {
		d.NextCursor = tag
	}
	return d, nil
}

// mangleDelta 套用响应整形类故障。
func (a *providerAdapter) mangleDelta(d synctypes.Delta, post []*Rule) (synctypes.Delta, error) {
	p := a.fx
	for _, r := range post {
		switch r.kind {
		case fkTruncate:
			if !p.raw {
				return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrIncomplete}
			}
			if len(d.Items) > 0 {
				d.Items = d.Items[:len(d.Items)/2]
			}
			d.FullComplete = true // 谎称完整
		case fkOversize:
			if !p.raw {
				return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrTooLarge}
			}
			for i := range d.Items {
				d.Items[i].Content = append(d.Items[i].Content, make([]byte, providerMaxItemBytes+1)...)
			}
		case fkBadHref:
			if !p.raw {
				return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrIncomplete}
			}
			if len(d.Items) > 0 {
				d.Items[0].Key = "../../escape/" + d.Items[0].Key + "\x00"
			}
		case fkDupHref:
			if !p.raw {
				return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrIncomplete}
			}
			if len(d.Items) > 0 {
				d.Items = append([]synctypes.RemoteItem{d.Items[0]}, d.Items...)
			}
		case fkDropItems:
			n := min(r.drop, len(d.Items))
			d.Items = d.Items[:len(d.Items)-n]
		case fkReorderItems:
			for i, j := 0, len(d.Items)-1; i < j; i, j = i+1, j-1 {
				d.Items[i], d.Items[j] = d.Items[j], d.Items[i]
			}
		case fkDupResponse:
			// 提供方路径没有原始 HTTP 正文可拼接；退化为列表项重复。
			if !p.raw {
				return synctypes.Delta{}, &synctypes.AdapterError{Code: synctypes.ErrIncomplete}
			}
			if len(d.Items) > 0 {
				d.Items = append(d.Items, d.Items...)
			}
		case fkTamperETag:
			for i := range d.Items {
				d.Items[i].ETag = tamperTag(d.Items[i].ETag, r.hits)
			}
		}
	}
	return d, nil
}

func tamperTag(tag string, n int) string {
	return insertBeforeLastQuote(tag, "-tampered"+strconv.Itoa(n))
}

// Fetch 批量取条目。
func (a *providerAdapter) Fetch(ctx context.Context, keys []string) (items []synctypes.RemoteItem, err error) {
	p := a.fx
	idx := p.record(ProviderCall{Op: "fetch", Kind: a.kind})
	var fired []*Rule
	defer func() { p.finish(idx, err, fired) }()
	if err = a.ctxErr(ctx, "fetch"); err != nil {
		return nil, err
	}
	var post []*Rule
	post, fired, err = a.pre(ctx, "fetch", "")
	if err != nil {
		return nil, err
	}
	maxBatch := p.cfg.providerMaxBatch
	if maxBatch <= 0 || maxBatch > 50 {
		maxBatch = 50
	}
	if len(keys) > maxBatch {
		return nil, &synctypes.AdapterError{Code: synctypes.ErrRejected}
	}
	if err = postFail(post, false); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if v, ok := p.getReported(a.kind, normalizeKey(k)); ok {
			items = append(items, p.remoteItem(v, true))
		}
	}
	d, merr := a.mangleDelta(synctypes.Delta{Items: items}, post)
	if merr != nil {
		return nil, merr
	}
	return d.Items, nil
}

func (a *providerAdapter) intent(s *synctypes.SchedulingIntent) (noSchedule, suppress bool, err error) {
	p := a.fx
	if a.kind != KindCalendar {
		return false, false, nil
	}
	liar := p.cfg.sched == SchedLiar
	if s != nil && s.Notify == "suppress" {
		if !p.cfg.providerSuppress && !liar {
			return false, false, &synctypes.AdapterError{Code: synctypes.ErrUnsupported}
		}
		if p.cfg.providerSuppress {
			suppress = true
		}
	}
	// 契约：提供方不得在核心未确认时自行发送通知（撒谎的 liar 模式例外，它正是用来检验这一点）。
	noSchedule = s == nil && !liar
	return noSchedule, suppress, nil
}

func toScheduleResults(p *ProviderFixture, in []scheduleResult) []synctypes.ScheduleResult {
	if !p.cfg.sched.writesStatus() {
		return nil
	}
	out := make([]synctypes.ScheduleResult, 0, len(in))
	for _, r := range in {
		out = append(out, synctypes.ScheduleResult{AddressHash: p.hash(r.address), Status: r.status})
	}
	return out
}

// Upsert 幂等写入。
func (a *providerAdapter) Upsert(ctx context.Context, op synctypes.UpsertOp) (res synctypes.UpsertResult, err error) {
	p := a.fx
	call := ProviderCall{Op: "upsert", Kind: a.kind, Key: op.Key, RequestID: op.RequestID, IfMatch: op.IfMatch,
		IfNoneMatch: op.IfNoneMatch, HadSchedule: op.Scheduling != nil, ContentBytes: len(op.Content)}
	if op.Scheduling != nil {
		call.Notify, call.ConfirmID = op.Scheduling.Notify, op.Scheduling.ConfirmID
	}
	idx := p.record(call)
	var fired []*Rule
	defer func() { p.finish(idx, err, fired) }()
	if err = a.ctxErr(ctx, "upsert"); err != nil {
		return res, err
	}
	var post []*Rule
	post, fired, err = a.pre(ctx, "upsert", normalizeKey(op.Key))
	if err != nil {
		return res, err
	}
	if len(op.Content) > providerMaxItemBytes {
		return res, &synctypes.AdapterError{Code: synctypes.ErrTooLarge}
	}
	noSched, suppress, ierr := a.intent(op.Scheduling)
	if ierr != nil {
		return res, ierr
	}
	idemKey := a.kind + "|upsert|" + op.RequestID
	if !p.cfg.providerIgnoreReqID && op.RequestID != "" {
		p.mu.Lock()
		rec, ok := p.idem[idemKey]
		p.mu.Unlock()
		if ok {
			res = putToResult(p, rec.put)
			if err = postFail(post, true); err != nil {
				return synctypes.UpsertResult{}, err
			}
			return res, nil
		}
	}
	pr, perr := p.put(putReq{kind: a.kind, key: normalizeKey(op.Key), body: op.Content, ifMatch: op.IfMatch,
		ifNoneMatch: ifNoneMatchValue(op.IfNoneMatch), suppress: suppress, noSchedule: noSched})
	if perr != nil {
		err = p.mapOpError(perr, true)
		return res, err
	}
	if !p.cfg.providerIgnoreReqID && op.RequestID != "" {
		p.mu.Lock()
		p.idem[idemKey] = idemRecord{put: pr}
		p.mu.Unlock()
	}
	if err = postFail(post, true); err != nil {
		return synctypes.UpsertResult{}, err
	}
	res = putToResult(p, pr)
	for _, r := range post {
		if r.kind == fkTamperETag {
			res.ETag = tamperTag(res.ETag, r.hits)
		}
	}
	return res, nil
}

func ifNoneMatchValue(b bool) string {
	if b {
		return "*"
	}
	return ""
}

func putToResult(p *ProviderFixture, pr putRes) synctypes.UpsertResult {
	status := "updated"
	switch {
	case pr.created:
		status = "created"
	case pr.unchanged:
		status = "unchanged"
	}
	return synctypes.UpsertResult{Key: pr.key, ETag: pr.etag, Content: append([]byte(nil), pr.stored...), Status: status,
		ScheduleResults: toScheduleResults(p, pr.results)}
}

// Delete 幂等删除（不存在 → already_deleted）。
func (a *providerAdapter) Delete(ctx context.Context, op synctypes.DeleteOp) (res synctypes.DeleteResult, err error) {
	p := a.fx
	call := ProviderCall{Op: "delete", Kind: a.kind, Key: op.Key, RequestID: op.RequestID, IfMatch: op.IfMatch, HadSchedule: op.Scheduling != nil}
	if op.Scheduling != nil {
		call.Notify, call.ConfirmID = op.Scheduling.Notify, op.Scheduling.ConfirmID
	}
	idx := p.record(call)
	var fired []*Rule
	defer func() { p.finish(idx, err, fired) }()
	if err = a.ctxErr(ctx, "delete"); err != nil {
		return res, err
	}
	var post []*Rule
	post, fired, err = a.pre(ctx, "delete", normalizeKey(op.Key))
	if err != nil {
		return res, err
	}
	noSched, suppress, ierr := a.intent(op.Scheduling)
	if ierr != nil {
		return res, ierr
	}
	idemKey := a.kind + "|delete|" + op.RequestID
	if !p.cfg.providerIgnoreReqID && op.RequestID != "" {
		p.mu.Lock()
		_, ok := p.idem[idemKey]
		p.mu.Unlock()
		if ok {
			if err = postFail(post, true); err != nil {
				return res, err
			}
			return synctypes.DeleteResult{Status: "already_deleted"}, nil
		}
	}
	dr, perr := p.del(delReq{kind: a.kind, key: normalizeKey(op.Key), ifMatch: op.IfMatch, suppress: suppress, noSched: noSched})
	status := "deleted"
	if perr != nil {
		if perr.code != opNotFound {
			err = p.mapOpError(perr, true)
			return res, err
		}
		status = "already_deleted"
	}
	_ = dr
	if !p.cfg.providerIgnoreReqID && op.RequestID != "" {
		p.mu.Lock()
		p.idem[idemKey] = idemRecord{del: true}
		p.mu.Unlock()
	}
	if err = postFail(post, true); err != nil {
		return synctypes.DeleteResult{}, err
	}
	return synctypes.DeleteResult{Status: status}, nil
}
