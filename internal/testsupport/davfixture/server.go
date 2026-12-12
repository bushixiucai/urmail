package davfixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 夹具的固定路径布局。
const (
	rootPath      = "/"
	principalPath = "/principals/users/alice/"
	calHomePath   = "/dav/calendars/alice/"
	calCollPath   = "/dav/calendars/alice/default/"
	abHomePath    = "/dav/addressbooks/alice/"
	abCollPath    = "/dav/addressbooks/alice/default/"

	maxBodyBytes = 4 << 20
	defaultMaxRS = 10 << 20
)

// Server 是内存 CalDAV / CardDAV 夹具服务器。每种 kind 各有一个集合。
type Server struct {
	*core
	t    testing.TB
	ts   *httptest.Server
	sink *httptest.Server

	closed chan struct{}
	once   sync.Once

	rmu      sync.Mutex
	reqs     []RecordedRequest
	reqSeq   int
	hooks    []func(RecordedRequest)
	sinkHits []SinkHit
}

// SinkHit 是「跨主机重定向汇点」收到的请求：用于断言被测客户端没有跟随写请求的重定向，
// 也没有把凭据带到另一主机。
type SinkHit struct {
	Method        string
	Path          string
	HasAuthHeader bool
	User          string
	BodyLen       int
}

// New 启动夹具服务器并在 t 结束时关闭。
func New(t testing.TB, opts ...Option) *Server {
	t.Helper()
	cfg := defaultConfig()
	for _, o := range opts {
		o(&cfg)
	}
	s := &Server{core: newCore(cfg), t: t, closed: make(chan struct{})}
	s.ts = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.ts.StartTLS()
	s.sink = httptest.NewUnstartedServer(http.HandlerFunc(s.serveSink))
	s.sink.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.sink.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// Close 关闭夹具（幂等）；挂起中的请求会被放行。
func (s *Server) Close() {
	s.once.Do(func() {
		close(s.closed)
		s.ts.Close()
		s.sink.Close()
	})
}

// URL 返回服务器根 URL（https://127.0.0.1:port，证书为自签）。
func (s *Server) URL() string { return s.ts.URL }

// Host 返回 host:port。
func (s *Server) Host() string { return strings.TrimPrefix(s.ts.URL, "https://") }

// CollectionURL 返回某种集合的完整 URL（带结尾斜杠）。
func (s *Server) CollectionURL(kind string) string {
	if kind == KindContacts {
		return s.ts.URL + abCollPath
	}
	return s.ts.URL + calCollPath
}

// PrincipalURL 返回当前用户主体的 URL。
func (s *Server) PrincipalURL() string { return s.ts.URL + principalPath }

// HTTPClient 返回信任夹具自签证书的 *http.Client（即「测试用 CA 注入」）：
// 被测客户端通过它访问夹具，例如 davsource.Client{HTTP: fx.HTTPClient()}。默认会跟随重定向，
// 需要验证「不跟随」的被测代码应自行设置 CheckRedirect。
func (s *Server) HTTPClient() *http.Client { return s.ts.Client() }

// CertPEM 返回夹具服务器证书（PEM），可注入到其他 RootCAs。
func (s *Server) CertPEM() []byte {
	var buf bytes.Buffer
	for _, c := range s.ts.TLS.Certificates {
		for _, der := range c.Certificate {
			buf.WriteString("-----BEGIN CERTIFICATE-----\n")
			enc := base64.StdEncoding.EncodeToString(der)
			for len(enc) > 64 {
				buf.WriteString(enc[:64] + "\n")
				enc = enc[64:]
			}
			buf.WriteString(enc + "\n-----END CERTIFICATE-----\n")
		}
	}
	return buf.Bytes()
}

// Credentials 返回 WithCredentials 配置的用户名 / 口令（未配置为空）。
func (s *Server) Credentials() (user, password string) { return s.cfg.username, s.cfg.password }

// Seed 写入初始条目（不触发调度 / 改写；kind 非法 panic）。
func (s *Server) Seed(kind string, items ...Item) { s.seed(kind, items) }

// Items 返回集合当前全部条目（按资源名排序，含当前 ETag）。
func (s *Server) Items(kind string) []Item { return s.items(kind) }

// Item 返回单个条目。
func (s *Server) Item(kind, key string) (Item, bool) {
	v, ok := s.get(kind, normalizeKey(key))
	if !ok {
		return Item{}, false
	}
	return Item{Key: v.key, Raw: v.raw, ETag: v.etag, ModifiedAt: v.modified, ReadOnly: v.readOnly}, true
}

// MutateAsOtherClient 模拟并发的「另一客户端」修改：f 收到当前原文（条目不存在时为 nil），
// 返回新原文；返回 nil 表示删除。ETag、ctag、sync-token 随之变化；不触发调度、不检查只读。
// kind 取资源名所属集合：先在日历再在通讯录中查找，都不存在时按扩展名（.vcf → 通讯录）创建。
func (s *Server) MutateAsOtherClient(key string, f func(raw []byte) []byte) {
	key = normalizeKey(key)
	kind := s.kindOf(key)
	s.mutateOther(kind, key, f)
}

// MutateAsOtherClientIn 同 MutateAsOtherClient，但显式指定集合。
func (s *Server) MutateAsOtherClientIn(kind, key string, f func(raw []byte) []byte) {
	s.mutateOther(kind, normalizeKey(key), f)
}

// DeleteAsOtherClient 模拟另一客户端删除条目。
func (s *Server) DeleteAsOtherClient(key string) {
	s.MutateAsOtherClient(key, func([]byte) []byte { return nil })
}

func (s *Server) kindOf(key string) string {
	if _, ok := s.get(KindCalendar, key); ok {
		return KindCalendar
	}
	if _, ok := s.get(KindContacts, key); ok {
		return KindContacts
	}
	if strings.HasSuffix(strings.ToLower(key), ".vcf") {
		return KindContacts
	}
	return KindCalendar
}

// Fault 返回故障注入面板。
func (s *Server) Fault() *Faults { return s.faults }

// ITIPLog 返回服务器产生的全部 iTIP 消息（按产生顺序）。
func (s *Server) ITIPLog() []ITIPMessage { return s.itipLog() }

// AdvanceClock 推进逻辑时钟。
func (s *Server) AdvanceClock(d time.Duration) { s.advance(d) }

// Self 返回当前用户的地址集。
func (s *Server) Self() []string { return append([]string(nil), s.cfg.self...) }

// SchedMode 返回配置的调度模式。
func (s *Server) SchedMode() SchedMode { return s.cfg.sched }

// CTag 返回集合当前 ctag。
func (s *Server) CTag(kind string) string { return s.ctag(kind) }

// SyncToken 返回集合当前同步令牌。
func (s *Server) SyncToken(kind string) string { return s.syncToken(kind) }

// Requests 返回收到的全部请求（副本）。
func (s *Server) Requests() []RecordedRequest {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return append([]RecordedRequest(nil), s.reqs...)
}

// ResetRequests 清空请求记录。
func (s *Server) ResetRequests() {
	s.rmu.Lock()
	s.reqs = nil
	s.rmu.Unlock()
}

// OnRequest 注册钩子：在每个请求被处理之前同步调用（不持有夹具锁），
// 可在其中调用 MutateAsOtherClient 来制造「读之后、写之前」的确定性竞态。
func (s *Server) OnRequest(f func(RecordedRequest)) {
	s.rmu.Lock()
	s.hooks = append(s.hooks, f)
	s.rmu.Unlock()
}

// RedirectSinkHits 返回跨主机重定向汇点收到的请求。
func (s *Server) RedirectSinkHits() []SinkHit {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return append([]SinkHit(nil), s.sinkHits...)
}

func (s *Server) serveSink(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	user, _, _ := r.BasicAuth()
	s.rmu.Lock()
	s.sinkHits = append(s.sinkHits, SinkHit{Method: r.Method, Path: r.URL.Path, HasAuthHeader: r.Header.Get("Authorization") != "",
		User: user, BodyLen: len(body)})
	s.rmu.Unlock()
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "redirect sink")
}

// ---- 路径 ----

type target struct {
	typ  string // root | principal | calhome | abhome | coll | item | unknown
	kind string
	key  string
}

func resolvePath(p string) target {
	if p == "" || p == "/" {
		return target{typ: "root"}
	}
	withSlash := p
	if !strings.HasSuffix(withSlash, "/") {
		withSlash += "/"
	}
	switch withSlash {
	case principalPath:
		return target{typ: "principal"}
	case calHomePath:
		return target{typ: "calhome"}
	case abHomePath:
		return target{typ: "abhome"}
	case calCollPath:
		return target{typ: "coll", kind: KindCalendar}
	case abCollPath:
		return target{typ: "coll", kind: KindContacts}
	}
	for _, c := range []struct{ path, kind string }{{calCollPath, KindCalendar}, {abCollPath, KindContacts}} {
		if rest, ok := strings.CutPrefix(p, c.path); ok && rest != "" && !strings.Contains(rest, "/") {
			return target{typ: "item", kind: c.kind, key: rest}
		}
	}
	return target{typ: "unknown"}
}

func collPath(kind string) string {
	if kind == KindContacts {
		return abCollPath
	}
	return calCollPath
}

func itemHref(kind, key string) string {
	return collPath(kind) + (&url.URL{Path: key}).EscapedPath()
}

// ---- HTTP 入口 ----

type memResp struct {
	code int
	hdr  http.Header
	body bytes.Buffer
}

func newMemResp() *memResp { return &memResp{code: http.StatusOK, hdr: http.Header{}} }

func (m *memResp) xml(code int, body string) {
	m.code = code
	m.hdr.Set("Content-Type", "application/xml; charset=utf-8")
	m.body.WriteString(body)
}
func (m *memResp) errorXML(code int, ns, local string) { m.xml(code, errorBody(ns, local)) }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if len(body) > maxBodyBytes {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	tgt := resolvePath(r.URL.Path)
	user, _, _ := r.BasicAuth()
	sum := sha256.Sum256(body)
	rec := RecordedRequest{
		Method: r.Method, Path: r.URL.Path, Kind: tgt.kind, Key: tgt.key, Depth: r.Header.Get("Depth"),
		IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match"), ScheduleReply: r.Header.Get("Schedule-Reply"),
		ContentType: r.Header.Get("Content-Type"), User: user, BodyLen: len(body), BodyDigest: hex.EncodeToString(sum[:]),
	}
	if s.cfg.recordBodies {
		rec.Body = append([]byte(nil), body...)
	}
	if root, err := parseXML(body); err == nil && root != nil && r.Method == "REPORT" {
		rec.Report = root.Name.Local
	}
	s.rmu.Lock()
	s.reqSeq++
	rec.Seq = s.reqSeq
	idx := len(s.reqs)
	s.reqs = append(s.reqs, rec)
	hooks := append([]func(RecordedRequest){}, s.hooks...)
	s.rmu.Unlock()
	for _, h := range hooks {
		h(rec)
	}
	finish := func(status int, faults []string) {
		s.rmu.Lock()
		s.reqs[idx].Status = status
		s.reqs[idx].Faults = faults
		s.rmu.Unlock()
	}

	info := reqInfo{Method: r.Method, Kind: tgt.kind, Key: tgt.key, Path: r.URL.Path, Report: rec.Report,
		Write: r.Method == http.MethodPut || r.Method == http.MethodDelete}
	rules := s.faults.plan(info)
	var names []string
	for _, rl := range rules {
		names = append(names, rl.kind.String())
	}

	var post []*Rule
	for _, rl := range rules {
		switch rl.kind {
		case fkDelay:
			select {
			case <-time.After(rl.delay):
			case <-r.Context().Done():
				finish(0, names)
				return
			case <-s.closed:
				finish(0, names)
				return
			}
		case fkTimeout:
			if !rl.applied {
				finish(0, names)
				s.abandon(r, rl)
				return
			}
			post = append(post, rl)
		case fkStatus, fkRetryAfter:
			if rl.applied {
				post = append(post, rl)
				continue
			}
			m := newMemResp()
			s.applyStatus(m, rl)
			finish(s.flush(w, r, m, nil), names)
			return
		case fkRedirect:
			m := newMemResp()
			code := rl.redirectCode
			if code == 0 {
				code = http.StatusTemporaryRedirect
			}
			if rl.crossHost {
				m.hdr.Set("Location", s.sink.URL+r.URL.Path)
			} else {
				m.hdr.Set("Location", s.ts.URL+"/moved"+r.URL.Path)
			}
			m.code = code
			finish(s.flush(w, r, m, nil), names)
			return
		default:
			post = append(post, rl)
		}
	}

	m := newMemResp()
	s.dispatch(m, r, tgt, body)

	var trunc *Rule
	for _, rl := range post {
		switch rl.kind {
		case fkTimeout:
			finish(0, names)
			s.abandon(r, rl)
			return
		case fkStatus, fkRetryAfter:
			m = newMemResp()
			s.applyStatus(m, rl)
		case fkTruncate:
			trunc = rl
		case fkOversize:
			padBody(m, rl.size)
		case fkBadHref, fkDupHref, fkDropItems, fkReorderItems:
			mangleResponses(m, rl)
		case fkDupResponse:
			dup := m.body.String()
			m.body.WriteString(dup)
		case fkTamperETag:
			tamperETag(m, rl.hits)
		}
	}
	finish(s.flush(w, r, m, trunc), names)
}

func (s *Server) applyStatus(m *memResp, rl *Rule) {
	if rl.kind == fkRetryAfter {
		m.code = http.StatusTooManyRequests
		secs := int((rl.retryAfter + time.Second - 1) / time.Second)
		m.hdr.Set("Retry-After", strconv.Itoa(secs))
		return
	}
	m.code = rl.code
	if rl.code == http.StatusUnauthorized {
		m.hdr.Set("WWW-Authenticate", `Basic realm="fixture"`)
	}
}

// abandon 实现「响应丢失」：直接断开连接，或（Hang）挂起直到客户端放弃 / 夹具关闭。
func (s *Server) abandon(r *http.Request, rl *Rule) {
	if rl.hang {
		select {
		case <-r.Context().Done():
		case <-s.closed:
		}
	}
	panic(http.ErrAbortHandler)
}

// flush 把缓冲响应写给客户端并返回状态码；trunc 非空时只送出一部分正文后断开连接。
func (s *Server) flush(w http.ResponseWriter, r *http.Request, m *memResp, trunc *Rule) int {
	h := w.Header()
	for k, vs := range m.hdr {
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	h.Set("Date", s.clock().UTC().Format(http.TimeFormat))
	data := m.body.Bytes()
	if r.Method == http.MethodHead {
		w.WriteHeader(m.code)
		return m.code
	}
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(m.code)
	if trunc != nil && trunc.keep < len(data) {
		_, _ = w.Write(data[:max(trunc.keep, 0)])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(data)
	return m.code
}

func padBody(m *memResp, total int) {
	if m.body.Len() >= total {
		return
	}
	data := m.body.String()
	pad := total - len(data)
	const open, closeC = "<!--", "-->"
	if pad < len(open)+len(closeC) {
		return
	}
	filler := open + strings.Repeat("x", pad-len(open)-len(closeC)) + closeC
	if i := strings.LastIndex(data, "</"); i > 0 {
		data = data[:i] + filler + data[i:]
	} else {
		data += strings.Repeat(" ", pad)
	}
	m.body.Reset()
	m.body.WriteString(data)
}

func mangleResponses(m *memResp, rl *Rule) {
	head, resps, tail := splitResponses(m.body.String())
	if len(resps) == 0 {
		return
	}
	switch rl.kind {
	case fkDropItems:
		n := rl.drop
		if n > len(resps) {
			n = len(resps)
		}
		resps = resps[:len(resps)-n]
	case fkDupHref:
		resps = append([]string{resps[0]}, resps...)
	case fkReorderItems:
		for i, j := 0, len(resps)-1; i < j; i, j = i+1, j-1 {
			resps[i], resps[j] = resps[j], resps[i]
		}
	case fkBadHref:
		i := 0
		for j, rs := range resps {
			if a := strings.Index(rs, "<d:href>"); a >= 0 && !strings.Contains(rs[a:a+strings.Index(rs[a:], "</d:href>")], "/</") {
				i = j
				break
			}
		}
		rs := resps[i]
		a := strings.Index(rs, "<d:href>") + len("<d:href>")
		b := strings.Index(rs, "</d:href>")
		resps[i] = rs[:a] + "https://evil.fixture.invalid/other/escaped.ics" + rs[b:]
	}
	m.body.Reset()
	m.body.WriteString(head + strings.Join(resps, "") + tail)
}

func tamperETag(m *memResp, n int) {
	suffix := "-tampered" + strconv.Itoa(n)
	if v := m.hdr.Get("ETag"); v != "" {
		m.hdr.Set("ETag", insertBeforeLastQuote(v, suffix))
	}
	s := m.body.String()
	const open, closeTag = "<d:getetag>", "</d:getetag>"
	var out strings.Builder
	for {
		i := strings.Index(s, open)
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], closeTag)
		if j < 0 {
			break
		}
		out.WriteString(s[:i+len(open)])
		out.WriteString(insertBeforeLastQuote(s[i+len(open):i+j], suffix))
		s = s[i+j:]
	}
	out.WriteString(s)
	if out.String() != m.body.String() {
		m.body.Reset()
		m.body.WriteString(out.String())
	}
}

func insertBeforeLastQuote(v, suffix string) string {
	if i := strings.LastIndex(v, `"`); i >= 0 {
		return v[:i] + suffix + v[i:]
	}
	if i := strings.LastIndex(v, "&#34;"); i >= 0 {
		return v[:i] + suffix + v[i:]
	}
	return v + suffix
}

// ---- 方法分发 ----

func (s *Server) dispatch(m *memResp, r *http.Request, tgt target, body []byte) {
	if s.cfg.username != "" {
		u, p, ok := r.BasicAuth()
		if !ok || u != s.cfg.username || p != s.cfg.password {
			m.code = http.StatusUnauthorized
			m.hdr.Set("WWW-Authenticate", `Basic realm="fixture"`)
			return
		}
	}
	switch r.Method {
	case http.MethodOptions:
		s.doOptions(m, tgt)
	case "PROPFIND":
		s.doPropfind(m, r, tgt, body)
	case "REPORT":
		s.doReport(m, tgt, body)
	case http.MethodGet, http.MethodHead:
		s.doGet(m, tgt)
	case http.MethodPut:
		s.doPut(m, r, tgt, body)
	case http.MethodDelete:
		s.doDelete(m, r, tgt)
	default:
		m.code = http.StatusMethodNotAllowed
		m.hdr.Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, REPORT")
	}
}

func (s *Server) davHeader(kind string) string {
	parts := []string{"1", "3"}
	switch kind {
	case KindContacts:
		parts = append(parts, "addressbook")
	case KindCalendar:
		parts = append(parts, "calendar-access")
		if s.cfg.sched.declares() {
			parts = append(parts, "calendar-auto-schedule")
		}
	default:
		parts = append(parts, "calendar-access", "addressbook")
		if s.cfg.sched.declares() {
			parts = append(parts, "calendar-auto-schedule")
		}
	}
	return strings.Join(parts, ", ")
}

func (s *Server) doOptions(m *memResp, tgt target) {
	m.code = http.StatusOK
	kind := tgt.kind
	if tgt.typ == "calhome" {
		kind = KindCalendar
	}
	if tgt.typ == "abhome" {
		kind = KindContacts
	}
	m.hdr.Set("DAV", s.davHeader(kind))
	m.hdr.Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, REPORT")
}

func (s *Server) doGet(m *memResp, tgt target) {
	if tgt.typ != "item" {
		m.code = http.StatusNotFound
		return
	}
	v, ok := s.getReported(tgt.kind, tgt.key)
	if !ok {
		m.code = http.StatusNotFound
		return
	}
	m.code = http.StatusOK
	m.hdr.Set("ETag", v.etag)
	m.hdr.Set("Last-Modified", v.modified.UTC().Format(http.TimeFormat))
	m.hdr.Set("Content-Type", contentType(tgt.kind))
	m.body.Write(v.raw)
}

func contentType(kind string) string {
	if kind == KindContacts {
		return "text/vcard; charset=utf-8"
	}
	return "text/calendar; charset=utf-8; component=vevent"
}

func (s *Server) doPut(m *memResp, r *http.Request, tgt target, body []byte) {
	if tgt.typ != "item" {
		m.code = http.StatusMethodNotAllowed
		return
	}
	res, perr := s.put(putReq{kind: tgt.kind, key: tgt.key, body: body, ifMatch: r.Header.Get("If-Match"),
		ifNoneMatch: r.Header.Get("If-None-Match"), replyF: strings.EqualFold(strings.TrimSpace(r.Header.Get("Schedule-Reply")), "F")})
	if perr != nil {
		s.opErrorResponse(m, perr, tgt.kind)
		return
	}
	switch {
	case res.created:
		m.code = http.StatusCreated
	default:
		m.code = http.StatusNoContent
	}
	if res.returnETag {
		m.hdr.Set("ETag", res.etag)
	}
}

func (s *Server) doDelete(m *memResp, r *http.Request, tgt target) {
	if tgt.typ != "item" {
		m.code = http.StatusMethodNotAllowed
		return
	}
	_, perr := s.del(delReq{kind: tgt.kind, key: tgt.key, ifMatch: r.Header.Get("If-Match"),
		replyF: strings.EqualFold(strings.TrimSpace(r.Header.Get("Schedule-Reply")), "F")})
	if perr != nil {
		s.opErrorResponse(m, perr, tgt.kind)
		return
	}
	m.code = http.StatusNoContent
}

func (s *Server) opErrorResponse(m *memResp, e *opError, kind string) {
	switch e.code {
	case opNotFound:
		m.code = http.StatusNotFound
	case opPrecondition:
		m.code = http.StatusPreconditionFailed
	case opNeedPriv:
		m.errorXML(http.StatusForbidden, nsDAV, "need-privileges")
	case opInvalidData:
		if kind == KindContacts {
			m.errorXML(http.StatusForbidden, nsCard, "valid-address-data")
		} else {
			m.errorXML(http.StatusForbidden, nsCalDAV, "valid-calendar-data")
		}
	case opTooLarge:
		if kind == KindContacts {
			m.errorXML(http.StatusForbidden, nsCard, "max-resource-size")
		} else {
			m.errorXML(http.StatusForbidden, nsCalDAV, "max-resource-size")
		}
	case opQuota:
		m.errorXML(http.StatusInsufficientStorage, nsDAV, "quota-not-exceeded")
	case opUIDConflict:
		m.errorXML(http.StatusForbidden, nsCalDAV, "no-uid-conflict")
	case opAttendeeEdit:
		m.errorXML(http.StatusForbidden, nsCalDAV, "allowed-attendee-scheduling-object-change")
	case opBadKey:
		m.code = http.StatusBadRequest
	case opCursorInvalid:
		m.errorXML(http.StatusForbidden, nsDAV, "valid-sync-token")
	case opUnsupported:
		m.errorXML(http.StatusForbidden, nsDAV, "supported-report")
	default:
		m.code = http.StatusInternalServerError
	}
}

// ---- PROPFIND / REPORT ----

type resource struct {
	typ  string // root | principal | calhome | abhome | coll | item
	kind string
	href string
	item *itemView
}

func (s *Server) doPropfind(m *memResp, r *http.Request, tgt target, body []byte) {
	root, err := parseXML(body)
	if err != nil && !errors.Is(err, errEmptyXML) {
		m.code = http.StatusBadRequest
		return
	}
	var want []xml.Name
	allprop := true
	if root != nil {
		if p := root.child(nsDAV, "prop"); p != nil {
			allprop = false
			for _, c := range p.Children {
				want = append(want, c.Name)
			}
		}
	}
	depth := r.Header.Get("Depth")
	var resources []resource
	switch tgt.typ {
	case "root":
		resources = append(resources, resource{typ: "root", href: rootPath})
	case "principal":
		resources = append(resources, resource{typ: "principal", href: principalPath})
	case "calhome":
		resources = append(resources, resource{typ: "calhome", kind: KindCalendar, href: calHomePath})
		if depth != "0" {
			resources = append(resources, resource{typ: "coll", kind: KindCalendar, href: calCollPath})
		}
	case "abhome":
		resources = append(resources, resource{typ: "abhome", kind: KindContacts, href: abHomePath})
		if depth != "0" {
			resources = append(resources, resource{typ: "coll", kind: KindContacts, href: abCollPath})
		}
	case "coll":
		resources = append(resources, resource{typ: "coll", kind: tgt.kind, href: collPath(tgt.kind)})
		if depth != "0" {
			for _, v := range s.list(tgt.kind) {

				resources = append(resources, resource{typ: "item", kind: tgt.kind, href: itemHref(tgt.kind, v.key), item: &v})
			}
		}
	case "item":
		v, ok := s.getReported(tgt.kind, tgt.key)
		if !ok {
			m.code = http.StatusNotFound
			return
		}
		resources = append(resources, resource{typ: "item", kind: tgt.kind, href: itemHref(tgt.kind, tgt.key), item: &v})
	default:
		m.code = http.StatusNotFound
		return
	}
	var b strings.Builder
	b.WriteString(multistatusOpen)
	for _, res := range resources {
		names := want
		if allprop {
			names = s.allprops(res)
		}
		b.WriteString(s.responseXML(res, names))
	}
	b.WriteString(multistatusClose)
	m.xml(http.StatusMultiStatus, b.String())
}

func (s *Server) allprops(res resource) []xml.Name {
	n := func(ns, l string) xml.Name { return xml.Name{Space: ns, Local: l} }
	switch res.typ {
	case "item":
		return []xml.Name{n(nsDAV, "resourcetype"), n(nsDAV, "getetag"), n(nsDAV, "getcontenttype"), n(nsDAV, "getlastmodified"), n(nsDAV, "getcontentlength")}
	case "coll":
		return []xml.Name{n(nsDAV, "resourcetype"), n(nsDAV, "displayname"), n(nsCS, "getctag"), n(nsDAV, "sync-token"),
			n(nsDAV, "current-user-privilege-set"), n(nsDAV, "supported-report-set")}
	}
	return []xml.Name{n(nsDAV, "resourcetype"), n(nsDAV, "current-user-principal")}
}

func (s *Server) responseXML(res resource, names []xml.Name) string {
	var ok, missing strings.Builder
	for _, name := range names {
		if inner, found := s.propValue(res, name); found {
			ok.WriteString(elem(name.Space, name.Local, inner))
		} else {
			missing.WriteString(elem(name.Space, name.Local, ""))
		}
	}
	var b strings.Builder
	b.WriteString("<d:response>" + hrefElem(res.href))
	if ok.Len() > 0 || missing.Len() == 0 {
		b.WriteString("<d:propstat><d:prop>" + ok.String() + "</d:prop><d:status>" + statusLine(200) + "</d:status></d:propstat>")
	}
	if missing.Len() > 0 {
		b.WriteString("<d:propstat><d:prop>" + missing.String() + "</d:prop><d:status>" + statusLine(404) + "</d:status></d:propstat>")
	}
	b.WriteString("</d:response>")
	return b.String()
}

func privilegeSet(writable bool, item bool) string {
	priv := func(name string) string { return "<d:privilege><d:" + name + "/></d:privilege>" }
	out := priv("read") + priv("read-current-user-privilege-set")
	if writable {
		out += priv("write") + priv("write-content") + priv("unbind")
		if !item {
			out += priv("bind") + priv("write-properties")
		}
	}
	return out
}

func (s *Server) propValue(res resource, name xml.Name) (string, bool) {
	cal := res.kind == KindCalendar
	switch name.Space {
	case nsDAV:
		switch name.Local {
		case "resourcetype":
			switch res.typ {
			case "root", "calhome", "abhome":
				return "<d:collection/>", true
			case "principal":
				return "<d:collection/><d:principal/>", true
			case "coll":
				if cal {
					return "<d:collection/><c:calendar/>", true
				}
				return "<d:collection/><card:addressbook/>", true
			}
			return "", true
		case "displayname":
			switch res.typ {
			case "coll":
				if cal {
					return "Calendar", true
				}
				return "Contacts", true
			case "principal":
				return "alice", true
			}
		case "current-user-principal", "owner":
			return hrefElem(principalPath), true
		case "getetag":
			if res.item != nil {
				return xmlEscape(res.item.etag), true
			}
		case "getcontenttype":
			if res.item != nil {
				return xmlEscape(contentType(res.kind)), true
			}
		case "getlastmodified":
			if res.item != nil {
				return res.item.modified.UTC().Format(http.TimeFormat), true
			}
		case "getcontentlength":
			if res.item != nil {
				return strconv.Itoa(len(res.item.raw)), true
			}
		case "sync-token":
			if res.typ == "coll" && s.cfg.cursor == SyncToken {
				return s.syncToken(res.kind), true
			}
		case "current-user-privilege-set":
			switch res.typ {
			case "coll":
				return privilegeSet(!s.collReadOnly(res.kind), false), true
			case "item":
				return privilegeSet(!s.collReadOnly(res.kind) && !res.item.readOnly && !s.cfg.readOnlyKeys[res.item.key], true), true
			}
		case "supported-report-set":
			if res.typ != "coll" {
				return "", false
			}
			rep := func(ns, l string) string {
				return "<d:supported-report><d:report>" + elem(ns, l, "") + "</d:report></d:supported-report>"
			}
			var out string
			if cal {
				out = rep(nsCalDAV, "calendar-query") + rep(nsCalDAV, "calendar-multiget")
			} else {
				out = rep(nsCard, "addressbook-query") + rep(nsCard, "addressbook-multiget")
			}
			if s.cfg.cursor == SyncToken {
				out += rep(nsDAV, "sync-collection")
			}
			return out, true
		}
	case nsCS:
		if name.Local == "getctag" && res.typ == "coll" && s.cfg.cursor != None {
			return s.ctag(res.kind), true
		}
	case nsCalDAV:
		switch name.Local {
		case "calendar-home-set":
			if res.typ == "principal" {
				return hrefElem(calHomePath), true
			}
		case "calendar-user-address-set":
			if res.typ == "principal" {
				var b strings.Builder
				for _, a := range s.cfg.self {
					b.WriteString(hrefElem("mailto:" + a))
				}
				return b.String(), true
			}
		case "schedule-outbox-URL":
			if res.typ == "principal" && s.cfg.sched.declares() {
				return hrefElem(principalPath + "outbox/"), true
			}
		case "schedule-inbox-URL":
			if res.typ == "principal" && s.cfg.sched.declares() {
				return hrefElem(principalPath + "inbox/"), true
			}
		case "calendar-user-type":
			if res.typ == "principal" {
				return "INDIVIDUAL", true
			}
		case "supported-calendar-component-set":
			if res.typ == "coll" && cal {
				return `<c:comp name="VEVENT"/>`, true
			}
		case "max-resource-size":
			if res.typ == "coll" && cal {
				return strconv.Itoa(s.maxResourceSize()), true
			}
		case "calendar-data":
			if res.item != nil && cal {
				return xmlEscape(string(res.item.raw)), true
			}
		}
	case nsCard:
		switch name.Local {
		case "addressbook-home-set":
			if res.typ == "principal" {
				return hrefElem(abHomePath), true
			}
		case "supported-address-data":
			if res.typ == "coll" && !cal {
				return `<card:address-data-type content-type="text/vcard" version="3.0"/><card:address-data-type content-type="text/vcard" version="4.0"/>`, true
			}
		case "max-resource-size":
			if res.typ == "coll" && !cal {
				return strconv.Itoa(s.maxResourceSize()), true
			}
		case "address-data":
			if res.item != nil && !cal {
				return xmlEscape(string(res.item.raw)), true
			}
		}
	}
	return "", false
}

func (s *Server) maxResourceSize() int {
	if s.cfg.maxResource > 0 {
		return s.cfg.maxResource
	}
	return defaultMaxRS
}

func (s *Server) collReadOnly(kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols[kind].readOnly
}

func (s *Server) doReport(m *memResp, tgt target, body []byte) {
	root, err := parseXML(body)
	if err != nil || root == nil {
		m.code = http.StatusBadRequest
		return
	}
	if tgt.typ != "coll" {
		s.opErrorResponse(m, &opError{code: opUnsupported}, "")
		return
	}
	kind := tgt.kind
	var want []xml.Name
	if p := root.child(nsDAV, "prop"); p != nil {
		for _, c := range p.Children {
			want = append(want, c.Name)
		}
	}
	if len(want) == 0 {
		want = []xml.Name{{Space: nsDAV, Local: "getetag"}}
	}
	render := func(v itemView) string {
		return s.responseXML(resource{typ: "item", kind: kind, href: itemHref(kind, v.key), item: &v}, want)
	}
	var b strings.Builder
	switch {
	case root.Name.Space == nsCalDAV && root.Name.Local == "calendar-query" && kind == KindCalendar,
		root.Name.Space == nsCard && root.Name.Local == "addressbook-query" && kind == KindContacts:
		b.WriteString(multistatusOpen)
		needEvent := containsCompFilter(root, "VEVENT")
		for _, v := range s.list(kind) {
			if needEvent && !bytes.Contains(bytes.ToUpper(v.raw), []byte("BEGIN:VEVENT")) {
				continue
			}
			b.WriteString(render(v))
		}
		b.WriteString(multistatusClose)
	case root.Name.Space == nsCalDAV && root.Name.Local == "calendar-multiget" && kind == KindCalendar,
		root.Name.Space == nsCard && root.Name.Local == "addressbook-multiget" && kind == KindContacts:
		b.WriteString(multistatusOpen)
		for _, c := range root.Children {
			if c.Name.Space != nsDAV || c.Name.Local != "href" {
				continue
			}
			href := strings.TrimSpace(c.Text)
			if u, err := url.Parse(href); err == nil {
				href = u.Path
			}
			t := resolvePath(href)
			if t.typ == "item" && t.kind == kind {
				if v, ok := s.getReported(kind, t.key); ok {
					b.WriteString(render(v))
					continue
				}
			}
			b.WriteString("<d:response>" + hrefElem(href) + "<d:status>" + statusLine(404) + "</d:status></d:response>")
		}
		b.WriteString(multistatusClose)
	case root.Name.Space == nsDAV && root.Name.Local == "sync-collection" && s.cfg.cursor == SyncToken:
		token := ""
		if c := root.child(nsDAV, "sync-token"); c != nil {
			token = strings.TrimSpace(c.Text)
		}
		limit := 0
		if l := root.child(nsDAV, "limit"); l != nil {
			if n := l.child(nsDAV, "nresults"); n != nil {
				limit, _ = strconv.Atoi(strings.TrimSpace(n.Text))
			}
		}
		cs, perr := s.changesSince(kind, token, limit)
		if perr != nil {
			s.opErrorResponse(m, perr, kind)
			return
		}
		b.WriteString(multistatusOpen)
		for _, v := range cs.changed {
			b.WriteString(render(v))
		}
		for _, key := range cs.removed {
			b.WriteString("<d:response>" + hrefElem(itemHref(kind, key)) + "<d:status>" + statusLine(404) + "</d:status></d:response>")
		}
		if cs.truncated {
			b.WriteString("<d:response>" + hrefElem(collPath(kind)) + "<d:status>" + statusLine(507) +
				"</d:status><d:error><d:number-of-matches-within-limits/></d:error></d:response>")
		}
		b.WriteString("<d:sync-token>" + cs.token + "</d:sync-token>" + multistatusClose)
	default:
		s.opErrorResponse(m, &opError{code: opUnsupported}, kind)
		return
	}
	m.xml(http.StatusMultiStatus, b.String())
}

func containsCompFilter(n *xnode, name string) bool {
	if n.Name.Local == "comp-filter" && strings.EqualFold(n.attr("name"), name) {
		return true
	}
	for _, c := range n.Children {
		if containsCompFilter(c, name) {
			return true
		}
	}
	return false
}
