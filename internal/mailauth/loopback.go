package mailauth

import (
	"fmt"
	"net"
	"strconv"
)

// ValidateLoopbackMilterAddr accepts only IP-literal loopback forms for the
// receive-auth capture milter: an IPv4 address in 127.0.0.0/8 or the IPv6
// literal ::1 (bracketed in the address, e.g. "[::1]:11339"), with a numeric
// port 1-65535. Host NAMES (including "localhost") are rejected on purpose:
// a name is not proof of loopback, only a literal loopback IP is. Everything
// else — wildcard addresses, LAN or foreign hosts, missing or invalid ports —
// is rejected so neither the renderer nor the runtime can wire a non-loopback
// or dead endpoint. An empty address is the caller's "disabled" signal and is
// handled by the caller, not here.
func ValidateLoopbackMilterAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("milter listen address %q: %w", addr, err)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("milter listen address %q: invalid port %q", addr, port)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("milter listen address %q: host %q is not a loopback IP literal", addr, host)
	}
	return nil
}
