// Package conformance 是 source.calendar.sync@1 / source.contacts.sync@1 提供方的一致性套件
// （设计 §11.3、附录 C·T3b；`urmailctl provider conformance` 的核心）。
//
// 套件把「核心会怎样对待你的提供方」原样演练一遍：它通过与生产同一个适配器（provideradapter）发起调用，
// 所以提供方违反契约的地方——畸形键、重复键、超限响应、游标不前进、幂等性缺失——会在这里以与生产一致的方式暴露。
// 它只用 Target.Call 这一个函数访问提供方：本地 WASM、远程 HTTPS 服务、进程内参考实现都能被测试。
//
// 套件会对被测来源**写入并删除**少量以 `conformance-` 开头的测试条目；请指向测试账号，不要指向生产数据。
package conformance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Level 是一致性项的级别：must 失败 = 核心不会接受该提供方；should 失败 = 建议修复（--strict 下也算失败）。
type Level string

// 一致性项级别。
const (
	Must   Level = "must"
	Should Level = "should"
)

// Status 是一致性项的结果。
type Status string

// 一致性项结果。
const (
	Pass Status = "pass"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Result 是一项检查的结果。Detail 不含条目内容、键或地址。
type Result struct {
	Name   string `json:"name"`
	Level  Level  `json:"level"`
	Status Status `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Report 是一次完整运行的结果。
type Report struct {
	Contract string   `json:"contract"`
	Results  []Result `json:"results"`
}

// Counts 返回各状态的条数（按级别区分失败）。
func (r Report) Counts() (pass, mustFail, shouldFail, skipped int) {
	for _, x := range r.Results {
		switch {
		case x.Status == Pass:
			pass++
		case x.Status == Skip:
			skipped++
		case x.Level == Must:
			mustFail++
		default:
			shouldFail++
		}
	}
	return
}

// OK 报告是否通过：任一 must 失败即不通过；strict 下 should 失败也不通过。
func (r Report) OK(strict bool) bool {
	_, m, s, _ := r.Counts()
	return m == 0 && (!strict || s == 0)
}

// Result 按名字取结果（测试用）。
func (r Report) Result(name string) (Result, bool) {
	for _, x := range r.Results {
		if x.Name == name {
			return x, true
		}
	}
	return Result{}, false
}

// CallFunc 是对提供方的一次调用（等价于 plugin.ProviderClient.Call 去掉 pluginID）。
type CallFunc func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error)

// Target 描述被测提供方。
type Target struct {
	Contract   string // source.calendar.sync@1 | source.contacts.sync@1
	ProviderID string // 清单里同步声明的 id；缺省 "conformance"
	MailboxID  int64  // 用于测试的邮箱；缺省 1（隔离检查另用 MailboxID+1）
	Call       CallFunc
	// Decl 是清单里的同步声明；缺省取全部 features、批 50、单条 256 KiB。
	Decl plugingo.SourceSyncDecl
	// Timeout 是单次调用上限，缺省 20 秒（契约超时）。
	Timeout time.Duration
}

// HandlerTarget 把进程内的 SourceSyncHandler 包成 Target（经 HandleSourceSync，并做一次 JSON 往返以模拟 WASM 边界）。
func HandlerTarget(contract string, h plugingo.SourceSyncHandler) Target {
	return Target{Contract: contract, Call: func(_ context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		raw, err := json.Marshal(req)
		if err != nil {
			return plugingo.ProviderResponse{}, err
		}
		var in plugingo.ProviderRequest
		if err := json.Unmarshal(raw, &in); err != nil {
			return plugingo.ProviderResponse{}, err
		}
		out := plugingo.HandleSourceSync(in, h)
		raw, err = json.Marshal(out)
		if err != nil {
			return plugingo.ProviderResponse{}, err
		}
		var resp plugingo.ProviderResponse
		return resp, json.Unmarshal(raw, &resp)
	}}
}

// stableErrors 是契约规定的稳定错误码集合（线上不得出现其它码）。
var stableErrors = map[string]bool{
	plugingo.SourceSyncErrSourceForbidden: true, plugingo.SourceSyncErrWriteForbidden: true, plugingo.SourceSyncErrAuthExpired: true,
	plugingo.SourceSyncErrPreconditionFailed: true, plugingo.SourceSyncErrRateLimited: true, plugingo.SourceSyncErrTooLarge: true,
	plugingo.SourceSyncErrRejected: true, plugingo.SourceSyncErrUnsupported: true, plugingo.SourceSyncErrTemporary: true,
}

// allowAll 是套件内的授权器：套件测的是提供方，不是授权。
type allowAll struct{ b provideradapter.Binding }

func (g allowAll) Resolve(context.Context, synctypes.Owner, synctypes.Kind, string, string) (provideradapter.Binding, error) {
	return g.b, nil
}
func (allowAll) Check(context.Context, synctypes.Owner, provideradapter.Binding, bool) error {
	return nil
}

var errSkip = errors.New("skip")

type runner struct {
	t      Target
	kind   synctypes.Kind
	ad     synctypes.SpokeAdapter
	res    []Result
	tag    string
	seen   []string // 线上出现过的非 OK 错误码
	maxRaw int
	// 跨步骤状态
	caps      synctypes.Capabilities
	described bool
	cursor    string
	key       string
	etag      string
	before    int
	created   bool
}

// Run 运行一致性套件。ctx 取消时尽快返回已完成的部分。
func Run(ctx context.Context, t Target) Report {
	rep := Report{Contract: t.Contract}
	kind, ok := map[string]synctypes.Kind{plugingo.ProviderCalendarSync: synctypes.KindCalendar, plugingo.ProviderContactsSync: synctypes.KindContacts}[t.Contract]
	if !ok || t.Call == nil {
		rep.Results = []Result{{Name: "target", Level: Must, Status: Fail, Detail: "unknown contract or missing Call function"}}
		return rep
	}
	if t.ProviderID == "" {
		t.ProviderID = "conformance"
	}
	if t.MailboxID <= 0 {
		t.MailboxID = 1
	}
	if t.Timeout <= 0 {
		t.Timeout = 20 * time.Second
	}
	if t.Decl.ID == "" {
		t.Decl = plugingo.SourceSyncDecl{ID: t.ProviderID, SourceID: "conformance-source",
			Features: []string{plugingo.SourceSyncFeatureChanges, plugingo.SourceSyncFeatureETag, plugingo.SourceSyncFeatureDelete, plugingo.SourceSyncFeatureMultiget}}
	}
	if t.Decl.SourceID == "" {
		t.Decl.SourceID = "conformance-source"
	}
	r := &runner{t: t, kind: kind, tag: randHex(4)}
	binding := provideradapter.Binding{PluginID: "conformance-app", SourceID: t.Decl.SourceID, Kind: kind, Contract: t.Contract, Decl: t.Decl}
	factory := provideradapter.NewFactory(provideradapter.Deps{
		Caller:  callerFunc(r.recordingCall),
		Grants:  allowAll{b: binding},
		SaltFor: func(int64) []byte { return []byte("conformance-salt") },
	})
	link := synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: t.MailboxID}, Kind: kind,
		Endpoint: "provider://conformance-app/" + t.Decl.SourceID, Direction: "both"}
	ad, err := factory.Open(ctx, link)
	if err != nil {
		rep.Results = []Result{{Name: "target", Level: Must, Status: Fail, Detail: "cannot open adapter: " + errText(err)}}
		return rep
	}
	r.ad = ad
	r.steps(ctx)
	r.cleanup(ctx)
	rep.Results = r.res
	return rep
}

type callerFunc CallFunc

func (f callerFunc) Call(ctx context.Context, _ string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	return f(ctx, req)
}

func (r *runner) recordingCall(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, r.t.Timeout)
	defer cancel()
	resp, err := r.t.Call(ctx, req)
	if err == nil {
		if !resp.OK && resp.Error != "" {
			r.seen = append(r.seen, resp.Error)
		}
		r.maxRaw = max(r.maxRaw, len(resp.Data))
	}
	return resp, err
}

// raw 发一次不经适配器校验的线上调用（用于测提供方自己的拒绝行为）。
func (r *runner) raw(ctx context.Context, mailbox int64, op string, payload any) (plugingo.ProviderResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	return r.recordingCall(ctx, plugingo.ProviderRequest{Contract: r.t.Contract, ID: r.t.Decl.ID, Operation: op,
		RequestID: "conformance-raw-" + r.tag, MailboxID: mailbox, Payload: body})
}

func (r *runner) check(name string, level Level, fn func() error) {
	err := fn()
	switch {
	case err == nil:
		r.res = append(r.res, Result{Name: name, Level: level, Status: Pass})
	case errors.Is(err, errSkip):
		r.res = append(r.res, Result{Name: name, Level: level, Status: Skip, Detail: strings.TrimPrefix(strings.TrimPrefix(err.Error(), "skip"), ": ")})
	default:
		r.res = append(r.res, Result{Name: name, Level: level, Status: Fail, Detail: errText(err)})
	}
}

func skipf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errSkip, fmt.Sprintf(format, a...))
}

// errText 只输出稳定码与固定说明，不含条目内容。
func errText(err error) string {
	var ae *synctypes.AdapterError
	if errors.As(err, &ae) {
		if ae.Cause != nil {
			return string(ae.Code) + ": " + ae.Cause.Error()
		}
		return string(ae.Code)
	}
	return err.Error()
}

func isCode(err error, codes ...synctypes.ErrorCode) bool {
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) {
		return false
	}
	for _, c := range codes {
		if ae.Code == c {
			return true
		}
	}
	return false
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// sample 生成一条测试条目（calendar：VEVENT；contacts：vCard 3.0）。
func (r *runner) sample(n int, rev string) string {
	id := fmt.Sprintf("conformance-%s-%d", r.tag, n)
	if r.kind == synctypes.KindContacts {
		return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:Conformance " + id + " " + rev + "\r\nN:Conformance;" + id + ";;;\r\nEND:VCARD\r\n"
	}
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//urMail//conformance//EN\r\nBEGIN:VEVENT\r\nUID:" + id + "@conformance.invalid\r\n" +
		"DTSTAMP:20260101T000000Z\r\nDTSTART:20260102T090000Z\r\nDTEND:20260102T100000Z\r\nSUMMARY:Conformance " + id + " " + rev + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func (r *runner) listing(ctx context.Context) (keys map[string]bool, final synctypes.Delta, err error) {
	keys = map[string]bool{}
	cursor := ""
	for page := 0; page < 100; page++ {
		d, e := r.ad.Changes(ctx, cursor, 200)
		if e != nil {
			return nil, final, e
		}
		if page == 0 && d.CursorReset {
			return nil, final, errors.New("provider answered cursor_reset to an empty cursor")
		}
		for _, it := range d.Items {
			keys[it.Key] = true
		}
		final = d
		if !d.HasMore {
			return keys, final, nil
		}
		if d.NextCursor == cursor {
			return nil, final, errors.New("changes cursor did not advance while has_more=true")
		}
		cursor = d.NextCursor
	}
	return nil, final, errors.New("listing did not terminate within 100 pages")
}

func (r *runner) steps(ctx context.Context) {
	r.check("describe", Must, func() error {
		c, err := r.ad.Describe(ctx)
		if err != nil {
			return err
		}
		r.caps, r.described = c, true
		return nil
	})
	r.check("unknown_operation_rejected", Must, func() error {
		resp, err := r.raw(ctx, r.t.MailboxID, "conformance-unknown-op", struct{}{})
		if err != nil {
			return err
		}
		if resp.OK {
			return errors.New("an unknown operation was accepted")
		}
		return nil
	})
	var firstKeys map[string]bool
	r.check("changes.initial_listing", Must, func() error {
		keys, final, err := r.listing(ctx)
		if err != nil {
			return err
		}
		firstKeys = keys
		r.cursor = final.NextCursor
		return nil
	})
	r.check("changes.full_complete_on_last_page", Should, func() error {
		if firstKeys == nil {
			return skipf("no listing")
		}
		_, final, err := r.listing(ctx)
		if err != nil {
			return err
		}
		if final.Mode == "full" && !final.FullComplete {
			return errors.New("the last page of a full listing must set full_complete=true, otherwise the core never applies deletions")
		}
		return nil
	})
	r.check("changes.limit_respected", Should, func() error {
		d, err := r.ad.Changes(ctx, "", 1)
		if err != nil {
			return err
		}
		if len(d.Items) > 1 {
			return fmt.Errorf("limit=1 returned %d items", len(d.Items))
		}
		return nil
	})
	r.check("changes.cursor_reset_on_unknown_cursor", Must, func() error {
		d, err := r.ad.Changes(ctx, "conformance-invalid-cursor-"+r.tag, 200)
		if err != nil {
			return fmt.Errorf("an unknown cursor must be answered with cursor_reset=true (or a full listing), got %w", err)
		}
		if !d.CursorReset && d.Mode != "full" {
			return errors.New("an unknown cursor was accepted as a delta cursor")
		}
		return nil
	})
	r.writeSteps(ctx, firstKeys)
	r.check("errors.stable_codes", Must, func() error {
		for _, c := range r.seen {
			if !stableErrors[c] {
				return fmt.Errorf("provider returned a non-contract error code %q", sanitizeCode(c))
			}
		}
		return nil
	})
	r.check("responses.bounded", Must, func() error {
		if r.maxRaw > plugingo.SourceSyncMaxResponseBytes {
			return fmt.Errorf("a response was %d bytes (limit %d)", r.maxRaw, plugingo.SourceSyncMaxResponseBytes)
		}
		return nil
	})
}

func sanitizeCode(c string) string {
	if len(c) > 40 {
		c = c[:40]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return '?'
		}
		return r
	}, c)
}

func (r *runner) writeSteps(ctx context.Context, firstKeys map[string]bool) {
	writable := r.described && r.caps.CanWrite
	skipRO := func() error { return skipf("provider is read-only (can_write=false)") }
	r.check("read_only.writes_forbidden", Must, func() error {
		if !r.described || r.caps.CanWrite {
			return skipf("provider is writable")
		}
		_, err := r.ad.Upsert(ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(r.sample(0, "ro")), RequestID: "conformance-ro-" + r.tag})
		if !isCode(err, synctypes.ErrWriteForbidden) {
			return fmt.Errorf("a read-only provider must answer WRITE_FORBIDDEN, got %v", errOrNil(err))
		}
		return nil
	})
	create := synctypes.UpsertOp{IfNoneMatch: true, RequestID: "conformance-create-" + r.tag}
	create.Content = []byte(r.sample(1, "r1"))
	var first synctypes.UpsertResult
	r.check("upsert.create", Must, func() error {
		if !writable {
			return skipRO()
		}
		res, err := r.ad.Upsert(ctx, create)
		if err != nil {
			return err
		}
		if res.Status != "created" {
			return fmt.Errorf("creating a new item reported status %q", res.Status)
		}
		if res.ETag == "" {
			return errors.New("upsert returned no etag")
		}
		first, r.key, r.etag, r.created = res, res.Key, res.ETag, true
		r.before = len(firstKeys)
		return nil
	})
	r.check("upsert.idempotent_request_id", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		res, err := r.ad.Upsert(ctx, create)
		if err != nil {
			return fmt.Errorf("replaying the same request_id failed: %w", err)
		}
		if res.Key != first.Key {
			return errors.New("replaying the same request_id created a second item (different key)")
		}
		keys, _, err := r.listing(ctx)
		if err != nil {
			return err
		}
		if len(keys) != r.before+1 {
			return fmt.Errorf("replaying the same request_id changed the item count: %d -> %d", r.before+1, len(keys))
		}
		return nil
	})
	r.check("fetch.roundtrip", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		items, err := r.ad.Fetch(ctx, []string{r.key, "conformance-missing-" + r.tag})
		if err != nil {
			return err
		}
		if len(items) != 1 || items[0].Key != r.key || len(items[0].Content) == 0 {
			return fmt.Errorf("fetch returned %d items for one existing and one missing key", len(items))
		}
		return nil
	})
	r.check("changes.delta_reports_upsert", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		if r.cursor == "" {
			return skipf("provider does not issue cursors")
		}
		d, err := r.ad.Changes(ctx, r.cursor, 200)
		if err != nil {
			return err
		}
		if d.CursorReset {
			return errors.New("a cursor issued moments ago was reported as reset")
		}
		for _, it := range d.Items {
			if it.Key == r.key {
				r.cursor = d.NextCursor
				return nil
			}
		}
		return errors.New("the new item was not reported by changes since the previous cursor")
	})
	r.check("upsert.if_match_stale_rejected", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		_, err := r.ad.Upsert(ctx, synctypes.UpsertOp{Key: r.key, IfMatch: `"conformance-stale"`, Content: []byte(r.sample(1, "stale")), RequestID: "conformance-stale-" + r.tag})
		if !isCode(err, synctypes.ErrPreconditionFailed) {
			return fmt.Errorf("a stale if_match must answer PRECONDITION_FAILED, got %v", errOrNil(err))
		}
		return nil
	})
	r.check("upsert.if_none_match_existing_rejected", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		_, err := r.ad.Upsert(ctx, synctypes.UpsertOp{Key: r.key, IfNoneMatch: true, Content: []byte(r.sample(1, "dup")), RequestID: "conformance-dup-" + r.tag})
		if !isCode(err, synctypes.ErrPreconditionFailed) {
			return fmt.Errorf("create-only on an existing key must answer PRECONDITION_FAILED, got %v", errOrNil(err))
		}
		return nil
	})
	r.check("upsert.update_with_if_match", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		res, err := r.ad.Upsert(ctx, synctypes.UpsertOp{Key: r.key, IfMatch: r.etag, Content: []byte(r.sample(1, "r2")), RequestID: "conformance-update-" + r.tag})
		if err != nil {
			return err
		}
		if res.Status == "created" {
			return errors.New("updating an existing item reported status created")
		}
		r.etag = res.ETag
		return nil
	})
	r.check("upsert.oversize_rejected", Must, func() error {
		if !writable {
			return skipRO()
		}
		big := strings.Repeat("x", plugingo.SourceSyncMaxItemBytes+1)
		resp, err := r.raw(ctx, r.t.MailboxID, plugingo.SourceSyncOpUpsert, plugingo.SourceSyncUpsertRequest{Content: big, RequestID: "conformance-big-" + r.tag})
		if err != nil {
			return err
		}
		if resp.OK {
			return errors.New("an item larger than 256 KiB was accepted")
		}
		if resp.Error != plugingo.SourceSyncErrTooLarge && resp.Error != plugingo.SourceSyncErrRejected {
			return fmt.Errorf("an oversized item must answer TOO_LARGE or REJECTED, got %q", sanitizeCode(resp.Error))
		}
		return nil
	})
	r.check("upsert.invalid_key_rejected", Should, func() error {
		if !writable {
			return skipRO()
		}
		resp, err := r.raw(ctx, r.t.MailboxID, plugingo.SourceSyncOpUpsert, plugingo.SourceSyncUpsertRequest{Key: "bad\nkey", Content: r.sample(2, "badkey"), RequestID: "conformance-badkey-" + r.tag})
		if err != nil {
			return err
		}
		if resp.OK {
			return errors.New("a key containing a line break was accepted")
		}
		return nil
	})
	r.check("upsert.no_notification_without_scheduling", Must, func() error {
		if r.kind != synctypes.KindCalendar {
			return skipf("contacts have no scheduling")
		}
		if !r.created {
			return skipf("no item was created")
		}
		resp, err := r.raw(ctx, r.t.MailboxID, plugingo.SourceSyncOpUpsert, plugingo.SourceSyncUpsertRequest{Key: r.key, IfMatch: r.etag,
			Content: r.sample(1, "r3"), RequestID: "conformance-quiet-" + r.tag})
		if err != nil {
			return err
		}
		if !resp.OK {
			return fmt.Errorf("update failed: %s", sanitizeCode(resp.Error))
		}
		var out plugingo.SourceSyncUpsertResult
		if json.Unmarshal(resp.Data, &out) != nil {
			return errors.New("malformed upsert result")
		}
		if len(out.ScheduleResults) > 0 {
			return errors.New("the provider reported notifications for a write that carried no scheduling confirmation")
		}
		r.etag = out.ETag
		return nil
	})
	r.check("mailbox_isolation", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		other := r.t.MailboxID + 1
		resp, err := r.raw(ctx, other, plugingo.SourceSyncOpFetch, plugingo.SourceSyncFetchRequest{Keys: []string{r.key}})
		if err != nil {
			return err
		}
		if resp.OK {
			var out plugingo.SourceSyncFetchResult
			if json.Unmarshal(resp.Data, &out) == nil && len(out.Items) > 0 {
				return errors.New("an item written for one mailbox is visible to another mailbox")
			}
		}
		return nil
	})
	r.check("delete.idempotent_request_id", Must, func() error {
		if !r.created {
			return skipf("no item was created")
		}
		op := synctypes.DeleteOp{Key: r.key, RequestID: "conformance-delete-" + r.tag}
		if res, err := r.ad.Delete(ctx, op); err != nil || res.Status != "deleted" {
			return fmt.Errorf("deleting an existing item failed: status=%q err=%v", res.Status, errOrNil(err))
		}
		if _, err := r.ad.Delete(ctx, op); err != nil {
			return fmt.Errorf("replaying the same delete request_id failed: %w", err)
		}
		res, err := r.ad.Delete(ctx, synctypes.DeleteOp{Key: r.key, RequestID: "conformance-delete2-" + r.tag})
		if err != nil || res.Status != "already_deleted" {
			return fmt.Errorf("deleting a missing item must answer already_deleted, got status=%q err=%v", res.Status, errOrNil(err))
		}
		r.created = false
		return nil
	})
	r.check("changes.delta_reports_delete", Must, func() error {
		if r.key == "" || r.created {
			return skipf("no deleted item")
		}
		if r.cursor == "" {
			return skipf("provider does not issue cursors")
		}
		d, err := r.ad.Changes(ctx, r.cursor, 200)
		if err != nil {
			return err
		}
		for _, k := range d.Removed {
			if k == r.key {
				return nil
			}
		}
		if d.Mode == "full" || d.CursorReset {
			keys, _, lerr := r.listing(ctx)
			if lerr != nil {
				return lerr
			}
			if !keys[r.key] {
				return nil
			}
		}
		return errors.New("the deleted item was not reported as removed")
	})
}

func errOrNil(err error) string {
	if err == nil {
		return "no error"
	}
	return errText(err)
}

// cleanup 尽力删除遗留的测试条目（失败不影响结果）。
func (r *runner) cleanup(ctx context.Context) {
	if r.created && r.key != "" {
		_, _ = r.ad.Delete(ctx, synctypes.DeleteOp{Key: r.key, RequestID: "conformance-cleanup-" + r.tag})
	}
}
