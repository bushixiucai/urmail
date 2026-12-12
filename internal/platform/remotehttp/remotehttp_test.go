package remotehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyMatrix(t *testing.T) {
	cases := map[string]Class{
		"8.8.8.8":                              ClassPublic,
		"1.1.1.1":                              ClassPublic,
		"2606:4700:4700::1111":                 ClassPublic,
		"10.1.2.3":                             ClassPrivate,
		"172.16.0.1":                           ClassPrivate,
		"172.31.255.255":                       ClassPrivate,
		"172.32.0.1":                           ClassPublic,
		"192.168.1.1":                          ClassPrivate,
		"100.64.0.1":                           ClassPrivate,
		"fd12:3456::1":                         ClassPrivate,
		"127.0.0.1":                            ClassSpecial,
		"127.255.255.254":                      ClassSpecial,
		"::1":                                  ClassSpecial,
		"198.18.0.1":                           ClassSpecial,
		"240.0.0.1":                            ClassSpecial,
		"192.0.2.1":                            ClassSpecial,
		"169.254.169.254":                      ClassNever,
		"169.254.0.1":                          ClassNever,
		"100.100.100.200":                      ClassNever,
		"168.63.129.16":                        ClassNever,
		"0.0.0.0":                              ClassNever,
		"0.1.2.3":                              ClassNever,
		"255.255.255.255":                      ClassNever,
		"224.0.0.1":                            ClassNever,
		"::":                                   ClassNever,
		"fe80::1":                              ClassNever,
		"ff02::1":                              ClassNever,
		"fd00:ec2::254":                        ClassNever,
		"::ffff:127.0.0.1":                     ClassSpecial,
		"::ffff:10.0.0.1":                      ClassPrivate,
		"::ffff:169.254.169.254":               ClassNever,
		"::ffff:8.8.8.8":                       ClassPublic,  // 映射地址按嵌入的 IPv4 判定，连接时仍走 IPv4。
		"::127.0.0.1":                          ClassSpecial, // IPv4 兼容地址
		"::8.8.8.8":                            ClassSpecial,
		"64:ff9b::7f00:1":                      ClassSpecial, // NAT64 指向 127.0.0.1
		"64:ff9b::a9fe:a9fe":                   ClassSpecial, // NAT64 指向元数据
		"2002:7f00:1::1":                       ClassSpecial, // 6to4 嵌入 127.0.0.1
		"2001:0:4136:e378:8000:63bf:3fff:fdd2": ClassSpecial, // Teredo
		"2001:db8::1":                          ClassSpecial,
		"100::1":                               ClassSpecial,
		"fec0::1":                              ClassSpecial,
	}
	for in, want := range cases {
		addr := netip.MustParseAddr(in)
		if got := ClassifyAddr(addr); got != want {
			t.Errorf("ClassifyAddr(%s) = %s, want %s", in, got, want)
		}
	}
	if ClassifyAddr(netip.MustParseAddr("fe80::1%eth0")) != ClassNever {
		t.Error("zoned address must be never")
	}
	if Classify(nil) != ClassNever {
		t.Error("nil IP must be never")
	}
	if Classify(net.ParseIP("1.2.3.4")) != ClassPublic {
		t.Error("16-byte form of IPv4 must classify as public")
	}
}

func TestParseEndpointMatrix(t *testing.T) {
	good := map[string]string{
		"https://api.example.com":                "https://api.example.com:443",
		"https://API.Example.COM/":               "https://api.example.com:443",
		"HTTPS://api.example.com:8443/urmail/v1": "https://api.example.com:8443/urmail/v1",
		"https://api.example.com/a/b/":           "https://api.example.com:443/a/b",
		"https://8.8.8.8/x":                      "https://8.8.8.8:443/x",
		"https://[2606:4700:4700::1111]:8443":    "https://[2606:4700:4700::1111]:8443",
		"https://[2606:4700:4700::1111]":         "https://[2606:4700:4700::1111]:443",
		"https://xn--fiq228c.example.com":        "https://xn--fiq228c.example.com:443",
		"https://intranet-svc/":                  "https://intranet-svc:443",
	}
	for in, want := range good {
		ep, err := ParseEndpoint(in)
		if err != nil {
			t.Errorf("ParseEndpoint(%q) unexpected error: %v", in, err)
			continue
		}
		if ep.URL() != want {
			t.Errorf("ParseEndpoint(%q).URL() = %q, want %q", in, ep.URL(), want)
		}
	}
	bad := []string{
		"", " ", "http://example.com", "ftp://example.com", "//example.com", "example.com",
		"https://", "https:///path", "https://user@example.com", "https://user:pw@example.com",
		"https://example.com@evil.com", "https://evil.com#@example.com", "https://example.com?x=1",
		"https://example.com/#frag", "https://example.com:0", "https://example.com:65536", "https://example.com:-1",
		"https://example.com:443x", "https://example.com:", "https://example.com:0443",
		"https://2130706433/", "https://0x7f000001/", "https://0x7f.0.0.1/", "https://0177.0.0.1/",
		"https://127.1/", "https://127.0.1/", "https://017700000001/", "https://1.2.3.4.5/",
		"https://127.0.0.1.nip.io.1/", "https://localhost.123/", "https://[::ffff:127.0.0.1]/",
		"https://[::ffff:7f00:1]/", "https://[::FFFF:1.2.3.4]/", "https://[fe80::1%25eth0]/",
		"https://[::1", "https://[::1]x/", "https://exa mple.com/", "https://example.com./",
		"https://exa%6dple.com/", "https://example.com\\@evil.com/", "https://example.com/%2e%2e/",
		"https://example.com/a/../b", "https://example.com/a/./b", "https://example.com//a",
		"https://example.com/a b", "https://例子.测试/", "https://example.com/\x00",
		"https://example.com/a\r\nHost: evil", "https://-bad.example.com/", "https://bad-.example.com/",
		"https://a..b/", "https://" + strings.Repeat("a", 64) + ".com/", "https://１２７.0.0.1/",
		"https://[0:0:0:0:0:0:0:1]/", // 非规范 IPv6 写法
		"https://" + strings.Repeat("a.", 130) + "com/",
	}
	for _, in := range bad {
		if ep, err := ParseEndpoint(in); err == nil {
			t.Errorf("ParseEndpoint(%q) = %+v, want error", in, ep)
		} else if !errors.Is(err, ErrInvalidEndpoint) {
			t.Errorf("ParseEndpoint(%q) error %v does not wrap ErrInvalidEndpoint", in, err)
		}
	}
}

func TestPolicyEvaluate(t *testing.T) {
	hostRule, _ := ParseHostRule("Internal.Corp", []int{8443})
	cidrRule, err := ParseCIDRRule("10.20.0.0/16", nil)
	if err != nil {
		t.Fatal(err)
	}
	loopback, err := ParseCIDRRule("127.0.0.0/8", []int{9000})
	if err != nil {
		t.Fatal(err)
	}
	p := Policy{Hosts: []HostRule{hostRule}, CIDRs: []CIDRRule{cidrRule, loopback}}
	type tc struct {
		host, ip string
		port     int
		reason   string // 空表示允许
	}
	for _, c := range []tc{
		{"api.example.com", "8.8.8.8", 443, ""},
		{"api.example.com", "8.8.8.8", 8443, ""},
		{"api.example.com", "8.8.8.8", 22, ReasonPortNotAllowed},
		{"api.example.com", "8.8.8.8", 6379, ReasonPortNotAllowed},
		{"api.example.com", "10.1.1.1", 443, ReasonAddressInternal}, // 公网域名解析到内网：DNS 重绑定典型场景
		{"api.example.com", "10.20.1.1", 443, ""},                   // CIDR 放行
		{"api.example.com", "10.20.1.1", 80, ReasonPortNotAllowed},
		{"internal.corp", "10.9.9.9", 8443, ""},
		{"internal.corp", "10.9.9.9", 443, ReasonPortNotAllowed},
		{"internal.corp", "127.0.0.1", 8443, ReasonPortNotAllowed}, // 主机规则不能放行回环（命中回环 CIDR 但端口不符）
		{"api.example.com", "127.0.0.1", 443, ReasonPortNotAllowed},
		{"api.example.com", "127.0.0.1", 9000, ""}, // 显式 CIDR 才能放行回环
		{"api.example.com", "::1", 9000, ReasonAddressInternal},
		{"internal.corp", "169.254.169.254", 8443, ReasonAddressNever},
		{"api.example.com", "169.254.169.254", 443, ReasonAddressNever},
		{"api.example.com", "::ffff:169.254.169.254", 443, ReasonAddressNever},
		{"api.example.com", "::ffff:127.0.0.1", 443, ReasonAddressInternal},
		{"api.example.com", "fe80::1", 443, ReasonAddressNever},
		{"api.example.com", "0.0.0.0", 443, ReasonAddressNever},
	} {
		err := p.Evaluate(c.host, netip.MustParseAddr(c.ip), c.port)
		switch {
		case c.reason == "" && err != nil:
			t.Errorf("%s(%s):%d unexpectedly blocked: %v", c.host, c.ip, c.port, err)
		case c.reason != "":
			var be *BlockedError
			if !errors.As(err, &be) || be.Reason != c.reason {
				t.Errorf("%s(%s):%d = %v, want reason %s", c.host, c.ip, c.port, err, c.reason)
			} else if !errors.Is(err, ErrBlocked) {
				t.Errorf("error does not match ErrBlocked")
			}
		}
	}
	// 零值策略只放行公网。
	if err := (Policy{}).Evaluate("x.example.com", netip.MustParseAddr("192.168.1.1"), 443); err == nil {
		t.Error("zero policy must block private addresses")
	}
}

func TestRuleValidation(t *testing.T) {
	for _, bad := range []string{"0.0.0.0/0", "10.0.0.0/7", "::/0", "2000::/8", "169.254.0.0/16", "169.254.169.254/32", "fe80::/10", "::ffff:10.0.0.0/104", "nonsense", "10.0.0.1/33", ""} {
		if _, err := ParseCIDRRule(bad, nil); !errors.Is(err, ErrInvalidRule) {
			t.Errorf("ParseCIDRRule(%q) err = %v, want ErrInvalidRule", bad, err)
		}
	}
	for _, bad := range []string{"", "a b", "0x7f.1", "2130706433", "127.1", "https://x.com", "x.com/", "x.com:443"} {
		if _, err := ParseHostRule(bad, nil); !errors.Is(err, ErrInvalidRule) {
			t.Errorf("ParseHostRule(%q) err = %v, want ErrInvalidRule", bad, err)
		}
	}
	if _, err := ParseHostRule("x.com", []int{0}); !errors.Is(err, ErrInvalidRule) {
		t.Error("port 0 must be rejected")
	}
	if _, err := ParseCIDRRule("10.1.2.3/16", []int{70000}); !errors.Is(err, ErrInvalidRule) {
		t.Error("port 70000 must be rejected")
	}
	r, err := ParseCIDRRule("10.1.2.3/16", []int{8443, 443, 443})
	if err != nil || r.Prefix.String() != "10.1.0.0/16" || len(r.Ports) != 2 || r.Ports[0] != 443 {
		t.Errorf("unexpected normalization: %+v err=%v", r, err)
	}
}

// 测试用 TLS 服务器：证书覆盖 127.0.0.1，通过 CIDR 规则放行回环。
func newTLSServer(t *testing.T, h http.Handler) (*httptest.Server, *Client, Policy, int) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	_, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	rule, err := ParseCIDRRule("127.0.0.0/8", []int{port})
	if err != nil {
		t.Fatal(err)
	}
	cl := &Client{TLSConfig: &tls.Config{RootCAs: pool}}
	return srv, cl, Policy{CIDRs: []CIDRRule{rule}}, port
}

func TestClientHappyPath(t *testing.T) {
	var gotPath, gotHdr string
	srv, cl, pol, _ := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotHdr = r.URL.Path, r.Header.Get("X-Test")
		_, _ = w.Write([]byte("pong"))
	}))
	resp, err := cl.Do(context.Background(), pol, Request{
		Method: http.MethodPost, URL: srv.URL + "/urmail/v1/ping",
		Header: http.Header{"X-Test": {"1"}}, Body: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || string(resp.Body) != "pong" || gotPath != "/urmail/v1/ping" || gotHdr != "1" {
		t.Fatalf("unexpected: %+v path=%q hdr=%q", resp, gotPath, gotHdr)
	}
}

func TestClientBlocksWithoutAllowlist(t *testing.T) {
	var hits atomic.Int32
	srv, cl, _, _ := newTLSServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	_, err := cl.Do(context.Background(), Policy{}, Request{URL: srv.URL + "/x"})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
	if hits.Load() != 0 {
		t.Fatal("server must not be contacted")
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	srv, cl, pol, _ := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("final"))
	}))
	_, err := cl.Do(context.Background(), pol, Request{URL: srv.URL + "/start"})
	if !errors.Is(err, ErrRedirect) {
		t.Fatalf("err = %v, want ErrRedirect", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("redirect target was contacted: hits=%d", hits.Load())
	}
}

func TestClientResponseLimit(t *testing.T) {
	srv, cl, pol, _ := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	if _, err := cl.Do(context.Background(), pol, Request{URL: srv.URL + "/x", MaxResponseBytes: 1024}); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}
	if r, err := cl.Do(context.Background(), pol, Request{URL: srv.URL + "/x", MaxResponseBytes: 4096}); err != nil || len(r.Body) != 2048 {
		t.Fatalf("unexpected: %v", err)
	}
	if _, err := cl.Do(context.Background(), pol, Request{URL: srv.URL + "/x", Body: make([]byte, 20), MaxRequestBytes: 10}); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("err = %v, want ErrRequestTooLarge", err)
	}
}

func TestClientTimeout(t *testing.T) {
	srv, cl, pol, _ := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	start := time.Now()
	_, err := cl.Do(context.Background(), pol, Request{URL: srv.URL + "/x", Timeout: 150 * time.Millisecond})
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("expected a quick timeout, err=%v elapsed=%s", err, time.Since(start))
	}
}

// DNS 重绑定：同一主机名第一次解析为公网地址、之后解析为回环。每次拨号都重新校验，因此第二次必须被拒绝。
func TestClientDNSRebinding(t *testing.T) {
	var lookups atomic.Int32
	cl := &Client{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
	d := cl.dialer(Policy{})
	// 第一次：公网地址，通过校验阶段（拨号本身会因网络不可达或超时失败，但不能是 BlockedError）。
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err := d(ctx, "tcp", "rebind.example.com:443")
	cancel()
	if errors.Is(err, ErrBlocked) {
		t.Fatalf("first dial must pass validation, got %v", err)
	}
	// 第二次：同名解析为回环，必须被拒。
	_, err = d(context.Background(), "tcp", "rebind.example.com:443")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("second dial err = %v, want ErrBlocked", err)
	}
}

// 混合记录：只要有一个地址不合规就整体拒绝。
func TestClientMixedRecordsRejected(t *testing.T) {
	cl := &Client{Lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("169.254.169.254")}, nil
	}}
	_, err := cl.dialer(Policy{})(context.Background(), "tcp", "mixed.example.com:443")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
}

func TestClientResolveFailureIsBlocked(t *testing.T) {
	cl := &Client{Lookup: func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("nxdomain") }}
	if _, err := cl.dialer(Policy{})(context.Background(), "tcp", "nx.example.com:443"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v", err)
	}
	cl = &Client{Lookup: func(context.Context, string) ([]netip.Addr, error) { return nil, nil }}
	if _, err := cl.dialer(Policy{})(context.Background(), "tcp", "empty.example.com:443"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v", err)
	}
}

// IPv4 映射 / NAT64 / 6to4 写法的 IP 字面量，即使通过其它入口进入拨号器也会被拒绝。
func TestClientDialerRejectsEncodedLoopbacks(t *testing.T) {
	cl := &Client{}
	for _, a := range []string{
		"[::ffff:127.0.0.1]:443", "[::ffff:7f00:1]:443", "[64:ff9b::7f00:1]:443", "[2002:7f00:1::]:443",
		"[::1]:443", "127.0.0.1:443", "[::]:443", "0.0.0.0:443", "169.254.169.254:443", "[fe80::1]:443",
		"8.8.8.8:22", "8.8.8.8:0",
	} {
		if _, err := cl.dialer(Policy{})(context.Background(), "tcp", a); !errors.Is(err, ErrBlocked) {
			t.Errorf("dial %s err = %v, want ErrBlocked", a, err)
		}
	}
}

func TestClientRejectsBadURLs(t *testing.T) {
	cl := &Client{}
	for _, u := range []string{"http://example.com/x", "https://127.1/x", "https://example.com/x?y=1", "https://u@example.com/"} {
		if _, err := cl.Do(context.Background(), Policy{}, Request{URL: u}); !errors.Is(err, ErrInvalidEndpoint) {
			t.Errorf("Do(%q) err = %v, want ErrInvalidEndpoint", u, err)
		}
	}
}

func TestPolicyFingerprintStable(t *testing.T) {
	a, _ := ParseCIDRRule("10.0.0.0/8", []int{443, 8443})
	b, _ := ParseHostRule("x.corp", nil)
	p1 := Policy{Hosts: []HostRule{b}, CIDRs: []CIDRRule{a}}
	p2 := Policy{CIDRs: []CIDRRule{a}, Hosts: []HostRule{b}}
	if p1.Fingerprint() != p2.Fingerprint() || p1.Fingerprint() == (Policy{}).Fingerprint() {
		t.Error("fingerprint must be order independent and rule sensitive")
	}
}
