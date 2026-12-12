package davadapter

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 适配器级的体积常量。MaxItemBytes 与引擎 / 设计文档 §5 的单条上限一致（≤262144）。
const (
	maxItemBytes   = 262144
	maxFetchBatch  = 50
	maxETagBytes   = 256
	defaultTimeout = 25 * time.Second
	userAgent      = "urMail-sync/1"
)

// 只出现在 AdapterError.Cause 里的静态原因：绝不带 URL / 主机 / 凭据 / 内容（隐私红线）。
var (
	errNetwork     = errors.New("davadapter: network error")
	errTLS         = errors.New("davadapter: TLS verification failed")
	errBlockedHost = errors.New("davadapter: destination is not allowed")
	errTruncated   = errors.New("davadapter: response was cut short")
	errDeadline    = errors.New("davadapter: request deadline exceeded")
	errOversize    = errors.New("davadapter: response exceeds the size limit")
	errMalformed   = errors.New("davadapter: malformed response")
	errBadHref     = errors.New("davadapter: response references a resource outside the collection")
	errDupHref     = errors.New("davadapter: response lists a resource twice")
	errTooManyRows = errors.New("davadapter: response has too many entries")
	errBadETag     = errors.New("davadapter: invalid etag in response")
	errBadItem     = errors.New("davadapter: item rejected locally")
	errStatus      = errors.New("davadapter: unexpected status")
	errOrigin      = errors.New("davadapter: request left the pinned origin")
)

func aerr(code synctypes.ErrorCode, cause error) *synctypes.AdapterError {
	return &synctypes.AdapterError{Code: code, Cause: cause}
}

// resp 是一次已读完（有界）的响应。
type resp struct {
	status    int
	header    http.Header
	body      []byte
	truncated bool // 仅 prefix 模式：正文超过 limit，body 为前 limit+1 字节
}

// doOpts 是一次请求的读取 / 语义选项。
type doOpts struct {
	limit  int64 // 响应正文上限（字节）
	write  bool  // 写请求（PUT / DELETE）：传输层失败可能已被应用
	prefix bool  // 超限时返回前 limit+1 字节并标记 truncated，而不是报错（条目正文用）
}

// conn 是对一个集合的、带凭据的 HTTP 会话：不跟随重定向、凭据只发往钉住的 host:port、响应有界。
type conn struct {
	hc      *http.Client
	base    *url.URL // 集合 URL（路径以 "/" 结尾）
	user    string
	pass    string
	timeout time.Duration
}

func newConn(hc *http.Client, base *url.URL, user, pass string, timeout time.Duration) *conn {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	// PinnedClient = 不跟随任何 3xx（CheckRedirect 返回 ErrUseLastResponse）+ 传输层「凭据只发往钉住的 host:port」。
	return &conn{hc: davsource.PinnedClient(hc, base), base: base, user: user, pass: pass, timeout: timeout}
}

// do 发出请求并读取有界响应。
//   - 任何 3xx 都不跟随，统一折算为 REDIRECT；
//   - 响应正文最多 limit 字节（解压后）：超出 ⇒ TOO_LARGE，中途断开 ⇒ INCOMPLETE；
//   - write=true 时，请求一旦开始写出就可能已被应用：之后的传输层失败带 Uncertain。
func (c *conn) do(ctx context.Context, method string, u *url.URL, hdr http.Header, body []byte, o doOpts) (*resp, error) {
	limit, write := o.limit, o.write
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, aerr(synctypes.ErrRejected, errBadItem)
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("User-Agent", userAgent)
	if c.user != "" || c.pass != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	var started bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { started = true }}
	req = req.WithContext(httptrace.WithClientTrace(ctx, trace))

	res, err := c.hc.Do(req)
	if err != nil {
		return nil, transportError(ctx, err, write && started)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, aerr(synctypes.ErrRedirect, nil)
	}
	var (
		data      []byte
		rerr      error
		truncated bool
	)
	if o.prefix {
		data, truncated, rerr = readPrefix(res.Body, limit)
	} else {
		data, rerr = readLimited(res.Body, limit)
	}
	if rerr != nil {
		code := synctypes.ErrIncomplete
		if errors.Is(rerr, errOversize) {
			code = synctypes.ErrTooLarge
		}
		e := aerr(code, rerr)
		// 写请求已拿到响应头（说明服务器已处理）却读不完正文：结果不明确，让引擎读回对账。
		e.Uncertain = write && code == synctypes.ErrIncomplete
		return nil, e
	}
	return &resp{status: res.StatusCode, header: res.Header, body: data, truncated: truncated}, nil
}

// readLimited 最多读 limit 字节；超限报 errOversize（绝不返回被截断的数据），读失败报 errTruncated。
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, errTruncated
	}
	if int64(len(data)) > limit {
		return nil, errOversize
	}
	return data, nil
}

// readPrefix 读取至多 limit 字节并丢弃其余（用于 GET 条目正文：超长时返回 limit+1 字节让引擎判 TOO_LARGE）。
func readPrefix(r io.Reader, limit int64) ([]byte, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, errTruncated
	}
	if int64(len(data)) > limit {
		return data, true, nil
	}
	return data, false, nil
}

// transportError 把传输层错误折算成适配器错误，原因一律替换成静态文案（url.Error 会带完整 URL）。
func transportError(ctx context.Context, err error, uncertain bool) *synctypes.AdapterError {
	var ae *synctypes.AdapterError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, davsource.ErrOriginMismatch):
		return aerr(synctypes.ErrRedirect, errOrigin)
	case errors.Is(err, ssrf.ErrBlockedIP), errors.Is(err, ssrf.ErrBlockedPort), errors.Is(err, ssrf.ErrBlockedScheme), errors.Is(err, ssrf.ErrInvalidURL):
		return aerr(synctypes.ErrSourceForbidden, errBlockedHost)
	case errors.Is(ctx.Err(), context.Canceled):
		return &synctypes.AdapterError{Code: synctypes.ErrTemporary, Cause: context.Canceled}
	}
	code, cause := synctypes.ErrTemporary, errNetwork
	var (
		ne      net.Error
		unknown x509.UnknownAuthorityError
		inval   x509.CertificateInvalidError
		host    x509.HostnameError
		rec     tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		code, cause = synctypes.ErrTimeout, errDeadline
	case errors.As(err, &unknown), errors.As(err, &inval), errors.As(err, &host), errors.As(err, &rec):
		cause = errTLS
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		cause = errTruncated
	}
	e := &synctypes.AdapterError{Code: code, Cause: cause}
	if uncertain {
		e.Code, e.Uncertain = synctypes.ErrTimeout, true
	}
	return e
}

// statusError 把非预期的 HTTP 状态折算成适配器错误。write=true 表示写请求（PUT / DELETE）。
func statusError(r *resp, write bool) *synctypes.AdapterError {
	st := r.status
	cond := davCondition(r.body)
	switch {
	case st == http.StatusUnauthorized:
		return aerr(synctypes.ErrAuthFailed, nil)
	case st == http.StatusForbidden:
		switch cond {
		case "max-resource-size":
			return aerr(synctypes.ErrTooLarge, nil)
		case "valid-calendar-data", "valid-address-data", "valid-calendar-object-resource", "no-uid-conflict",
			"allowed-attendee-scheduling-object-change", "supported-calendar-data", "supported-calendar-component",
			"supported-address-data", "no-uid-conflict-address":
			return aerr(synctypes.ErrRejected, nil)
		case "valid-sync-token":
			return aerr(synctypes.ErrCursorReset, nil)
		case "supported-report":
			return aerr(synctypes.ErrUnsupported, nil)
		}
		if write {
			return aerr(synctypes.ErrWriteForbidden, nil)
		}
		return aerr(synctypes.ErrSourceForbidden, nil)
	case st == http.StatusNotFound:
		// 集合 / 端点不存在（条目级 404 由调用方按语义处理，不会走到这里）。
		return aerr(synctypes.ErrSourceForbidden, nil)
	case st == http.StatusPreconditionFailed:
		return aerr(synctypes.ErrPreconditionFailed, nil)
	case st == http.StatusRequestEntityTooLarge:
		return aerr(synctypes.ErrTooLarge, nil)
	case st == http.StatusInsufficientStorage:
		return aerr(synctypes.ErrRejected, nil)
	case st == http.StatusMethodNotAllowed || st == http.StatusNotImplemented || st == http.StatusUnsupportedMediaType:
		return aerr(synctypes.ErrUnsupported, nil)
	case st == http.StatusTooManyRequests:
		e := aerr(synctypes.ErrRateLimited, nil)
		e.RetryAfter = parseRetryAfter(r.header.Get("Retry-After"))
		return e
	case st == http.StatusBadRequest || st == http.StatusConflict || st == http.StatusUnprocessableEntity || st == http.StatusGone:
		if write {
			return aerr(synctypes.ErrRejected, nil)
		}
		return aerr(synctypes.ErrTemporary, errStatus)
	case st == http.StatusServiceUnavailable:
		e := aerr(synctypes.ErrTemporary, errStatus)
		e.RetryAfter = parseRetryAfter(r.header.Get("Retry-After"))
		return e
	case st >= 500:
		e := aerr(synctypes.ErrTemporary, errStatus)
		// 500 / 502 / 504：写请求可能已被应用（网关超时、应用后出错）；503 一般表示未处理。
		e.Uncertain = write && st != http.StatusServiceUnavailable
		e.RetryAfter = parseRetryAfter(r.header.Get("Retry-After"))
		return e
	}
	return aerr(synctypes.ErrTemporary, errStatus)
}

// parseRetryAfter 解析秒数或 HTTP 日期；非法 / 过去 → 0（由引擎取默认退避并封顶）。
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// davCondition 从 DAV 错误体（<d:error><c:valid-calendar-data/></d:error>）取前置条件名；解析失败返回空。
func davCondition(body []byte) string {
	if len(body) == 0 || len(body) > 8<<10 {
		return ""
	}
	root, err := parseXMLDoc(body)
	if err != nil || root == nil || root.name.Local != "error" || len(root.kids) == 0 {
		return ""
	}
	return root.kids[0].name.Local
}
