// urmail-readproxy — W3 restricted read-only collection entry (compose v2
// contract). Host-side, unprivileged, no writes, no docker socket: forwards
// exactly GET /metrics from an allowlisted collector to ONE fixed upstream.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bushixiucai/urmail/internal/readproxy"
)

func main() {
	listen := flag.String("listen", "", "listen address (required; e.g. the private bridge gateway IP:9101)")
	upstream := flag.String("upstream", "", "fixed pushgateway base URL (required; no per-request override)")
	allow := flag.String("allow-from", "", "comma-separated collector source CIDRs (required; fail-closed refuse-all when empty)")
	maxInFlight := flag.Int("max-in-flight", readproxy.DefaultMaxInFlight, "concurrent in-flight admission bound")
	maxConns := flag.Int("max-accepted-conns", readproxy.DefaultMaxAcceptedConns, "simultaneously open accepted-connection budget (slow headers + idle + in-flight)")
	upstreamTimeout := flag.Duration("upstream-timeout", readproxy.DefaultUpstreamTimeout, "upstream request timeout")
	flag.Parse()
	cfg := readproxy.Config{
		ListenAddr:       strings.TrimSpace(*listen),
		Upstream:         strings.TrimSpace(*upstream),
		AllowFrom:        strings.Split(*allow, ","),
		MaxInFlight:      *maxInFlight,
		MaxAcceptedConns: *maxConns,
		UpstreamTimeout:  *upstreamTimeout,
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "urmail-readproxy: invalid configuration: %v\n", err)
		os.Exit(9)
	}
	os.Exit(runReadProxy(cfg))
}

func runReadProxy(cfg readproxy.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := readproxy.Run(ctx, cfg, nil); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "urmail-readproxy: %v\n", err)
		return 1
	}
	return 0
}
