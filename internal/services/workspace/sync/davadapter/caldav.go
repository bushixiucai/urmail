package davadapter

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 游标格式（不透明字符串，≤2048）：
//
//	st1:<token>   RFC 6578 sync-token（增量）
//	st1i:<token>  sync-token 的「首次同步分页」中间态（仍是全量；翻完最后一页换成 st1:）
//	ct1:<ctag>    ctag（不变 ⇒ 无变化；变了 ⇒ 全量 etag 列表）
//	""            无游标（none 档位：每次全量 etag 列表）
const (
	pfxSync     = "st1:"
	pfxSyncInit = "st1i:"
	pfxCTag     = "ct1:"
	maxCursor   = 2048
)

// 引擎为新条目生成的资源名（裸名）。其余条目一律用 href 的转义路径作 key（与只读镜像的 upstream_path 同形，
// 存量映射行可原样沿用）。两种形式在所有操作里都被接受。
var ownName = regexp.MustCompile(`^urmail-[0-9a-f]{16}\.ics$`)

type calDAV struct {
	c    *conn
	link synctypes.LinkRef
	salt func(tenantID int64) []byte
}

func newCalDAV(c *conn, link synctypes.LinkRef, salt func(int64) []byte) *calDAV {
	return &calDAV{c: c, link: link, salt: salt}
}

var _ synctypes.SpokeAdapter = (*calDAV)(nil)

// ---- key / href ----

// keyOf 把响应里的 href 规整成引擎 key。skip=true 表示集合自身 / 子集合（不是条目）。
func (a *calDAV) keyOf(href string) (key string, skip bool, err error) {
	u, err := davsource.ResolveHref(a.c.base, href)
	if err != nil {
		return "", false, errBadHref
	}
	if u.Path == a.c.base.Path || strings.HasSuffix(u.Path, "/") {
		return "", true, nil
	}
	rel := strings.TrimPrefix(u.Path, a.c.base.Path)
	if !strings.Contains(rel, "/") && ownName.MatchString(rel) && u.EscapedPath() == a.c.base.EscapedPath()+rel {
		key = rel
	} else {
		key = u.EscapedPath()
	}
	if key == "" || len(key) > davsource.MaxKeyBytes || hasControl(key) {
		return "", false, errBadHref
	}
	return key, false, nil
}

// urlOf 把引擎 key 还原成请求 URL（校验同源、位于集合之下；裸名必须是 urMail 生成的资源名）。
func (a *calDAV) urlOf(key string) (*url.URL, error) {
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
	if !ownName.MatchString(key) {
		return nil, aerr(synctypes.ErrRejected, errBadItem)
	}
	u := *a.c.base
	u.Path += key
	if u.RawPath != "" {
		u.RawPath += key
	}
	return &u, nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// sameOrigin 解析同源 URL（主体 / 收件箱之类不在集合路径之下的资源）：同源、无 userinfo / query / fragment / 点段。
func (a *calDAV) sameOrigin(href string) (*url.URL, bool) {
	u, err := a.c.base.Parse(strings.TrimSpace(href))
	if err != nil || u.Scheme != a.c.base.Scheme || u.Host != a.c.base.Host || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") {
		return nil, false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, false
		}
	}
	return u, true
}

// ---- 请求封装 ----

func xmlHeaders(depth string) http.Header {
	h := http.Header{"Content-Type": {"application/xml; charset=utf-8"}}
	if depth != "" {
		h.Set("Depth", depth)
	}
	return h
}

// multistatusOf 发出 PROPFIND / REPORT 并解析 207。status ≠ 207 时返回原始响应与 nil，由调用方决定。
func (a *calDAV) multistatusOf(ctx context.Context, method string, u *url.URL, depth, body string) (*multistatus, *resp, error) {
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

type privSet struct {
	known                                  bool
	all, write, writeContent, bind, unbind bool
}

type collInfo struct {
	dav          string
	privs        privSet
	reports      map[string]bool
	reportsKnown bool
	ctag         string
	syncToken    string
	comps        []string
	compsKnown   bool
	maxResource  int
	principal    string
	isCalendar   bool
}

// probeCollection 取集合的能力属性（PROPFIND Depth:0）。
func (a *calDAV) probeCollection(ctx context.Context) (collInfo, error) {
	var info collInfo
	ms, raw, err := a.multistatusOf(ctx, "PROPFIND", a.c.base, "0", propfindCollection)
	if err != nil {
		return info, err
	}
	if ms == nil {
		return info, statusError(raw, false)
	}
	var rs *msResponse
	for i := range ms.responses {
		if u, ok := a.sameOrigin(ms.responses[i].href); ok && strings.TrimSuffix(u.Path, "/") == strings.TrimSuffix(a.c.base.Path, "/") {
			rs = &ms.responses[i]
			break
		}
	}
	if rs == nil && len(ms.responses) == 1 {
		// 服务器报告的规范 href 与请求路径不同（别名 / 缺斜杠）：仍须落在集合同源同路径之下，否则按伪造响应拒收。
		if _, err := davsource.ResolveHref(a.c.base, ms.responses[0].href); err == nil {
			rs = &ms.responses[0]
		}
	}
	if rs == nil {
		return info, aerr(synctypes.ErrIncomplete, errBadHref)
	}
	if n, ok := rs.prop(nsDAV, "resourcetype"); ok {
		for _, k := range n.kids {
			if k.name.Space == nsCalDAV && k.name.Local == "calendar" {
				info.isCalendar = true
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
		info.reportsKnown = true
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
	if n, ok := rs.prop(nsCalDAV, "supported-calendar-component-set"); ok {
		info.compsKnown = true
		for _, c := range n.children(nsCalDAV, "comp") {
			info.comps = append(info.comps, strings.ToUpper(c.attr("name")))
		}
	}
	if n, ok := rs.prop(nsCalDAV, "max-resource-size"); ok {
		info.maxResource = atoiBounded(n.trimmed())
	}
	for _, name := range []string{"current-user-principal", "owner"} {
		if n, ok := rs.prop(nsDAV, name); ok {
			if h := n.child(nsDAV, "href").trimmed(); h != "" && info.principal == "" {
				info.principal = h
			}
		}
	}
	return info, nil
}

func atoiBounded(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
		if n > 1<<30 {
			return 1 << 30
		}
	}
	return n
}

func (p privSet) canWrite() bool {
	return !p.known || p.all || p.write || (p.writeContent && p.bind)
}

func (i collInfo) cursorKind() string {
	switch {
	case i.syncToken != "" && (!i.reportsKnown || i.reports["sync-collection"]):
		return "sync_token"
	case i.ctag != "":
		return "ctag"
	}
	return "none"
}

// Describe 探测能力：OPTIONS + 集合 PROPFIND + 主体 PROPFIND（调度地址 / outbox）。
func (a *calDAV) Describe(ctx context.Context) (synctypes.Capabilities, error) {
	var caps synctypes.Capabilities
	davHdr := ""
	if r, err := a.c.do(ctx, http.MethodOptions, a.c.base, nil, nil, doOpts{limit: 64 << 10}); err != nil {
		return caps, err
	} else if r.status == http.StatusUnauthorized || r.status == http.StatusForbidden || r.status == http.StatusTooManyRequests || r.status >= 500 {
		return caps, statusError(r, false)
	} else if r.status/100 == 2 {
		davHdr = strings.ToLower(r.header.Get("DAV"))
	}
	info, err := a.probeCollection(ctx)
	if err != nil {
		return caps, err
	}
	info.dav = davHdr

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
	caps.CanWrite = info.privs.canWrite()
	if info.compsKnown && !containsStr(info.comps, "VEVENT") {
		caps.CanWrite = false
	}
	caps.AccountHint = a.c.base.Hostname()
	if len(caps.AccountHint) > 128 {
		caps.AccountHint = caps.AccountHint[:128]
	}

	// 调度探测：主体上的 calendar-user-address-set / schedule-outbox-URL，加上 DAV 头里的 calendar-auto-schedule。
	var outbox string
	if info.principal != "" {
		if pu, ok := a.sameOrigin(info.principal); ok {
			self, ob, perr := a.probePrincipal(ctx, pu)
			if perr != nil {
				var ae *synctypes.AdapterError
				if asAdapterError(perr, &ae) && (ae.Code == synctypes.ErrAuthFailed || ae.Code == synctypes.ErrRateLimited) {
					return caps, perr
				}
				// 其余失败：当作没有调度能力（不阻断同步）。
			} else {
				caps.Scheduling.SelfAddresses, outbox = self, ob
			}
		}
	}
	// 直连 DAV 的调度上游只在「声明 calendar-auto-schedule + 有 outbox + 有本人地址」同时成立时判为 server。
	// ScheduleStatusInContent 恒 false、SuppressNotifications 恒 false（§15.2.5）：直连 DAV 既不抑制通知，
	// 也不依赖读回里的 SCHEDULE-STATUS 作为唯一证据（有则作为 ScheduleResults 证据，见 Upsert）。
	caps.Scheduling.Upstream = "none"
	if strings.Contains(davHdr, "calendar-auto-schedule") && outbox != "" && len(caps.Scheduling.SelfAddresses) > 0 {
		caps.Scheduling.Upstream = "server"
	}
	return caps, nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// probePrincipal 读主体的本人地址（仅 mailto:，≤20，小写去重）与 schedule-outbox-URL。
func (a *calDAV) probePrincipal(ctx context.Context, pu *url.URL) (self []string, outbox string, err error) {
	ms, raw, err := a.multistatusOf(ctx, "PROPFIND", pu, "0", propfindPrincipal)
	if err != nil {
		return nil, "", err
	}
	if ms == nil {
		return nil, "", statusError(raw, false)
	}
	seen := map[string]bool{}
	for i := range ms.responses {
		rs := &ms.responses[i]
		if n, ok := rs.prop(nsCalDAV, "calendar-user-address-set"); ok {
			for _, h := range n.children(nsDAV, "href") {
				v := strings.TrimSpace(h.text)
				if len(v) < 8 || !strings.EqualFold(v[:7], "mailto:") {
					continue
				}
				addr := strings.ToLower(strings.TrimSpace(v[7:]))
				if !validAddr(addr) || seen[addr] {
					continue
				}
				seen[addr] = true
				if len(self) < 20 {
					self = append(self, addr)
				}
			}
		}
		if n, ok := rs.prop(nsCalDAV, "schedule-outbox-URL"); ok {
			if h := n.child(nsDAV, "href").trimmed(); h != "" {
				if _, ok := a.sameOrigin(h); ok {
					outbox = h
				}
			}
		}
	}
	return self, outbox, nil
}

func validAddr(s string) bool {
	if s == "" || len(s) > 254 || hasControl(s) || strings.ContainsAny(s, " <>,;\"\\") {
		return false
	}
	at := strings.IndexByte(s, '@')
	return at > 0 && at < len(s)-1 && strings.Count(s, "@") == 1
}

// ---- Changes ----

func okETag(e string) bool {
	return len(e) <= maxETagBytes && !hasControl(e)
}

// Changes 按游标档位取变更：sync-token → 增量；ctag → 不变即空、变了即全量 etag 列表；none → 每次全量 etag 列表。
// 引擎对 Describe 缓存 6 小时，因此游标档位在这里按游标前缀 / 现场探测决定，不依赖缓存。
func (a *calDAV) Changes(ctx context.Context, cursor string, limit int) (synctypes.Delta, error) {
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

func (a *calDAV) initialChanges(ctx context.Context, limit int) (synctypes.Delta, error) {
	info, err := a.probeCollection(ctx)
	if err != nil {
		return synctypes.Delta{}, err
	}
	kind := info.cursorKind()
	if kind == "sync_token" {
		d, err := a.syncChanges(ctx, "", true, limit)
		if !errors.Is(err, errSyncUnsupported) {
			return d, err
		}
		// 声明了 sync-collection 却拒绝首次同步：按 ctag / 无游标档位继续。
		kind = "none"
		if info.ctag != "" {
			kind = "ctag"
		}
	}
	if kind == "ctag" {
		// 先读 ctag 再列表：列表期间若有变更，下一轮 ctag 不同，必然再对账一次（偏安全）。
		items, err := a.listAll(ctx)
		if err != nil {
			return synctypes.Delta{}, err
		}
		return synctypes.Delta{Mode: "full", Items: items, FullComplete: true, NextCursor: pfxCTag + info.ctag}, nil
	}
	items, err := a.listAll(ctx)
	if err != nil {
		return synctypes.Delta{}, err
	}
	return synctypes.Delta{Mode: "full", Items: items, FullComplete: true}, nil
}

func (a *calDAV) ctagChanges(ctx context.Context, old string) (synctypes.Delta, error) {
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
		// 服务器不再给 ctag：退回无游标档位。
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

// etagOf 取响应里条目的 etag（缺省空）；非法 etag 视为响应畸形。
func etagOf(rs *msResponse) (string, error) {
	n, ok := rs.prop(nsDAV, "getetag")
	if !ok {
		return "", nil
	}
	e := n.trimmed()
	if !okETag(e) {
		return "", errBadETag
	}
	return e, nil
}

func isCollection(rs *msResponse) bool {
	if n, ok := rs.prop(nsDAV, "resourcetype"); ok {
		return n.child(nsDAV, "collection") != nil
	}
	return false
}

// listAll 取完整的 etag 列表：优先 calendar-query（VEVENT 过滤），不支持时退回 PROPFIND Depth:1。
// 任何形状违规（集合外 href、重复 href、非法 etag、截断、超限）整批拒收，绝不返回「部分列表」。
func (a *calDAV) listAll(ctx context.Context) ([]synctypes.RemoteItem, error) {
	ms, raw, err := a.multistatusOf(ctx, "REPORT", a.c.base, "1", calendarQueryETags)
	if err != nil {
		return nil, err
	}
	if ms == nil {
		switch raw.status {
		case http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusNotImplemented, http.StatusBadRequest:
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

// syncChanges 执行 sync-collection（RFC 6578）。initial=true 表示首次同步（空 token 起，结果为全量）。
func (a *calDAV) syncChanges(ctx context.Context, token string, initial bool, limit int) (synctypes.Delta, error) {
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
			// 令牌被拒（无效 / 已过期）：清游标，退回全量对账。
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
			d.HasMore = true // 集合自身的 507：结果被 nresults 截断，用返回的新 token 续取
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
		return synctypes.Delta{}, aerr(synctypes.ErrIncomplete, errMalformed) // 游标不前进
	}
	return d, nil
}

// ---- Fetch ----

// Fetch 取条目正文（calendar-multiget，每批 ≤25；个别条目取不到正文时单独 GET）。
// 返回的 Key 即请求的 key；已不存在的条目不出现在结果里。
// 正文超过 MaxItemBytes 时截为 MaxItemBytes+1 字节：引擎据此把该条标 TOO_LARGE，而不是让整批失败。
func (a *calDAV) Fetch(ctx context.Context, keys []string) ([]synctypes.RemoteItem, error) {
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
		byKey := map[string]int{}
		for i, w := range batch {
			hrefs[i] = w.u.EscapedPath()
			byKey[w.key] = i
		}
		got, err := a.multiget(ctx, hrefs)
		if err != nil {
			var ae *synctypes.AdapterError
			if asAdapterError(err, &ae) && ae.Code == synctypes.ErrUnsupported {
				got = nil // 不支持 multiget：全部逐个 GET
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
			// 取不到正文 / 疑似行尾被 XML 规整（无 CR）：用 GET 拿逐字节原文。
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
	return out, nil
}

type fetched struct {
	item  synctypes.RemoteItem
	exact bool // 正文可信为逐字节原文（含 CR）
}

// multiget 发出 calendar-multiget；返回以「引擎 key」为索引的结果。
func (a *calDAV) multiget(ctx context.Context, hrefs []string) (map[string]fetched, error) {
	ms, raw, err := a.multistatusOf(ctx, "REPORT", a.c.base, "1", multigetBody(hrefs))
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
		if n, ok := rs.prop(nsCalDAV, "calendar-data"); ok && strings.TrimSpace(n.text) != "" {
			content := []byte(n.text)
			if len(content) > maxItemBytes {
				content = content[:maxItemBytes+1]
			}
			f.item.Content = content
			// XML 解析会把未转义的 CRLF 规整成 LF；含 CR 才能确信是逐字节原文。
			f.exact = bytes.IndexByte(content, '\r') >= 0
		}
		out[key] = f
	}
	return out, nil
}

// getItem 以 GET 取单个条目；gone=true 表示 404。
func (a *calDAV) getItem(ctx context.Context, key string, u *url.URL) (synctypes.RemoteItem, bool, error) {
	r, err := a.c.do(ctx, http.MethodGet, u, http.Header{"Accept": {"text/calendar"}}, nil, doOpts{limit: maxItemBytes, prefix: true})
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
		// 个别服务器 GET 不带 ETag 头：补一次 PROPFIND Depth:0。
		et = a.propETag(ctx, u)
	}
	item := synctypes.RemoteItem{Key: key, ETag: et, Content: r.body}
	if t, perr := http.ParseTime(r.header.Get("Last-Modified")); perr == nil {
		t = t.UTC()
		item.ModifiedAt = &t
	}
	return item, false, nil
}

// errSyncUnsupported 是内部哨兵：首次 sync-collection 被拒绝（不是认证 / 限流 / 5xx），调用方退回 ctag / 全量列表。
var errSyncUnsupported = errors.New("davadapter: sync-collection not supported")

// propETag 以 PROPFIND Depth:0 取单个资源的 etag；失败返回空（引擎会自行处理缺失的 etag）。
func (a *calDAV) propETag(ctx context.Context, u *url.URL) string {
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
