package ssrf

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestIsBlockedIP(t *testing.T) {
	g := &Guard{}

	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"0.0.0.1",
		"0.1.2.3",
		"0.255.255.255",
		"224.0.0.1",
		"::1",
		"fc00::1",
		"fe80::1",
		"::ffff:127.0.0.1",
		"::ffff:0.0.0.1",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("failed to parse IP %q", raw)
		}
		if !g.IsBlockedIP(ip) {
			t.Errorf("expected %s to be blocked", raw)
		}
	}

	if !g.IsBlockedIP(nil) {
		t.Error("expected nil IP to be blocked")
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if g.IsBlockedIP(ip) {
			t.Errorf("expected public IP %s to be allowed", raw)
		}
	}
}

func TestIsBlockedIP_AllowCIDRs(t *testing.T) {
	_, cidr, err := net.ParseCIDR("10.42.0.0/16")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	g := &Guard{AllowCIDRs: []*net.IPNet{cidr}}

	if g.IsBlockedIP(net.ParseIP("10.42.1.5")) {
		t.Fatal("expected 10.42.1.5 to be allowed by AllowCIDRs")
	}
	if !g.IsBlockedIP(net.ParseIP("10.43.1.5")) {
		t.Fatal("expected 10.43.1.5 to remain blocked")
	}
}

func TestValidateURL(t *testing.T) {
	ctx := context.Background()
	g := &Guard{
		AllowHosts: []string{"trusted.internal"},
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			switch host {
			case "public.example":
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			case "rebind.example":
				return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("127.0.0.1")}, nil
			default:
				return nil, errors.New("not found")
			}
		},
	}

	if err := g.ValidateURL(ctx, "https://public.example/webhook"); err != nil {
		t.Fatalf("expected public.example to pass, got %v", err)
	}
	if err := g.ValidateURL(ctx, "http://public.example/webhook"); !errors.Is(err, ErrBlockedScheme) {
		t.Fatalf("expected ErrBlockedScheme for http, got %v", err)
	}
	if err := g.ValidateURL(ctx, "https://127.0.0.1/hook"); !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP for 127.0.0.1, got %v", err)
	}
	if err := g.ValidateURL(ctx, "https://169.254.169.254/latest/meta-data"); !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP for metadata IP, got %v", err)
	}
	if err := g.ValidateURL(ctx, "https://rebind.example/hook"); !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP when any resolved IP is private, got %v", err)
	}
	if err := g.ValidateURL(ctx, "https://trusted.internal/hook"); err != nil {
		t.Fatalf("expected AllowHosts entry to pass, got %v", err)
	}
}

func TestDialContextAndHTTPClient(t *testing.T) {
	ctx := context.Background()

	// Strict guard blocks direct loopback IP and DNS rebinding at dial time.
	strictGuard := &Guard{
		AllowHTTP: true,
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			if host == "rebind.example" {
				return []net.IP{net.ParseIP("127.0.0.1")}, nil
			}
			return nil, errors.New("unexpected lookup")
		},
	}

	if _, err := strictGuard.DialContext(ctx, "tcp", "127.0.0.1:443"); !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP for 127.0.0.1, got %v", err)
	}
	if _, err := strictGuard.DialContext(ctx, "tcp", "rebind.example:443"); !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP for rebind.example, got %v", err)
	}

	client := strictGuard.NewHTTPClient(2 * time.Second)
	if client.Timeout != 2*time.Second {
		t.Fatalf("expected 2s timeout, got %v", client.Timeout)
	}
	if err := client.CheckRedirect(&http.Request{}, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected CheckRedirect to return http.ErrUseLastResponse, got %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:18080/hook", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := client.Do(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("expected client.Do to fail with ErrBlockedIP, got %v", err)
	}
}

func TestValidateMailPort(t *testing.T) {
	for _, p := range []int{993, 143, 465, 587} {
		if err := ValidateMailPort(p, nil); err != nil {
			t.Errorf("expected default mail port %d to be allowed, got %v", p, err)
		}
	}

	for _, p := range []int{0, -1, 22, 25, 80, 443, 3306, 6379, 65536} {
		if err := ValidateMailPort(p, nil); !errors.Is(err, ErrBlockedPort) {
			t.Errorf("expected port %d to be blocked with ErrBlockedPort, got %v", p, err)
		}
	}

	if err := ValidateMailPort(2525, []int{2525, 1143}); err != nil {
		t.Fatalf("expected exception port 2525 to be allowed, got %v", err)
	}
	if err := ValidateMailPort(8080, []int{2525, 1143}); !errors.Is(err, ErrBlockedPort) {
		t.Fatalf("expected non-exception port 8080 to be blocked, got %v", err)
	}
}

func TestNewSafeDialer_PortAndIPRejection(t *testing.T) {
	ctx := context.Background()
	dialer := NewSafeDialer(DialerConfig{
		AllowedPorts: []int{2525},
		Timeout:      time.Second,
	})

	// Port rejection via Control hook before connect.
	for _, addr := range []string{"93.184.216.34:22", "93.184.216.34:80", "93.184.216.34:6379"} {
		if _, err := dialer.DialContext(ctx, "tcp", addr); !errors.Is(err, ErrBlockedPort) {
			t.Errorf("expected ErrBlockedPort for %s, got %v", addr, err)
		}
	}

	// IP rejection for RFC 1918, RFC 4193, loopback, link-local, and cloud metadata.
	blockedAddrs := []string{
		"127.0.0.1:993",
		"10.0.0.1:993",
		"172.16.0.1:587",
		"192.168.1.1:465",
		"169.254.169.254:993",
		"[::1]:993",
		"[fc00::1]:143",
		"[fd00::1]:993",
		"[fe80::1]:993",
		"10.0.0.1:2525",
	}
	for _, addr := range blockedAddrs {
		if _, err := dialer.DialContext(ctx, "tcp", addr); !errors.Is(err, ErrBlockedIP) {
			t.Errorf("expected ErrBlockedIP for %s, got %v", addr, err)
		}
	}

	// Verify Control directly for an allowed public IP + exception port.
	if err := dialer.Control("tcp4", "93.184.216.34:2525", nil); err != nil {
		t.Fatalf("expected Control to allow 93.184.216.34:2525, got %v", err)
	}
}
