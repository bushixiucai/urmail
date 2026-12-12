package davsource

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

// 本文件是只读镜像（Client）与可写同步适配器（sync/davadapter，M5 T3a）共用的「安全层」：
//   - SSRF 守卫的拨号（ssrf.Guard）、整体超时；
//   - 一律不跟随重定向，且凭据永远不会发往集合所在 host:port 之外；
//   - 集合 URL 校验（仅 https、无 userinfo / query / fragment）；
//   - 响应限长读取；
//   - href 必须与集合同源且位于集合路径之下（拒绝 `..` 段）。
//
// 这些行为原先内嵌在 client.go 中，此处原样抽出以便写入侧复用；只读镜像的可观察行为不变。

// 共享的大小 / 数量上限。
const (
	// MaxResponseBytes 是单个 DAV 响应正文的上限（解压后）。
	MaxResponseBytes = maxReportBytes
	// MaxListItems 是单个 multistatus 响应允许的条目数上限。
	MaxListItems = maxReportItems
	// MaxKeyBytes 是条目 key（转义路径）的字节上限。
	MaxKeyBytes = 2048
	// MaxUsernameBytes / MaxPasswordBytes 是凭据长度上限。
	MaxUsernameBytes = 512
	MaxPasswordBytes = 4096
)

// ErrOriginMismatch 表示带凭据的请求指向了集合 host:port 之外（含重定向），已在发出前被拦截。
var ErrOriginMismatch = errors.New("davsource: credentialed request left the pinned origin")

var (
	defaultHTTPOnce   sync.Once
	defaultHTTPClient *http.Client
)

func defaultClient() *http.Client {
	defaultHTTPOnce.Do(func() {
		defaultHTTPClient = (&ssrf.Guard{}).NewHTTPClient(25 * time.Second)
	})
	return defaultHTTPClient
}

// SafeHTTPClient 返回进程共享的、经 SSRF 守卫拨号的 HTTP 客户端（超时 25 秒、不跟随重定向）。
func SafeHTTPClient() *http.Client { return defaultClient() }

// NoRedirect 返回 c 的浅拷贝，其 CheckRedirect 永远返回 http.ErrUseLastResponse（任何 3xx 都原样交还调用方）。
// c 为 nil 时基于共享的 SSRF 守卫客户端。
func NoRedirect(c *http.Client) *http.Client {
	if c == nil {
		c = defaultClient()
	}
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cp.Jar = nil
	return &cp
}

// originPinned 在传输层再设一道闸：带 Authorization 的请求只允许发往被钉住的 host:port。
// Go 标准库跟随重定向时按「主机名」而非 host:port 决定是否剥离凭据（同为 127.0.0.1 的跨端口跳转会带凭据），
// 所以这里不依赖 CheckRedirect 一处防线：即使某条代码路径将来误开了重定向，凭据也发不出去。
type originPinned struct {
	rt   http.RoundTripper
	host string
}

func (t originPinned) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "" && !strings.EqualFold(req.URL.Host, t.host) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrOriginMismatch
	}
	rt := t.rt
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(req)
}

// PinnedClient 返回 c 的拷贝：不跟随任何重定向，且带凭据的请求只能发往 base 的 host:port。
func PinnedClient(c *http.Client, base *url.URL) *http.Client {
	cp := NoRedirect(c)
	cp.Transport = originPinned{rt: cp.Transport, host: base.Host}
	return cp
}

// ParseCollectionURL 校验并规整集合 URL：仅 https、有主机名、无 userinfo / query / fragment、凭据长度受限，
// 并保证路径以 "/" 结尾。
func ParseCollectionURL(raw, username, password string) (*url.URL, error) {
	base, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.RawQuery != "" || base.Fragment != "" || len(username) > MaxUsernameBytes || len(password) > MaxPasswordBytes {
		return nil, ErrInvalid
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
		if base.RawPath != "" {
			base.RawPath += "/"
		}
	}
	return base, nil
}

// ReadBounded 最多读取 limit 字节；超过上限或读取失败返回 ErrIncomplete（绝不返回被截断的数据）。
func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, ErrIncomplete
	}
	return body, nil
}

// ResolveHref 把响应里的 href 解析为绝对 URL，并要求其与 base 同源、位于 base 路径之下、
// 不带 query / fragment / userinfo，且不含 "." / ".." 路径段。不满足返回 ErrIncomplete。
func ResolveHref(base *url.URL, raw string) (*url.URL, error) {
	href, err := base.Parse(strings.TrimSpace(raw))
	if err != nil || href.Scheme != base.Scheme || href.Host != base.Host ||
		!strings.HasPrefix(href.Path, base.Path) || href.RawQuery != "" || href.Fragment != "" || href.User != nil {
		return nil, ErrIncomplete
	}
	for _, seg := range strings.Split(href.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, ErrIncomplete
		}
	}
	return href, nil
}
