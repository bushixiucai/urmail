package davadapter

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// CardDAV 适配器（附录 C·T7）。与 CalDAV 适配器共用 conn（不跟随 3xx、凭据钉死 host:port、响应有界）、
// 有界 XML DOM、游标格式（st1 / st1i / ct1）与错误折算；差异只在：命名空间 / 请求体、key 的资源名后缀（.vcf）、
// 正文的「本地可解析」判定（collab.ParseVCard：仅 3.0 单卡），以及联系人分组名片不导入。

// 引擎为新联系人生成的资源名（裸名）。其余条目一律用 href 的转义路径作 key。
var ownCardName = regexp.MustCompile(`^urmail-[0-9a-f]{16}\.vcf$`)

type cardDAV struct {
	c    *conn
	link synctypes.LinkRef
}

func newCardDAV(c *conn, link synctypes.LinkRef) *cardDAV { return &cardDAV{c: c, link: link} }

var _ synctypes.SpokeAdapter = (*cardDAV)(nil)

// ---- key / href ----

func (a *cardDAV) keyOf(href string) (key string, skip bool, err error) {
	u, err := davsource.ResolveHref(a.c.base, href)
	if err != nil {
		return "", false, errBadHref
	}
	if u.Path == a.c.base.Path || strings.HasSuffix(u.Path, "/") {
		return "", true, nil
	}
	rel := strings.TrimPrefix(u.Path, a.c.base.Path)
	if !strings.Contains(rel, "/") && ownCardName.MatchString(rel) && u.EscapedPath() == a.c.base.EscapedPath()+rel {
		key = rel
	} else {
		key = u.EscapedPath()
	}
	if key == "" || len(key) > davsource.MaxKeyBytes || hasControl(key) {
		return "", false, errBadHref
	}
	return key, false, nil
}

func (a *cardDAV) urlOf(key string) (*url.URL, error) {
	if key == "" || len(key) > davsource.MaxKeyBytes || hasControl(key) {
		return nil, aerr(synctypes.ErrRejected, errBadItem)
	}
	if strings.HasPrefix(key, "/") {
		u, err := davsource.ResolveHref(a.c.base, key)
		if err != nil || u.Path == a.c.base.Path || strings.HasSuffix(u.Path, "/") {
			return nil, aerr(synctypes.ErrRejected, errBadItem)
		}
		return u, nil
	}
	if !ownCardName.MatchString(key) {
		return nil, aerr(synctypes.ErrRejected, errBadItem)
	}
	u := *a.c.base
	u.Path += key
	if u.RawPath != "" {
		u.RawPath += key
	}
	return &u, nil
}

// ---- 请求封装 ----

func (a *cardDAV) multistatusOf(ctx context.Context, method string, u *url.URL, depth, body string) (*multistatus, *resp, error) {
	r, err := a.c.do(ctx, method, u, xmlHeaders(depth), []byte(body), doOpts{limit: davsource.MaxResponseBytes})
	if err != nil {
		return nil, nil, err
	}
	if r.status != http.StatusMultiStatus {
		return nil, r, nil
	}
	ms, perr := parseMultistatus(r.body)
	if perr != nil {
		code := synctypes.ErrIncomplete
		if errors.Is(perr, errTooManyRows) {
			code = synctypes.ErrTooLarge
		}
		return nil, nil, aerr(code, perr)
	}
	return ms, r, nil
}

// ---- Describe ----

type bookInfo struct {
	privs       privSet
	reports     map[string]bool
	known       bool // supported-report-set 出现过
	ctag        string
	syncToken   string
	isBook      bool
	bookKnown   bool // resourcetype 出现过
	v30         bool // supported-address-data 声明了 3.0（或未声明 ⇒ 视为支持）
	maxResource int
}

func (i bookInfo) cursorKind() string {
	switch {
	case i.syncToken != "" && (!i.known || i.reports["sync-collection"]):
		return "sync_token"
	case i.ctag != "":
		return "ctag"
	}
	return "none"
}

func (a *cardDAV) probe(ctx context.Context) (bookInfo, error) {
	info := bookInfo{v30: true}
	ms, raw, err := a.multistatusOf(ctx, "PROPFIND", a.c.base, "0", propfindAddressbook)
	if err != nil {
		return info, err
	}
	if ms == nil {
		return info, statusError(raw, false)
	}
	var rs *msResponse
	for i := range ms.responses {
		if u, err := davsource.ResolveHref(a.c.base, ms.responses[i].href); err == nil &&
			strings.TrimSuffix(u.Path, "/") == strings.TrimSuffix(a.c.base.Path, "/") {
			rs = &ms.responses[i]
			break
		}
	}
	if rs == nil {
		return info, aerr(synctypes.ErrIncomplete, errBadHref)
	}
	if n, ok := rs.prop(nsDAV, "resourcetype"); ok {
		info.bookKnown = true
		for _, k := range n.kids {
			if k.name.Space == nsCardDAV && k.name.Local == "addressbook" {
				info.isBook = true
			}
		}
	}
	if n, ok := rs.prop(nsDAV, "current-user-privilege-set"); ok {
		info.privs.known = true
		for _, p := range n.children(nsDAV, "privilege") {
			for _, k := range p.kids {
				if k.name.Space != nsDAV {
					continue
				}
				switch k.name.Local {
				case "all":
					info.privs.all = true
				case "write":
					info.privs.write = true
				case "write-content":
					info.privs.writeContent = true
				case "bind":
					info.privs.bind = true
				case "unbind":
					info.privs.unbind = true
				}
			}
		}
	}
	if n, ok := rs.prop(nsDAV, "supported-report-set"); ok {
		info.known = true
		info.reports = map[string]bool{}
		for _, sr := range n.children(nsDAV, "supported-report") {
			for _, rep := range sr.children(nsDAV, "report") {
				for _, k := range rep.kids {
					info.reports[k.name.Local] = true
				}
			}
		}
	}
	if n, ok := rs.prop(nsCS, "getctag"); ok {
		info.ctag = n.trimmed()
	}
	if n, ok := rs.prop(nsDAV, "sync-token"); ok {
		info.syncToken = n.trimmed()
	}
	if n, ok := rs.prop(nsCardDAV, "supported-address-data"); ok {
		types := n.children(nsCardDAV, "address-data-type")
		if len(types) > 0 {
			info.v30 = false
			for _, t := range types {
				ct := strings.ToLower(t.attr("content-type"))
				if (ct == "" || ct == "text/vcard") && (t.attr("version") == "" || t.attr("version") == "3.0") {
					info.v30 = true
				}
			}
		}
	}
	if n, ok := rs.prop(nsCardDAV, "max-resource-size"); ok {
		info.maxResource = atoiBounded(n.trimmed())
	}
	return info, nil
}

// Describe 探测能力：OPTIONS + 集合 PROPFIND。写入一律用 vCard 3.0（引擎只能解析 3.0，读回必须能被解析）；
// 服务器明确不支持 3.0 ⇒ CanWrite=false（只读镜像）。无调度语义（通讯录无邀请 / 通知）。
func (a *cardDAV) Describe(ctx context.Context) (synctypes.Capabilities, error) {
	var caps synctypes.Capabilities
	if r, err := a.c.do(ctx, http.MethodOptions, a.c.base, nil, nil, doOpts{limit: 64 << 10}); err != nil {
		return caps, err
	} else if r.status == http.StatusUnauthorized || r.status == http.StatusForbidden || r.status == http.StatusTooManyRequests || r.status >= 500 {
		return caps, statusError(r, false)
	}
	info, err := a.probe(ctx)
	if err != nil {
		return caps, err
	}
	caps.CursorKind = info.cursorKind()
	caps.Features = []string{"etag", "delete", "multiget"}
	if caps.CursorKind == "sync_token" {
		caps.Features = append(caps.Features, "changes")
	}
	caps.MaxBatch = maxFetchBatch
	caps.MaxOpsPerMinute = 60
	caps.MaxItemBytes = maxItemBytes
	if info.maxResource > 0 && info.maxResource < caps.MaxItemBytes {
		caps.MaxItemBytes = info.maxResource
	}
	caps.CanWrite = info.privs.canWrite() && info.v30 && (!info.bookKnown || info.isBook)
	caps.VCardVersion = "3.0"
	caps.AccountHint = a.c.base.Hostname()
	if len(caps.AccountHint) > 128 {
		caps.AccountHint = caps.AccountHint[:128]
	}
	caps.Scheduling.Upstream = "none"
	return caps, nil
}

// ---- Changes ----

func (a *cardDAV) Changes(ctx context.Context, cursor string, limit int) (synctypes.Delta, error) {
	if len(cursor) > maxCursor {
		return synctypes.Delta{CursorReset: true}, nil
	}
	switch {
	case strings.HasPrefix(cursor, pfxSyncInit):
		return a.syncChanges(ctx, strings.TrimPrefix(cursor, pfxSyncInit), true, limit)
	case strings.HasPrefix(cursor, pfxSync):
		return a.syncChanges(ctx, strings.TrimPrefix(cursor, pfxSync), false, limit)
	case strings.HasPrefix(cursor, pfxCTag):
		return a.ctagChanges(ctx, strings.TrimPrefix(cursor, pfxCTag))
	case cursor == "":
		return a.initialChanges(ctx, limit)
	}
	return synctypes.Delta{CursorReset: true}, nil
}

func (a *cardDAV) initialChanges(ctx context.Context, limit int) (synctypes.Delta, error) {
	info, err := a.probe(ctx)
	if err != nil {
		return synctypes.Delta{}, err
	}
	kind := info.cursorKind()
	if kind == "sync_token" {
		d, err := a.syncChanges(ctx, "", true, limit)
		if !errors.Is(err, errSyncUnsupported) {
			return d, err
		}
		kind = "none"
		if info.ctag != "" {
			kind = "ctag"
		}
	}
	items, err := a.listAll(ctx)
	if err != nil {
		return synctypes.Delta{}, err
	}
	d := synctypes.Delta{Mode: "full", Items: items, FullComplete: true}
	if kind == "ctag" {
		d.NextCursor = pfxCTag + info.ctag
	}
	return d, nil
}

func (a *cardDAV) ctagChanges(ctx context.Context, old string) (synctypes.Delta, error) {
	ms, raw, err := a.multistatusOf(ctx, "PROPFIND", a.c.base, "0", propfindCursor)
	if err != nil {
		return synctypes.Delta{}, err
	}
	if ms == nil {
		return synctypes.Delta{}, statusError(raw, false)
	}
	cur := ""
	for i := range ms.responses {
		if n, ok := ms.responses[i].prop(nsCS, "getctag"); ok {
			cur = n.trimmed()
		}
	}
	if cur == "" {
		return synctypes.Delta{CursorReset: true}, nil
	}
	if cur == old {
		return synctypes.Delta{Mode: "delta", NextCursor: pfxCTag + cur}, nil
	}
	items, err := a.listAll(ctx)
	if err != nil {
		return synctypes.Delta{}, err
	}
	return synctypes.Delta{Mode: "full", Items: items, FullComplete: true, NextCursor: pfxCTag + cur}, nil
}

// listAll 取完整的 etag 列表：优先 addressbook-query，不支持时退回 PROPFIND Depth:1。
// 任何形状违规整批拒收，绝不返回「部分列表」；「列表里没有」永远不会被当作删除（那是引擎按 FullComplete 推导的，
// 且受删除熔断约束）。
func (a *cardDAV) listAll(ctx context.Context) ([]synctypes.RemoteItem, error) {
	ms, raw, err := a.multistatusOf(ctx, "REPORT", a.c.base, "1", addressbookQueryETags)
	if err != nil {
		return nil, err
	}
	if ms == nil {
		switch raw.status {
		case http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusNotImplemented, http.StatusBadRequest, http.StatusUnsupportedMediaType:
			ms, raw, err = a.multistatusOf(ctx, "PROPFIND", a.c.base, "1", propfindETag)
			if err != nil {
				return nil, err
			}
			if ms == nil {
				return nil, statusError(raw, false)
			}
		default:
			return nil, statusError(raw, false)
		}
	}
	seen := map[string]bool{}
	var items []synctypes.RemoteItem
	for i := range ms.responses {
		rs := &ms.responses[i]
		if rs.status >= 400 || isCollection(rs) {
			continue
		}
		key, skip, kerr := a.keyOf(rs.href)
		if kerr != nil {
			return nil, aerr(synctypes.ErrIncomplete, kerr)
		}
		if skip {
			continue
		}
		if seen[key] {
			return nil, aerr(synctypes.ErrIncomplete, errDupHref)
		}
		seen[key] = true
		et, eerr := etagOf(rs)
		if eerr != nil {
			return nil, aerr(synctypes.ErrIncomplete, eerr)
		}
		items = append(items, synctypes.RemoteItem{Key: key, ETag: et})
		if len(items) > davsource.MaxListItems {
			return nil, aerr(synctypes.ErrTooLarge, errTooManyRows)
		}
	}
	return items, nil
}

func (a *cardDAV) syncChanges(ctx context.Context, token string, initial bool, limit int) (synctypes.Delta, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	r, err := a.c.do(ctx, "REPORT", a.c.base, xmlHeaders("0"), []byte(syncCollectionBody(token, limit)), doOpts{limit: davsource.MaxResponseBytes})
	if err != nil {
		return synctypes.Delta{}, err
	}
	if r.status != http.StatusMultiStatus {
		se := statusError(r, false)
		if se.Code == synctypes.ErrAuthFailed || se.Code == synctypes.ErrRateLimited || r.status >= 500 {
			return synctypes.Delta{}, se
		}
		if token == "" && initial {
			return synctypes.Delta{}, errSyncUnsupported
		}
		if se.Code == synctypes.ErrCursorReset || r.status == http.StatusBadRequest || r.status == http.StatusConflict || r.status == http.StatusGone {
			return synctypes.Delta{CursorReset: true}, nil
		}
		return synctypes.Delta{}, se
	}
	ms, perr := parseMultistatus(r.body)
	if perr != nil {
		code := synctypes.ErrIncomplete
		if errors.Is(perr, errTooManyRows) {
			code = synctypes.ErrTooLarge
		}
		return synctypes.Delta{}, aerr(code, perr)
	}
	next := ms.syncToken
	if next == "" || len(next) > maxCursor-len(pfxSyncInit) || hasControl(next) {
		return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, errMalformed)
	}
	d := synctypes.Delta{Mode: "delta"}
	if initial {
		d.Mode = "full"
	}
	seen := map[string]bool{}
	for i := range ms.responses {
		rs := &ms.responses[i]
		if rs.status == http.StatusInsufficientStorage {
			d.HasMore = true
			continue
		}
		key, skip, kerr := a.keyOf(rs.href)
		if skip {
			continue
		}
		if kerr != nil {
			return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, kerr)
		}
		if seen[key] {
			return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, errDupHref)
		}
		seen[key] = true
		if rs.status == http.StatusNotFound {
			if !initial {
				d.Removed = append(d.Removed, key)
			}
			continue
		}
		if rs.status >= 400 || isCollection(rs) {
			continue
		}
		et, eerr := etagOf(rs)
		if eerr != nil {
			return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, eerr)
		}
		d.Items = append(d.Items, synctypes.RemoteItem{Key: key, ETag: et})
	}
	switch {
	case initial && d.HasMore:
		d.NextCursor = pfxSyncInit + next
	default:
		d.NextCursor = pfxSync + next
	}
	d.FullComplete = initial && !d.HasMore
	if d.HasMore && next == token {
		return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, errMalformed)
	}
	return d, nil
}

// ---- Fetch ----

// Fetch 取名片正文（addressbook-multiget，每批 ≤25；个别条目取不到正文时单独 GET）。
// 联系人分组名片被隔离为「无内容」（不导入）；本地无法解析的名片交给引擎登记隔离记录（见 isolateCard）。
func (a *cardDAV) Fetch(ctx context.Context, keys []string) ([]synctypes.RemoteItem, error) {
	type want struct {
		key string
		u   *url.URL
	}
	var wants []want
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		u, err := a.urlOf(k)
		if err != nil {
			return nil, err
		}
		wants = append(wants, want{k, u})
	}
	var out []synctypes.RemoteItem
	const chunk = 25
	for len(wants) > 0 {
		n := min(chunk, len(wants))
		batch := wants[:n]
		wants = wants[n:]
		hrefs := make([]string, len(batch))
		for i, w := range batch {
			hrefs[i] = w.u.EscapedPath()
		}
		got, err := a.multiget(ctx, hrefs)
		if err != nil {
			var ae *synctypes.AdapterError
			if asAdapterError(err, &ae) && ae.Code == synctypes.ErrUnsupported {
				got = nil
			} else {
				return nil, err
			}
		}
		for _, w := range batch {
			it, ok := got[w.key]
			if ok && it.exact {
				out = append(out, it.item)
				continue
			}
			gi, gone, gerr := a.getItem(ctx, w.key, w.u)
			if gerr != nil {
				return nil, gerr
			}
			if gone {
				continue
			}
			out = append(out, gi)
		}
	}
	for i := range out {
		out[i] = isolateCard(out[i])
	}
	return out, nil
}

// isolateCard 把联系人分组名片（vCard 3.0 的 X-ADDRESSBOOKSERVER-KIND:group / 4.0 的 KIND:group）置为「无内容」：
// 分组不导入为联系人（设计约定 §16），引擎对空正文条目直接跳过，远端字节永不被改写。
//
// 其余本地无法解析的名片（非 3.0 / 非 UTF-8 / PHOTO URI / 超大 PHOTO / 缺 END …）原样交给引擎：引擎把它们登记为
// 隔离记录（readonly_item + UNPARSEABLE，ETag 未变不再取回正文，成员在「需处理」里可见），不拖住 initial_sync。
// 超限正文不在此处理：它被截断后由引擎标 TOO_LARGE。
func isolateCard(it synctypes.RemoteItem) synctypes.RemoteItem {
	if len(it.Content) == 0 || len(it.Content) > maxItemBytes {
		return it
	}
	if syncpatch.IsVCardGroup(it.Content) {
		it.Content = nil
	}
	return it
}

func (a *cardDAV) multiget(ctx context.Context, hrefs []string) (map[string]fetched, error) {
	ms, raw, err := a.multistatusOf(ctx, "REPORT", a.c.base, "1", addressbookMultigetBody(hrefs))
	if err != nil {
		return nil, err
	}
	if ms == nil {
		return nil, statusError(raw, false)
	}
	out := map[string]fetched{}
	for i := range ms.responses {
		rs := &ms.responses[i]
		if rs.status >= 400 {
			continue
		}
		key, skip, kerr := a.keyOf(rs.href)
		if kerr != nil {
			return nil, aerr(synctypes.ErrIncomplete, kerr)
		}
		if skip {
			continue
		}
		if _, dup := out[key]; dup {
			return nil, aerr(synctypes.ErrIncomplete, errDupHref)
		}
		et, eerr := etagOf(rs)
		if eerr != nil {
			return nil, aerr(synctypes.ErrIncomplete, eerr)
		}
		item := synctypes.RemoteItem{Key: key, ETag: et}
		if n, ok := rs.prop(nsDAV, "getlastmodified"); ok {
			if t, perr := http.ParseTime(n.trimmed()); perr == nil {
				t = t.UTC()
				item.ModifiedAt = &t
			}
		}
		f := fetched{item: item}
		if n, ok := rs.prop(nsCardDAV, "address-data"); ok && strings.TrimSpace(n.text) != "" {
			content := []byte(n.text)
			if len(content) > maxItemBytes {
				content = content[:maxItemBytes+1]
			}
			f.item.Content = content
			// XML 解析会把未转义的 CRLF 规整成 LF；含 CR 才能确信是逐字节原文，否则改用 GET 取原文。
			f.exact = bytes.IndexByte(content, '\r') >= 0
		}
		out[key] = f
	}
	return out, nil
}

// getItem 以 GET 取单个名片；gone=true 表示 404 / 410。
func (a *cardDAV) getItem(ctx context.Context, key string, u *url.URL) (synctypes.RemoteItem, bool, error) {
	r, err := a.c.do(ctx, http.MethodGet, u, http.Header{"Accept": {"text/vcard, text/x-vcard;q=0.8, */*;q=0.1"}}, nil, doOpts{limit: maxItemBytes, prefix: true})
	if err != nil {
		return synctypes.RemoteItem{}, false, err
	}
	switch {
	case r.status == http.StatusNotFound || r.status == http.StatusGone:
		return synctypes.RemoteItem{}, true, nil
	case r.status/100 != 2:
		return synctypes.RemoteItem{}, false, statusError(r, false)
	}
	et := strings.TrimSpace(r.header.Get("ETag"))
	if !okETag(et) {
		return synctypes.RemoteItem{}, false, aerr(synctypes.ErrIncomplete, errBadETag)
	}
	if et == "" {
		et = a.propETag(ctx, u)
	}
	item := synctypes.RemoteItem{Key: key, ETag: et, Content: r.body}
	if t, perr := http.ParseTime(r.header.Get("Last-Modified")); perr == nil {
		t = t.UTC()
		item.ModifiedAt = &t
	}
	return item, false, nil
}

func (a *cardDAV) propETag(ctx context.Context, u *url.URL) string {
	ms, _, err := a.multistatusOf(ctx, "PROPFIND", u, "0", propfindETag)
	if err != nil || ms == nil {
		return ""
	}
	for i := range ms.responses {
		if et, err := etagOf(&ms.responses[i]); err == nil && et != "" {
			return et
		}
	}
	return ""
}
