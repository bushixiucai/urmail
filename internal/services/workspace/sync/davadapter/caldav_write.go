package davadapter

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

func asAdapterError(err error, target **synctypes.AdapterError) bool { return errors.As(err, target) }

const icsContentType = "text/calendar; charset=utf-8"

// validICS 是写入前的最后一道本地闸：只放行形如 iCalendar 对象的文本（补丁器已保证结构，这里防御「上游模块 bug 写出垃圾」）。
func validICS(b []byte) bool {
	if len(b) == 0 || len(b) > maxItemBytes || bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	t := bytes.TrimSpace(b)
	return len(t) >= 30 && bytes.HasPrefix(bytes.ToUpper(t[:15]), []byte("BEGIN:VCALENDAR")) &&
		bytes.HasSuffix(bytes.ToUpper(t), []byte("END:VCALENDAR"))
}

func conditionHeader(name, val string) (http.Header, bool) {
	if val == "" {
		return nil, true
	}
	if len(val) > maxETagBytes || hasControl(val) {
		return nil, false
	}
	return http.Header{name: {val}}, true
}

// Upsert 写入一个条目（创建 / 更新），带 If-None-Match / If-Match 前置条件；写后总是读回，
// 读回的 ETag + 正文才是同步基线（§8 防回环）：服务器规范化改写、新增 X- 属性、写入 SCHEDULE-STATUS 都不会被误判为远端变更。
//
// 幂等：PUT 本身对同一内容幂等；响应丢失后的重试遇到 412 时，读取当前资源，若已是我们写入的内容
// （创建看 UID，更新看规范化后的模型）则视为成功，而不是报冲突。
func (a *calDAV) Upsert(ctx context.Context, op synctypes.UpsertOp) (synctypes.UpsertResult, error) {
	var zero synctypes.UpsertResult
	u, err := a.urlOf(op.Key)
	if err != nil {
		return zero, err
	}
	if op.Scheduling != nil && op.Scheduling.Notify == "suppress" {
		return zero, aerr(synctypes.ErrUnsupported, nil) // 直连 DAV 无法抑制通知（§15.2.5）
	}
	if !validICS(op.Content) {
		if len(op.Content) > maxItemBytes {
			return zero, aerr(synctypes.ErrTooLarge, nil)
		}
		return zero, aerr(synctypes.ErrRejected, errBadItem)
	}
	hdr := http.Header{"Content-Type": {icsContentType}}
	create := op.IfNoneMatch
	switch {
	case create:
		hdr.Set("If-None-Match", "*")
	case op.IfMatch != "":
		h, ok := conditionHeader("If-Match", op.IfMatch)
		if !ok {
			return zero, aerr(synctypes.ErrRejected, errBadItem)
		}
		hdr.Set("If-Match", h.Get("If-Match"))
	}
	r, err := a.c.do(ctx, http.MethodPut, u, hdr, op.Content, doOpts{limit: 1 << 20, write: true})
	if err != nil {
		return zero, err
	}
	replay := false
	if r.status == http.StatusPreconditionFailed {
		rr, rerr := a.recoverPrecondition(ctx, op, u, hdr)
		if rerr != nil {
			return zero, rerr
		}
		r, replay = rr.resp, rr.replay
	}
	if r.status != http.StatusOK && r.status != http.StatusCreated && r.status != http.StatusNoContent {
		return zero, statusError(r, true)
	}
	status := "updated"
	switch {
	case replay:
		status = "unchanged"
		if create {
			status = "created"
		}
	case r.status == http.StatusCreated:
		status = "created"
	}
	return a.readback(ctx, op, u, strings.TrimSpace(r.header.Get("ETag")), status), nil
}

type recovered struct {
	resp   *resp
	replay bool // 远端已是我们要写的内容：本次写入视为早先那次的重放
}

// recoverPrecondition 处理 PUT 的 412。
//   - 创建（If-None-Match: *）：资源已存在。若 UID 与我们要写的一致 ⇒ 上次写入已生效（响应丢失）⇒ 成功。
//   - 更新（If-Match）：读取当前资源：已不存在 ⇒ 412（引擎按「远端已删」处理）；
//     内容（规范化后）与我们要写的一致 ⇒ 重放成功；
//     etag 仍是我们携带的那个且为弱 etag（强比较永不匹配的服务器）⇒ 不带 If-Match 重试一次；
//     否则 ⇒ 真冲突，交还引擎。
func (a *calDAV) recoverPrecondition(ctx context.Context, op synctypes.UpsertOp, u *url.URL, hdr http.Header) (recovered, error) {
	pf := aerr(synctypes.ErrPreconditionFailed, nil)
	cur, gone, err := a.getItem(ctx, op.Key, u)
	if err != nil {
		return recovered{}, err
	}
	if gone {
		return recovered{}, pf
	}
	if op.IfNoneMatch {
		if sameUID(cur.Content, op.Content) {
			return recovered{resp: &resp{status: http.StatusNoContent, header: http.Header{}}, replay: true}, nil
		}
		return recovered{}, pf
	}
	if len(cur.Content) <= maxItemBytes && sameEvent(cur.Content, op.Content) {
		return recovered{resp: &resp{status: http.StatusNoContent, header: http.Header{}}, replay: true}, nil
	}
	if strings.HasPrefix(op.IfMatch, "W/") && cur.ETag == op.IfMatch {
		h2 := hdr.Clone()
		h2.Del("If-Match")
		r, err := a.c.do(ctx, http.MethodPut, u, h2, op.Content, doOpts{limit: 1 << 20, write: true})
		if err != nil {
			return recovered{}, err
		}
		if r.status == http.StatusPreconditionFailed {
			return recovered{}, pf
		}
		return recovered{resp: r}, nil
	}
	return recovered{}, pf
}

// readback 在写成功后读回资源。读回失败不应让「已生效的写入」变成错误：此时返回 PUT 响应里的 etag（可能为空），
// 引擎会自行 Fetch。
func (a *calDAV) readback(ctx context.Context, op synctypes.UpsertOp, u *url.URL, putETag, status string) synctypes.UpsertResult {
	res := synctypes.UpsertResult{Key: op.Key, ETag: putETag, Status: status}
	cur, gone, err := a.getItem(ctx, op.Key, u)
	if err != nil || gone {
		return res
	}
	if putETag != "" && cur.ETag != putETag {
		// 读回的版本不是我们这次写出的版本（并发修改 / 变化型 etag）：不把它当基线，让引擎自行取正文。
		return res
	}
	if cur.ETag != "" {
		res.ETag = cur.ETag
	}
	if len(cur.Content) > maxItemBytes {
		return res
	}
	res.Content = cur.Content
	if a.salt != nil && len(cur.Content) > 0 {
		res.ScheduleResults = scheduleResults(cur.Content, a.salt(a.link.Owner.TenantID))
	}
	return res
}

// scheduleResults 把读回里的 SCHEDULE-STATUS 折成「地址哈希 → 状态码」（地址只以哈希出现）。
func scheduleResults(raw, salt []byte) []synctypes.ScheduleResult {
	m := syncpatch.ScheduleStatusByHash(raw, salt)
	if len(m) == 0 {
		return nil
	}
	out := make([]synctypes.ScheduleResult, 0, len(m))
	for h, code := range m {
		out = append(out, synctypes.ScheduleResult{AddressHash: h, Status: code})
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].AddressHash[:], out[j].AddressHash[:]) < 0 })
	return out
}

// Delete 删除一个条目（带 If-Match）。已不存在 ⇒ already_deleted（响应丢失后的重试因此幂等）。
func (a *calDAV) Delete(ctx context.Context, op synctypes.DeleteOp) (synctypes.DeleteResult, error) {
	var zero synctypes.DeleteResult
	u, err := a.urlOf(op.Key)
	if err != nil {
		return zero, err
	}
	if op.Scheduling != nil && op.Scheduling.Notify == "suppress" {
		return zero, aerr(synctypes.ErrUnsupported, nil)
	}
	hdr := http.Header{}
	if op.IfMatch != "" {
		h, ok := conditionHeader("If-Match", op.IfMatch)
		if !ok {
			return zero, aerr(synctypes.ErrRejected, errBadItem)
		}
		hdr.Set("If-Match", h.Get("If-Match"))
	}
	r, err := a.c.do(ctx, http.MethodDelete, u, hdr, nil, doOpts{limit: 1 << 20, write: true})
	if err != nil {
		return zero, err
	}
	if r.status == http.StatusPreconditionFailed {
		cur, gone, gerr := a.getItem(ctx, op.Key, u)
		if gerr != nil {
			return zero, gerr
		}
		switch {
		case gone:
			return synctypes.DeleteResult{Status: "already_deleted"}, nil
		case strings.HasPrefix(op.IfMatch, "W/") && cur.ETag == op.IfMatch:
			h2 := hdr.Clone()
			h2.Del("If-Match")
			r, err = a.c.do(ctx, http.MethodDelete, u, h2, nil, doOpts{limit: 1 << 20, write: true})
			if err != nil {
				return zero, err
			}
		default:
			return zero, aerr(synctypes.ErrPreconditionFailed, nil)
		}
	}
	switch r.status {
	case http.StatusOK, http.StatusNoContent, http.StatusAccepted:
		return synctypes.DeleteResult{Status: "deleted"}, nil
	case http.StatusNotFound, http.StatusGone:
		return synctypes.DeleteResult{Status: "already_deleted"}, nil
	case http.StatusPreconditionFailed:
		return zero, aerr(synctypes.ErrPreconditionFailed, nil)
	}
	return zero, statusError(r, true)
}

// ---- 内容比对 ----

func sameUID(a, b []byte) bool {
	ea, err1 := collab.ParseICalendar(string(a))
	eb, err2 := collab.ParseICalendar(string(b))
	return err1 == nil && err2 == nil && ea.UID != "" && ea.UID == eb.UID
}

// sameEvent 比较两份 ICS 规范化后的模型（忽略服务器会改写的 SEQUENCE / PARTSTAT）。无法解析时退回逐字节比较。
func sameEvent(a, b []byte) bool {
	ea, err1 := collab.ParseICalendar(string(a))
	eb, err2 := collab.ParseICalendar(string(b))
	if err1 != nil || err2 != nil {
		return bytes.Equal(a, b)
	}
	ea.Sequence, eb.Sequence = 0, 0
	ea.AttendeeStatus, eb.AttendeeStatus = nil, nil
	for i := range ea.Overrides {
		ea.Overrides[i].PartStat = ""
	}
	for i := range eb.Overrides {
		eb.Overrides[i].PartStat = ""
	}
	return reflect.DeepEqual(ea, eb)
}
