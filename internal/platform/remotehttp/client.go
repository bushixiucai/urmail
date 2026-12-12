package remotehttp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 客户端错误。
var (
	// ErrRedirect 表示对端返回了重定向；远程调用一律不跟随重定向。
	ErrRedirect = errors.New("remotehttp: redirects are not followed")
	// ErrResponseTooLarge 表示响应体超过上限。
	ErrResponseTooLarge = errors.New("remotehttp: response exceeds the size limit")
	// ErrRequestTooLarge 表示请求体超过上限。
	ErrRequestTooLarge = errors.New("remotehttp: request exceeds the size limit")
)

const (
	// DefaultMaxResponseBytes 是默认响应体上限（与 WASM Provider 一致，8 MiB）。
	DefaultMaxResponseBytes int64 = 8 << 20
	// DefaultTimeout 是默认单次调用超时。
	DefaultTimeout = 5 * time.Second
	maxCachedPools = 64
)

// Request 是一次出站请求。URL 必须是 ParseEndpoint 可接受的规范 https URL。
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
	// Timeout 为 0 时使用 DefaultTimeout。
	Timeout time.Duration
	// MaxResponseBytes 为 0 时使用 DefaultMaxResponseBytes。
	MaxResponseBytes int64
	// MaxRequestBytes 为 0 时使用 DefaultMaxResponseBytes。
	MaxRequestBytes int64
}

// Response 是完整读入内存的响应（受上限约束）。
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Client 是 SSRF 加固的 HTTPS 客户端。零值可用；并发安全。
type Client struct {
	// Lookup 解析主机名；nil 使用系统解析器。测试可注入。
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// TLSConfig 仅供测试注入根证书；生产为 nil。MinVersion 始终被抬到 TLS 1.2。
	TLSConfig *tls.Config

	mu    sync.Mutex
	pools map[string]*http.Client
	order []string
}

func (c *Client) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if c.Lookup != nil {
		return c.Lookup(ctx, host)
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return ips, nil
}

// Do 发起请求。策略在每次拨号时执行，因此 DNS 在校验之后被改写也无法绕过（连接用的就是被校验的那个地址）。
func (c *Client) Do(ctx context.Context, policy Policy, req Request) (*Response, error) {
	ep, err := ParseEndpoint(req.URL)
	if err != nil {
		return nil, err
	}
	maxReq := req.MaxRequestBytes
	if maxReq <= 0 {
		maxReq = DefaultMaxResponseBytes
	}
	if int64(len(req.Body)) > maxReq {
		return nil, ErrRequestTooLarge
	}
	maxResp := req.MaxResponseBytes
	if maxResp <= 0 {
		maxResp = DefaultMaxResponseBytes
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	method := req.Method
	if method == "" {
		method = http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, method, ep.URL(), bytes.NewReader(req.Body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidEndpoint, err)
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			httpReq.Header.Add(k, v)
		}
	}
	httpReq.Header.Del("Host")
	resp, err := c.clientFor(policy).Do(httpReq)
	if err != nil {
		var be *BlockedError
		if errors.As(err, &be) {
			return nil, be
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, ErrRedirect
	}
	if resp.ContentLength > maxResp {
		return nil, ErrResponseTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResp+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxResp {
		return nil, ErrResponseTooLarge
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: body}, nil
}

// CloseIdleConnections 关闭所有策略连接池中的空闲连接（下一次调用会重新解析并重新校验目标地址）。
func (c *Client) CloseIdleConnections() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cl := range c.pools {
		cl.CloseIdleConnections()
	}
}

func (c *Client) clientFor(policy Policy) *http.Client {
	key := policy.Fingerprint()
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl, ok := c.pools[key]; ok {
		return cl
	}
	if c.pools == nil {
		c.pools = make(map[string]*http.Client)
	}
	for len(c.order) >= maxCachedPools {
		old := c.order[0]
		c.order = c.order[1:]
		if cl := c.pools[old]; cl != nil {
			cl.CloseIdleConnections()
		}
		delete(c.pools, old)
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.TLSConfig != nil {
		tlsCfg = c.TLSConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
	}
	transport := &http.Transport{
		Proxy:                  nil, // 绝不使用环境代理：代理会替我们解析并连接任意目标。
		DialContext:            c.dialer(policy),
		TLSClientConfig:        tlsCfg,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    4,
		MaxConnsPerHost:        16,
		IdleConnTimeout:        30 * time.Second,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
		DisableCompression:     true,
	}
	cl := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	c.pools[key] = cl
	c.order = append(c.order, key)
	return cl
}

// dialer 返回执行策略的拨号函数：解析 → 逐个校验（任何一个被拒即整体拒绝，防止「混合记录」把内网地址
// 夹在公网地址之间）→ 只拨已校验的字面 IP；socket 层 Control 再校验一次最终地址。
func (c *Client) dialer(policy Policy) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidEndpoint, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, &BlockedError{Reason: ReasonPortNotAllowed}
		}
		host = strings.ToLower(host)
		var addrs []netip.Addr
		if lit, perr := netip.ParseAddr(host); perr == nil {
			addrs = []netip.Addr{lit}
		} else {
			addrs, err = c.lookup(ctx, host)
			if err != nil {
				return nil, &BlockedError{Reason: ReasonResolveFailed}
			}
		}
		if len(addrs) == 0 {
			return nil, &BlockedError{Reason: ReasonNoAddress}
		}
		ssrfPolicy := policy
		ssrfPolicy.DenyPublic = false
		for _, a := range addrs {
			if err := ssrfPolicy.Evaluate(host, a, port); err != nil {
				return nil, err
			}
		}
		if policy.DenyPublic {
			for _, a := range addrs {
				if err := policy.Evaluate(host, a, port); err != nil {
					return nil, err
				}
			}
		}
		d := &net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error {
				h, p, err := net.SplitHostPort(address)
				if err != nil {
					return &BlockedError{Reason: ReasonNoAddress}
				}
				a, err := netip.ParseAddr(h)
				if err != nil {
					return &BlockedError{Reason: ReasonNoAddress}
				}
				pn, _ := strconv.Atoi(p)
				return policy.Evaluate(host, a, pn)
			},
		}
		var lastErr error
		for _, a := range addrs {
			conn, derr := d.DialContext(ctx, network, net.JoinHostPort(a.String(), portStr))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
}
