package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter/conformance"
)

const providerUsage = `urmailctl provider — Provider tooling

Usage:
  urmailctl provider conformance [--builtin | --package FILE.urplug | --host-url URL --plugin-id ID]
                                 [--contract source.calendar.sync@1|source.contacts.sync@1|all]
                                 [--provider-id DECL_ID] [--mailbox ID] [--core-version V] [--strict] [--json]

Runs the writable-source conformance suite (design §11) against a provider:
  --builtin     the SDK reference implementation (self-test; the default when no other target is given)
  --package     a local .urplug, loaded into an in-process WASM host (nothing is installed or contacted)
  --host-url    a running plugin host (+ --plugin-id); the control secret is read from the environment
Exit status is non-zero when a must-level check fails (should-level too with --strict).
The suite writes and deletes its own marker items; use a scratch mailbox/account on real backends.
`

func runProvider(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(providerUsage)
		return nil
	}
	switch args[0] {
	case "conformance":
		return runProviderConformance(ctx, args[1:], os.Stdout)
	default:
		fmt.Print(providerUsage)
		return fmt.Errorf("unknown provider command %q", args[0])
	}
}

// providerConformanceHostSecret 是 --host-url 模式读取控制密钥的接缝（测试替换）。
var providerConformanceHostSecret = func() string { return pluginsecret.HostControl(os.Getenv, nil) }

type conformanceReport struct {
	Contract string               `json:"contract"`
	Target   string               `json:"target"`
	OK       bool                 `json:"ok"`
	Pass     int                  `json:"pass"`
	MustFail int                  `json:"must_fail"`
	Should   int                  `json:"should_fail"`
	Skipped  int                  `json:"skipped"`
	Results  []conformance.Result `json:"results"`
}

type conformanceFailure struct{ must, should int }

func (e *conformanceFailure) Error() string {
	return fmt.Sprintf("conformance failed: %d must-level and %d should-level check(s)", e.must, e.should)
}

func runProviderConformance(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("provider conformance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		builtin    = fs.Bool("builtin", false, "run against the SDK reference implementation")
		pkg        = fs.String("package", "", "path to a local .urplug package")
		hostURL    = fs.String("host-url", "", "plugin host base URL")
		pluginID   = fs.String("plugin-id", "", "plugin ID on the host (with --host-url)")
		contract   = fs.String("contract", "all", "contract to test, or all")
		providerID = fs.String("provider-id", "", "provider declaration id from providers.ext (defaults to the only declaration)")
		mailbox    = fs.Int64("mailbox", 1, "mailbox id used for the run (the isolation check also uses mailbox+1)")
		strict     = fs.Bool("strict", false, "treat should-level failures as failures")
		asJSON     = fs.Bool("json", false, "machine-readable output")
		coreVer    = fs.String("core-version", contracts.SyncMinCoreVersion, "core version the in-process host claims (compatibility check for --package)")
		timeout    = fs.Duration("timeout", 20*time.Second, "per-call timeout")
	)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, providerUsage)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	modes := 0
	for _, b := range []bool{*builtin, *pkg != "", *hostURL != ""} {
		if b {
			modes++
		}
	}
	if modes > 1 {
		return errors.New("--builtin, --package and --host-url are mutually exclusive")
	}
	if modes == 0 {
		*builtin = true
	}
	if *mailbox <= 0 {
		return errors.New("--mailbox must be positive")
	}
	contractList, err := conformanceContracts(*contract)
	if err != nil {
		return err
	}

	var (
		targetName string
		call       conformance.CallFunc
		decls      map[string]string // contract → 声明 id
		closeFn    = func() {}
	)
	switch {
	case *builtin:
		targetName = "builtin (SDK reference implementation)"
		call, decls = nil, map[string]string{}
	case *pkg != "":
		targetName = "package " + *pkg
		call, decls, closeFn, err = openConformancePackage(ctx, *pkg, *coreVer)
		if err != nil {
			return err
		}
	default:
		if strings.TrimSpace(*pluginID) == "" {
			return errors.New("--host-url requires --plugin-id")
		}
		if strings.TrimSpace(*providerID) == "" {
			return errors.New("--host-url requires --provider-id (the id of the providers.ext declaration)")
		}
		secret := providerConformanceHostSecret()
		if secret == "" {
			return errors.New("the plugin host control secret is not configured (URMAIL_PLUGIN_HOST_SECRET / HostControl)")
		}
		targetName = "host " + *pluginID
		client := plugin.ProviderClient{BaseURL: *hostURL, ControlSecret: secret}
		id := *pluginID
		call = func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
			return client.Call(ctx, id, req)
		}
		decls = map[string]string{}
	}
	defer closeFn()

	var reports []conformanceReport
	var worst conformanceFailure
	for _, c := range contractList {
		target := conformance.Target{Contract: c, ProviderID: *providerID, MailboxID: *mailbox, Call: call, Timeout: *timeout}
		if *builtin {
			target = conformance.HandlerTarget(c, plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2}))
			target.MailboxID, target.Timeout = *mailbox, *timeout
		} else if target.ProviderID == "" {
			target.ProviderID = decls[c]
		}
		if !*builtin && target.ProviderID == "" && *hostURL == "" {
			// 包里没有声明这个契约：只在明确指定了 --contract 时才是错误。
			if *contract != "all" {
				return fmt.Errorf("the package declares no %s provider", c)
			}
			continue
		}
		rep := conformance.Run(ctx, target)
		pass, mf, sf, skip := rep.Counts()
		reports = append(reports, conformanceReport{Contract: c, Target: targetName, OK: rep.OK(*strict), Pass: pass, MustFail: mf, Should: sf, Skipped: skip, Results: rep.Results})
		worst.must += mf
		if *strict {
			worst.should += sf
		}
	}
	if len(reports) == 0 {
		return errors.New("nothing to test: the package declares no source.*.sync@1 provider")
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(reports); err != nil {
			return err
		}
	} else {
		printConformance(out, reports)
	}
	if worst.must > 0 || worst.should > 0 {
		return &worst
	}
	return nil
}

func conformanceContracts(v string) ([]string, error) {
	switch strings.TrimSpace(v) {
	case "", "all":
		return []string{plugingo.ProviderCalendarSync, plugingo.ProviderContactsSync}, nil
	case plugingo.ProviderCalendarSync, "calendar":
		return []string{plugingo.ProviderCalendarSync}, nil
	case plugingo.ProviderContactsSync, "contacts":
		return []string{plugingo.ProviderContactsSync}, nil
	}
	return nil, fmt.Errorf("unknown contract %q (want %s, %s or all)", v, plugingo.ProviderCalendarSync, plugingo.ProviderContactsSync)
}

func printConformance(out io.Writer, reports []conformanceReport) {
	for _, r := range reports {
		_, _ = fmt.Fprintf(out, "%s — %s\n", r.Contract, r.Target)
		tw := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
		for _, x := range r.Results {
			detail := x.Detail
			if detail != "" {
				detail = " — " + detail
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s%s\n", strings.ToUpper(string(x.Status)), x.Level, x.Name, detail)
		}
		_ = tw.Flush()
		verdict := "OK"
		if !r.OK {
			verdict = "FAILED"
		}
		_, _ = fmt.Fprintf(out, "  => %s (pass %d, must-fail %d, should-fail %d, skipped %d)\n\n", verdict, r.Pass, r.MustFail, r.Should, r.Skipped)
	}
}

// openConformancePackage 把本地 .urplug 装进进程内 WASM 宿主（不安装、不联网、不写库）。
// 返回按契约取的第一个同步声明 id。
func openConformancePackage(ctx context.Context, path, coreVersion string) (conformance.CallFunc, map[string]string, func(), error) {
	raw, err := os.ReadFile(path) //nolint:gosec // 运维显式指定的本地包
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read package: %w", err)
	}
	contents, err := pluginhost.ExtractURPlug(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse package: %w", err)
	}
	manifest := contents.Manifest
	if manifest.Providers == nil {
		return nil, nil, nil, errors.New("the package declares no providers")
	}
	decls := map[string]string{}
	for _, c := range []string{plugingo.ProviderCalendarSync, plugingo.ProviderContactsSync} {
		for _, rawDecl := range manifest.Providers.Ext[c] {
			var d plugingo.SourceSyncDecl
			if json.Unmarshal(rawDecl, &d) == nil && d.ID != "" {
				decls[c] = d.ID
				break
			}
		}
	}
	manager := pluginhost.NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := manager.LoadOrUpdate(ctx, pluginhost.PluginSpec{PluginID: manifest.ID, CoreVersion: coreVersion, Enabled: true, PackageBytes: raw, Contents: contents}); err != nil {
		manager.Close(context.Background())
		return nil, nil, nil, fmt.Errorf("load package: %w", err)
	}
	id := manifest.ID
	call := func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		return manager.CallProvider(ctx, id, req)
	}
	return call, decls, func() { manager.Close(context.Background()) }, nil
}
