package mailauth

import (
	"fmt"
	"net"
	"strconv"
)

// ValidateLoopbackMilterAddr accepts only the loopback forms the receive-auth
// capture milter may bind: an IPv4 address in 127.0.0.0/8, IPv6 ::1, or the
// literal host "localhost", with a numeric port 1-65535. Everything else —
// wildcard addresses, LAN or foreign host names, missing or invalid ports —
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
	if host == "localhost" || host == "::1" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("milter listen address %q: host %q is not loopback", addr, host)
	}
	return nil
}
