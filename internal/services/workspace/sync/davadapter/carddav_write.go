package davadapter

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

const vcardContentType = "text/vcard; charset=utf-8"

// validVCard 是写入前的最后一道本地闸：只放行形如单张 vCard 的文本（补丁器已保证结构，这里防御上游模块 bug）。
func validVCard(b []byte) bool {
	if len(b) == 0 || len(b) > maxItemBytes || bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	t := bytes.ToUpper(bytes.TrimSpace(b))
	// 只数「行首」的 BEGIN:VCARD：被转义进值里的字面文本（FN:a\nBEGIN:VCARD）不是第二张名片。
	return len(t) >= 26 && bytes.HasPrefix(t, []byte("BEGIN:VCARD")) && bytes.HasSuffix(t, []byte("END:VCARD")) &&
		len(beginLine.FindAll(t, 2)) == 1
}

var beginLine = regexp.MustCompile(`(?m)^BEGIN:VCARD\r?$`)

// Upsert 写入一张名片（创建 / 更新），带 If-None-Match / If-Match；写后读回，读回的 ETag + 正文是同步基线。
// 幂等 / 412 恢复与 CalDAV 一致（创建比 UID、更新比规范化后的联系人模型）。通讯录无调度：无通知、无抑制语义。
func (a *cardDAV) Upsert(ctx context.Context, op synctypes.UpsertOp) (synctypes.UpsertResult, error) {
	var zero synctypes.UpsertResult
	u, err := a.urlOf(op.Key)
	if err != nil {
		return zero, err
	}
	if op.Scheduling != nil && op.Scheduling.Notify == "suppress" {
		return zero, aerr(synctypes.ErrUnsupported, nil)
	}
	if !validVCard(op.Content) {
		if len(op.Content) > maxItemBytes {
			return zero, aerr(synctypes.ErrTooLarge, nil)
		}
		return zero, aerr(synctypes.ErrRejected, errBadItem)
	}
	hdr := http.Header{"Content-Type": {vcardContentType}}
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

func (a *cardDAV) recoverPrecondition(ctx context.Context, op synctypes.UpsertOp, u *url.URL, hdr http.Header) (recovered, error) {
	pf := aerr(synctypes.ErrPreconditionFailed, nil)
	cur, gone, err := a.getItem(ctx, op.Key, u)
	if err != nil {
		return recovered{}, err
	}
	if gone {
		return recovered{}, pf
	}
	if op.IfNoneMatch {
		// 创建遇到已存在：UID 与我们要写的一致 ⇒ 上次写入已生效（响应丢失）⇒ 成功。
		if uid := syncpatch.VCardUID(op.Content); uid != "" && uid == syncpatch.VCardUID(cur.Content) {
			return recovered{resp: &resp{status: http.StatusNoContent, header: http.Header{}}, replay: true}, nil
		}
		return recovered{}, pf
	}
	if len(cur.Content) <= maxItemBytes && sameContact(cur.Content, op.Content) {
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

func (a *cardDAV) readback(ctx context.Context, op synctypes.UpsertOp, u *url.URL, putETag, status string) synctypes.UpsertResult {
	res := synctypes.UpsertResult{Key: op.Key, ETag: putETag, Status: status}
	cur, gone, err := a.getItem(ctx, op.Key, u)
	if err != nil || gone {
		return res
	}
	if putETag != "" && cur.ETag != putETag {
		return res
	}
	if cur.ETag != "" {
		res.ETag = cur.ETag
	}
	if len(cur.Content) > maxItemBytes {
		return res
	}
	res.Content = cur.Content
	return res
}

// Delete 删除一张名片（带 If-Match）。已不存在 ⇒ already_deleted（响应丢失后的重试因此幂等）。
func (a *cardDAV) Delete(ctx context.Context, op synctypes.DeleteOp) (synctypes.DeleteResult, error) {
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

// sameContact 比较两张名片规范化后的联系人模型（忽略服务器会改写的 REV / PRODID / VcardExtra）。无法解析时退回逐字节比较。
func sameContact(a, b []byte) bool {
	ca, err1 := collab.ParseVCard(string(a))
	cb, err2 := collab.ParseVCard(string(b))
	if err1 != nil || err2 != nil {
		return bytes.Equal(a, b)
	}
	ca.VcardExtra, cb.VcardExtra = nil, nil
	return reflect.DeepEqual(ca, cb)
}
