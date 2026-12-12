package pluginhost

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	extism "github.com/extism/go-sdk"
	"github.com/tetratelabs/wazero"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

// Plugin runtime status constants.
const (
	StatusRunning              = "running"
	StatusDegraded             = "degraded"
	StatusStopped              = "stopped"
	StatusDisabledIncompatible = "disabled_incompatible"
	StatusDisabledCrashLoop    = "disabled_crashloop"

	defaultMemoryMaxMB  = 64
	maxMemoryMaxMB      = 256
	maxVarBytes         = 2 << 20 // 2 MiB
	defaultCallTimeout  = 5 * time.Second
	maxCallTimeout      = 60 * time.Second
	defaultTickTimeout  = 30 * time.Second
	maxTickTimeout      = 60 * time.Second
	defaultMaxInstances = 4
	maxAllowedInstances = 64
	maxCallOutputBytes  = 8 << 20 // 8 MiB

	defaultDegradeThreshold   = 5
	crashLoopDisableThreshold = 3
	// scopeFailureThreshold is the number of consecutive failures after which a
	// single hook scope counts as persistently failing.
	scopeFailureThreshold = 3
	// multiScopeEscalation is the number of distinct persistently failing hook
	// scopes that escalates to plugin-level degrade / crash-loop accounting.
	multiScopeEscalation = 2
	crashLoopWindow      = 15 * time.Minute
	maxExtractTotalBytes = 64 << 20 // 64 MiB
)

// Sentinel errors returned by the pluginhost runtime.
var (
	ErrPluginNotFound       = errors.New("pluginhost: plugin not found")
	ErrPluginDegraded       = errors.New("pluginhost: plugin is in crash-loop backoff")
	ErrPoolClosed           = errors.New("pluginhost: plugin pool closed")
	ErrFunctionNotExport    = errors.New("pluginhost: exported function not found")
	ErrPluginIncompatible   = errors.New("pluginhost: plugin incompatible with core contracts")
	ErrHostCapabilityDenied = errors.New("pluginhost: host capability denied")
)

// IncompatibleLoadError describes a contract compatibility failure encountered
// while loading a plugin.
type IncompatibleLoadError struct {
	PluginID string
	Report   contracts.CompatibilityReport
}

func (e *IncompatibleLoadError) Error() string {
	if e == nil {
		return ErrPluginIncompatible.Error()
	}
	parts := make([]string, 0, len(e.Report.FailedContracts))
	for _, fc := range e.Report.FailedContracts {
		parts = append(parts, fmt.Sprintf("%s %s (required=%s actual=%s)", fc.Kind, fc.ID, fc.Required, fc.Actual))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s: plugin %s", ErrPluginIncompatible.Error(), e.PluginID)
	}
	return fmt.Sprintf("%s: plugin %s: %s", ErrPluginIncompatible.Error(), e.PluginID, strings.Join(parts, "; "))
}

// Unwrap returns ErrPluginIncompatible.
func (e *IncompatibleLoadError) Unwrap() error {
	return ErrPluginIncompatible
}

// WasmConfig mirrors the wasm section of manifest.json v2.
type WasmConfig struct {
	MemoryMaxMB   int `json:"memory_max_mb,omitempty"`
	CallTimeoutMS int `json:"call_timeout_ms,omitempty"`
	TickTimeoutMS int `json:"tick_timeout_ms,omitempty"`
	MaxInstances  int `json:"max_instances,omitempty"`
}

// RouteSpec declares an HTTP or static route exposed by a plugin.
//
// The route path is relative to the plugin namespace: the external URL is
// "/_plugin/<plugin_id>" + path. The legacy "path_prefix" key is no longer
// read; a route without a path is ignored and never matches any request.
type RouteSpec struct {
	Path       string `json:"path,omitempty"`
	Kind       string `json:"kind"` // "http" | "static"
	Auth       string `json:"auth,omitempty"`
	BridgePath string `json:"bridge_path,omitempty"`
	// AllowedScriptOrigins extends the CSP script-src of static routes.
	AllowedScriptOrigins []string `json:"allowed_script_origins,omitempty"`
}

// RelPath returns the plugin-relative route path ("" when the route declares
// none, in which case it is ignored).
func (r RouteSpec) RelPath() string {
	return strings.TrimSpace(r.Path)
}

// TickSpec declares a periodic tick job for a plugin.
type TickSpec struct {
	Name     string `json:"name"`
	Interval string `json:"interval"`
}

// ActionSpec declares a console action button for a plugin.
type ActionSpec struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// ManifestV2 is the subset of the plugin manifest needed by the WASM host.
type ManifestV2 struct {
	SchemaVersion    int                          `json:"schema_version,omitempty"`
	Kind             string                       `json:"kind,omitempty"`
	ID               string                       `json:"id"`
	Name             string                       `json:"name,omitempty"`
	Version          string                       `json:"version"`
	Publisher        string                       `json:"publisher,omitempty"`
	Description      string                       `json:"description,omitempty"`
	License          string                       `json:"license,omitempty"`
	Compatibility    *contracts.PluginCompatInput `json:"compatibility,omitempty"`
	Wasm             WasmConfig                   `json:"wasm,omitempty"`
	Scopes           []string                     `json:"scopes,omitempty"`
	Delegated        []string                     `json:"delegated_scopes,omitempty"`
	HostCapabilities []string                     `json:"host_capabilities,omitempty"`
	Provides         []string                     `json:"provides,omitempty"`
	Hooks            []contracts.HookCompatSpec   `json:"hooks,omitempty"`
	BackendHooks     json.RawMessage              `json:"backend_hooks,omitempty"`
	Events           []string                     `json:"events,omitempty"`
	Providers        *contracts.Providers         `json:"providers,omitempty"`
	Routes           []RouteSpec                  `json:"routes,omitempty"`
	AllowedHosts     []string                     `json:"allowed_hosts,omitempty"`
	Ticks            []TickSpec                   `json:"ticks,omitempty"`
	Actions          []ActionSpec                 `json:"actions,omitempty"`

	// EventsPublished 是应用声明的自定义事件（EX-28），宿主加载闸门据此认定「订阅自己发布的事件」。
	EventsPublished []contracts.PublishedEvent `json:"events_published,omitempty"`
}

// EffectiveHostCapabilities returns the host capabilities declared by the
// manifest. Nothing is ever granted implicitly.
func (m ManifestV2) EffectiveHostCapabilities() []string {
	return append([]string(nil), m.HostCapabilities...)
}

// EffectiveCompatibility builds a contracts.PluginCompatInput from the manifest.
// compatibility.core_sdk is mandatory (enforced by contracts.EvaluatePlugin);
// there are no defaults for legacy manifests.
func (m ManifestV2) EffectiveCompatibility() contracts.PluginCompatInput {
	var in contracts.PluginCompatInput
	if m.Compatibility != nil {
		in = *m.Compatibility
	}
	in.ManifestSchema = m.SchemaVersion
	in.AppID = m.ID
	in.PublishedEvents = append([]contracts.PublishedEvent(nil), m.EventsPublished...)
	if len(in.Hooks) == 0 && len(m.Hooks) > 0 {
		in.Hooks = append([]contracts.HookCompatSpec(nil), m.Hooks...)
	}
	if len(in.Provides) == 0 && len(m.Provides) > 0 {
		in.Provides = append([]string(nil), m.Provides...)
	}
	if len(in.Events) == 0 && len(m.Events) > 0 {
		in.Events = append([]string(nil), m.Events...)
	}
	if m.SchemaVersion == contracts.AppPlatformManifestVersion && m.Providers != nil {
		in.Events = make([]string, 0, len(m.Providers.EventSubscriptions))
		for _, event := range m.Providers.EventSubscriptions {
			in.Events = append(in.Events, event.Event)
		}
	}
	if len(in.HostCapabilities) == 0 {
		in.HostCapabilities = m.EffectiveHostCapabilities()
	}
	return in
}

// StaticFile holds an extracted static asset in memory.
type StaticFile struct {
	Content     []byte
	ContentType string
	ETag        string
}

// URPlugContents holds the parsed contents of a .urplug tar.gz package.
type URPlugContents struct {
	ManifestRaw []byte
	Manifest    ManifestV2
	WasmBytes   []byte
	StaticFiles map[string]StaticFile
	UIFiles     map[string]StaticFile
	I18nFiles   map[string][]byte
	Signature   string
}

// ExtractURPlug parses a .urplug tar.gz archive into memory.
func ExtractURPlug(pkgBytes []byte) (*URPlugContents, error) {
	if len(pkgBytes) == 0 {
		return nil, errors.New("pluginhost: empty package bytes")
	}
	gz, err := gzip.NewReader(strings.NewReader(string(pkgBytes)))
	if err != nil {
		return nil, fmt.Errorf("pluginhost: open gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	out := &URPlugContents{
		StaticFiles: make(map[string]StaticFile),
		UIFiles:     make(map[string]StaticFile),
		I18nFiles:   make(map[string][]byte),
	}

	var totalRead int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("pluginhost: read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
			return nil, fmt.Errorf("pluginhost: invalid archive path %q", hdr.Name)
		}
		if hdr.Size < 0 || totalRead+hdr.Size > maxExtractTotalBytes {
			return nil, errors.New("pluginhost: archive exceeds maximum extracted size")
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
		if err != nil {
			return nil, fmt.Errorf("pluginhost: read entry %q: %w", clean, err)
		}
		if int64(len(data)) > hdr.Size {
			return nil, fmt.Errorf("pluginhost: entry %q exceeded declared size", clean)
		}
		totalRead += int64(len(data))

		switch {
		case clean == "manifest.json":
			out.ManifestRaw = data
			if err := json.Unmarshal(data, &out.Manifest); err != nil {
				return nil, fmt.Errorf("pluginhost: parse manifest.json: %w", err)
			}
		case clean == "plugin.wasm":
			out.WasmBytes = data
		case clean == "signature":
			out.Signature = strings.TrimSpace(string(data))
		case strings.HasPrefix(clean, "static/"):
			rel := strings.TrimPrefix(clean, "static/")
			if rel != "" {
				out.StaticFiles[rel] = NewStaticFile(rel, data)
			}
		case strings.HasPrefix(clean, "ui/"):
			rel := strings.TrimPrefix(clean, "ui/")
			if rel != "" {
				out.UIFiles[rel] = NewStaticFile(rel, data)
			}
		case strings.HasPrefix(clean, "i18n/"):
			rel := strings.TrimPrefix(clean, "i18n/")
			if rel != "" {
				out.I18nFiles[rel] = data
			}
		}
	}

	if len(out.ManifestRaw) == 0 {
		return nil, errors.New("pluginhost: missing manifest.json in .urplug")
	}
	if len(out.WasmBytes) == 0 {
		return nil, errors.New("pluginhost: missing plugin.wasm in .urplug")
	}
	return out, nil
}

// NewStaticFile builds a StaticFile with inferred Content-Type and SHA-256 ETag.
func NewStaticFile(name string, data []byte) StaticFile {
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	sum := sha256.Sum256(data)
	return StaticFile{
		Content:     data,
		ContentType: ct,
		ETag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
	}
}

// StatusChangeCallback is invoked when a plugin transitions between running and degraded.
type StatusChangeCallback func(pluginID, status, lastError string)

// ApprovedHookSpec describes an enabled, admin-approved hook binding for a plugin.
//
// Terminal actions (reject/defer/deny/require_challenge/quarantine) are only
// honored for hooks that are SecurityCritical AND approved by an administrator
// (decision D5). Approval is explicit: the control plane sends
// `"approved": true` for hooks the administrator approved, and a hook without
// that member (or with `"approved": false`) is treated as NOT approved and is
// never loaded. The zero value is therefore unapproved too.
type ApprovedHookSpec struct {
	Stage            string `json:"stage"`
	Kind             string `json:"kind,omitempty"`
	Priority         int    `json:"priority"`
	TimeoutMS        int    `json:"timeout_ms"`
	FailPolicy       string `json:"fail_policy"`
	SecurityCritical bool   `json:"security_critical"`
	Enabled          bool   `json:"enabled"`
	// Approved is true only when the control plane sent `"approved": true`.
	Approved bool `json:"approved"`
	// AttachmentContent is true only for an attachment.scan@1 hook whose app the
	// administrator explicitly granted attachment-content access (M4). The zero
	// value means the hook only ever sees attachment metadata and sha256.
	AttachmentContent bool `json:"attachment_content,omitempty"`
}

// canTerminate reports whether this hook may issue a terminal decision.
func (h ApprovedHookSpec) canTerminate() bool {
	return h.SecurityCritical && h.Enabled && h.Approved
}

// PluginSpec describes the desired runtime configuration of an enabled plugin.
type PluginSpec struct {
	PluginID                 string
	Version                  string
	Digest                   string
	CoreVersion              string
	Enabled                  bool
	PackageBytes             []byte
	Contents                 *URPlugContents // Optional pre-extracted contents
	ApprovedHosts            []string
	ApprovedHostCapabilities []string
	DomainScope              string
	AllowedDomains           []string
	ApprovedHooks            []ApprovedHookSpec
	ApprovedBackendHooks     []ApprovedHookSpec
	ExplicitAllowedOrigins   []string
	OAuthClientID            string
	OAuthClientSecret        string
	TokenProvider            TokenProvider
	TokenURL                 string
	GatewayURL               string
	GatewayClient            *http.Client
	OutboundClient           *http.Client
	MailDialContext          func(ctx context.Context, network, addr string) (net.Conn, error)
	MailTLSConfig            *tls.Config
	ExtraMailPorts           []int
	ProxyURL                 string
	AllowHTTP                bool
	SSRFGuard                *ssrf.Guard
	KVStore                  KVStore
	EventSecret              []byte
	// CallContextSecret 签名 host_call 转发的调用上下文；为空时由 HostManager.SetCallContextSecret 提供。
	CallContextSecret []byte
	// HostCalls 覆盖 host_call 能力注册表（测试用）；nil 时使用进程级默认注册表。
	HostCalls    *HostCapabilityRegistry
	ConfigJSON   []byte
	ConfigDigest string
}

// PluginStatus summarizes the live runtime state of a loaded plugin.
type PluginStatus struct {
	PluginID            string `json:"plugin_id"`
	Version             string `json:"version"`
	Digest              string `json:"digest"`
	Status              string `json:"status"`
	LastError           string `json:"last_error,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
}

// PluginRuntime manages the compiled WASM module and bounded instance pool for one plugin.
type PluginRuntime struct {
	spec         PluginSpec
	manifest     ManifestV2
	staticFiles  map[string]StaticFile
	uiFiles      map[string]StaticFile
	compiled     *extism.CompiledPlugin
	callTimeout  time.Duration
	tickTimeout  time.Duration
	maxInstances int
	// inflight 是每应用并发在途上限（默认 max_instances/2，至少 1）。
	inflight *InflightLimiter

	sem    chan struct{}
	pool   chan *extism.Plugin
	poolMu sync.Mutex
	closed atomic.Bool

	mu                  sync.Mutex
	status              string
	lastError           string
	consecutiveFailures int
	degradedAt          time.Time
	degradedFailures    int
	backoffUntil        time.Time
	// scopes holds per-scope (hook/stage) failure state so that a poison input
	// for one hook only backs off that hook instead of the whole plugin.
	scopes         map[string]*scopeHealth
	onStatusChange StatusChangeCallback
	logger         *slog.Logger
	// now is an injectable clock for tests (nil means time.Now).
	now func() time.Time
}

// scopeHealth tracks consecutive failures and backoff for one failure scope.
type scopeHealth struct {
	consecutiveFailures int
	backoffUntil        time.Time
	lastError           string
}

type failureScopeKey struct{}

// WithFailureScope tags ctx so failures of calls made with it are accounted
// to the given scope (for example "hook:smtp.inbound@1") rather than to the
// plugin as a whole. Calls without a scope keep plugin-level accounting.
func WithFailureScope(ctx context.Context, scope string) context.Context {
	return context.WithValue(ctx, failureScopeKey{}, scope)
}

type noBackoffKey struct{}

// WithoutBackoff marks calls made with ctx as exempt from failure backoff:
// they are always attempted, even while the plugin or the failure scope is in a
// backoff window. Failures are still recorded (status, last error, crash-loop
// accounting) so health reporting is unchanged.
//
// It is used for approved security_critical fail-closed hooks. Such a hook
// already answers a failure fail-closed for the one message that triggered it;
// a backoff window would instead make every message wait out the window with a
// fail-closed answer, so a single poison message could defer the whole site.
func WithoutBackoff(ctx context.Context) context.Context {
	return context.WithValue(ctx, noBackoffKey{}, true)
}

func withoutBackoff(ctx context.Context) bool {
	v, _ := ctx.Value(noBackoffKey{}).(bool)
	return v
}

func failureScopeFrom(ctx context.Context) string {
	s, _ := ctx.Value(failureScopeKey{}).(string)
	return s
}

func (r *PluginRuntime) clock() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

// NewPluginRuntime compiles the plugin WASM and initializes its bounded instance pool.
func NewPluginRuntime(ctx context.Context, spec PluginSpec, logger *slog.Logger, onStatus StatusChangeCallback) (*PluginRuntime, error) {
	if spec.PluginID == "" {
		return nil, errors.New("pluginhost: plugin_id is required")
	}
	contents := spec.Contents
	if contents == nil {
		var err error
		contents, err = ExtractURPlug(spec.PackageBytes)
		if err != nil {
			return nil, err
		}
	}
	if spec.Version == "" {
		spec.Version = contents.Manifest.Version
	}
	if spec.Digest == "" {
		sum := sha256.Sum256(contents.WasmBytes)
		spec.Digest = hex.EncodeToString(sum[:])
	}

	coreVer := contracts.NormalizeCoreVersion(spec.CoreVersion)
	// 调用点分类（EX-29）：插件宿主进程没有数据库，加载闸门只用内建契约（下限评估）；
	// 订阅他人自定义事件在此记为 pending 而不阻断加载，安装期已由服务端含快照评估。
	compatReport := contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), contents.Manifest.EffectiveCompatibility())
	if contents.Manifest.SchemaVersion == contracts.AppPlatformManifestVersion && len(contents.Manifest.BackendHooks) > 0 {
		compatReport.Compatible = false
		compatReport.FailedContracts = append(compatReport.FailedContracts, contracts.FailedContract{
			Kind: "manifest", ID: "backend_hooks", Required: "absent", Actual: "declared",
		})
	}
	if !compatReport.Compatible {
		return nil, &IncompatibleLoadError{
			PluginID: spec.PluginID,
			Report:   compatReport,
		}
	}

	var approvedHostCaps []string
	if spec.ApprovedHostCapabilities != nil {
		approvedHostCaps = append([]string(nil), spec.ApprovedHostCapabilities...)
	} else {
		// Production sources (control plane / PG watcher) always send an explicit
		// approved list; a nil list only comes from direct loads (CLI, tests), which
		// fall back to the capabilities the package itself declares.
		approvedHostCaps = contents.Manifest.EffectiveHostCapabilities()
	}

	memMB := contents.Manifest.Wasm.MemoryMaxMB
	if memMB <= 0 {
		memMB = defaultMemoryMaxMB
	}
	if memMB > maxMemoryMaxMB {
		memMB = maxMemoryMaxMB
	}
	maxPages := uint32(memMB * 16) // 1 WASM page = 64 KiB = 1/16 MiB

	callTimeout := defaultCallTimeout
	if contents.Manifest.Wasm.CallTimeoutMS > 0 {
		callTimeout = time.Duration(contents.Manifest.Wasm.CallTimeoutMS) * time.Millisecond
		if callTimeout > maxCallTimeout {
			callTimeout = maxCallTimeout
		}
	}
	tickTimeout := defaultTickTimeout
	if contents.Manifest.Wasm.TickTimeoutMS > 0 {
		tickTimeout = time.Duration(contents.Manifest.Wasm.TickTimeoutMS) * time.Millisecond
		if tickTimeout > maxTickTimeout {
			tickTimeout = maxTickTimeout
		}
	}
	maxInst := contents.Manifest.Wasm.MaxInstances
	if maxInst <= 0 {
		maxInst = defaultMaxInstances
	}
	if maxInst > maxAllowedInstances {
		maxInst = maxAllowedInstances
	}

	tokenProvider := spec.TokenProvider
	if spec.OAuthClientID != "" && spec.OAuthClientSecret != "" {
		tokenURL := spec.TokenURL
		tokenHTTPClient := spec.GatewayClient
		if tokenURL == "" && spec.GatewayURL != "" {
			if strings.HasPrefix(spec.GatewayURL, "unix://") {
				tokenURL = "http://unix/api/open/v1/oauth/token" //nolint:gosec // Unix socket OAuth token endpoint URL, not a credential
				if tokenHTTPClient == nil {
					tokenHTTPClient = newGatewayHTTPClient(spec.GatewayURL, defaultGatewayTimeout)
				}
			} else {
				tokenURL = strings.TrimRight(spec.GatewayURL, "/") + "/api/open/v1/oauth/token"
			}
		} else if tokenHTTPClient == nil && strings.HasPrefix(spec.GatewayURL, "unix://") {
			tokenHTTPClient = newGatewayHTTPClient(spec.GatewayURL, defaultGatewayTimeout)
		}
		tokenProvider = &OAuthTokenManager{
			TokenURL:     tokenURL,
			ClientID:     spec.OAuthClientID,
			ClientSecret: spec.OAuthClientSecret,
			HTTPClient:   tokenHTTPClient,
		}
	}

	inflight := NewInflightLimiter(DefaultInflightLimit(maxInst))
	env := &HostEnv{
		Inflight:                 inflight,
		CallContextSecret:        spec.CallContextSecret,
		HostCalls:                spec.HostCalls,
		PluginID:                 spec.PluginID,
		GatewayURL:               spec.GatewayURL,
		GatewayClient:            spec.GatewayClient,
		OutboundClient:           spec.OutboundClient,
		MailDialContext:          spec.MailDialContext,
		MailTLSConfig:            spec.MailTLSConfig,
		ExtraMailPorts:           append([]int(nil), spec.ExtraMailPorts...),
		TokenProvider:            tokenProvider,
		ApprovedHosts:            append([]string(nil), spec.ApprovedHosts...),
		ApprovedHostCapabilities: approvedHostCaps,
		ExplicitAllowedOrigins:   append([]string(nil), spec.ExplicitAllowedOrigins...),
		ProxyURL:                 spec.ProxyURL,
		AllowHTTP:                spec.AllowHTTP,
		SSRFGuard:                spec.SSRFGuard,
		KVStore:                  spec.KVStore,
		Logger:                   logger,
	}
	hostFuncs := BuildHostFunctions(env)

	extismManifest := extism.Manifest{
		Wasm: []extism.Wasm{
			extism.WasmData{
				Data: contents.WasmBytes,
				Name: spec.PluginID,
			},
		},
		Memory: &extism.ManifestMemory{
			MaxPages:    maxPages,
			MaxVarBytes: maxVarBytes,
		},
	}

	rtCfg := wazero.NewRuntimeConfig().WithCloseOnContextDone(true)
	pluginCfg := extism.PluginConfig{
		RuntimeConfig: rtCfg,
		EnableWasi:    true,
	}

	compiled, err := extism.NewCompiledPlugin(ctx, extismManifest, pluginCfg, hostFuncs)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: compile wasm for %s: %w", spec.PluginID, err)
	}

	needOnHook := len(contents.Manifest.Hooks) > 0
	var providerContracts []string
	if contents.Manifest.Providers != nil {
		providerContracts = contents.Manifest.Providers.CallableContracts()
	}
	if needOnHook || len(providerContracts) > 0 {
		probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
		probeInst, probeErr := compiled.Instance(probeCtx, extism.PluginInstanceConfig{})
		probeCancel()
		if probeErr != nil {
			_ = compiled.Close(context.Background())
			return nil, fmt.Errorf("pluginhost: instantiate %s for export probe: %w", spec.PluginID, probeErr)
		}
		var missing []contracts.FailedContract
		for _, contract := range providerContracts {
			export := contracts.ProviderExport(contract)
			if export == "" || !probeInst.FunctionExists(export) {
				missing = append(missing, contracts.FailedContract{
					Kind:     "provider_export",
					ID:       contract,
					Required: export,
					Actual:   "missing",
				})
			}
		}
		if needOnHook && !probeInst.FunctionExists("on_hook") {
			missing = append(missing, contracts.FailedContract{
				Kind: "hook_export", ID: "on_hook", Required: "exported", Actual: "missing",
			})
		}
		_ = probeInst.Close(context.Background())
		if len(missing) > 0 {
			_ = compiled.Close(context.Background())
			return nil, &IncompatibleLoadError{
				PluginID: spec.PluginID,
				Report: contracts.CompatibilityReport{
					Compatible:      false,
					CheckedCoreVer:  coreVer,
					CheckedAt:       time.Now().UTC(),
					FailedContracts: missing,
				},
			}
		}
	}

	if logger == nil {
		logger = slog.Default()
	}

	return &PluginRuntime{
		spec:           spec,
		manifest:       contents.Manifest,
		staticFiles:    contents.StaticFiles,
		uiFiles:        contents.UIFiles,
		compiled:       compiled,
		callTimeout:    callTimeout,
		tickTimeout:    tickTimeout,
		maxInstances:   maxInst,
		inflight:       inflight,
		sem:            make(chan struct{}, maxInst),
		pool:           make(chan *extism.Plugin, maxInst),
		status:         StatusRunning,
		onStatusChange: onStatus,
		logger:         logger,
	}, nil
}

// Close shuts down the instance pool and frees compiled WASM resources.
func (r *PluginRuntime) Close(ctx context.Context) error {
	r.poolMu.Lock()
	if !r.closed.CompareAndSwap(false, true) {
		r.poolMu.Unlock()
		return nil
	}
	close(r.pool)
	r.poolMu.Unlock()

	for inst := range r.pool {
		_ = inst.Close(ctx)
	}
	return r.compiled.Close(ctx)
}

// Status returns the current runtime status snapshot.
func (r *PluginRuntime) Status() PluginStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return PluginStatus{
		PluginID:            r.spec.PluginID,
		Version:             r.spec.Version,
		Digest:              r.spec.Digest,
		Status:              r.status,
		LastError:           r.lastError,
		ConsecutiveFailures: r.consecutiveFailures,
	}
}

// GetUIFile looks up a static UI asset from the plugin's ui/ bundle,
// defaulting empty or directory paths to index.html and rejecting traversal.
func (r *PluginRuntime) GetUIFile(rel string) (StaticFile, bool) {
	if r == nil || len(r.uiFiles) == 0 {
		return StaticFile{}, false
	}
	if strings.ContainsRune(rel, '\\') || strings.ContainsRune(rel, '\x00') {
		return StaticFile{}, false
	}
	trimmed := strings.TrimLeft(rel, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return StaticFile{}, false
		}
	}
	cleaned := path.Clean("/" + trimmed)
	cleaned = strings.TrimPrefix(cleaned, "/")
	cleaned = strings.TrimPrefix(cleaned, "ui/")
	if cleaned == "ui" || cleaned == "" || cleaned == "." {
		cleaned = "index.html"
	}
	if f, ok := r.uiFiles[cleaned]; ok {
		return f, true
	}
	if f, ok := r.uiFiles[path.Join(cleaned, "index.html")]; ok {
		return f, true
	}
	if !strings.Contains(path.Base(cleaned), ".") {
		if f, ok := r.uiFiles["index.html"]; ok {
			return f, true
		}
	}
	return StaticFile{}, false
}

// Call invokes an exported WASM function with the given input and timeout.
// Instances that trap, panic, or time out are immediately discarded.
func (r *PluginRuntime) Call(ctx context.Context, fnName string, input []byte, timeout time.Duration) ([]byte, error) {
	if r.closed.Load() {
		return nil, ErrPoolClosed
	}

	scope := failureScopeFrom(ctx)
	skipBackoff := withoutBackoff(ctx)

	r.mu.Lock()
	now := r.clock()
	if !skipBackoff && !r.backoffUntil.IsZero() && now.Before(r.backoffUntil) {
		lastErr := r.lastError
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrPluginDegraded, lastErr)
	}
	if scope != "" && !skipBackoff {
		if h := r.scopes[scope]; h != nil && now.Before(h.backoffUntil) {
			lastErr := h.lastError
			r.mu.Unlock()
			return nil, fmt.Errorf("%w: %s: %s", ErrPluginDegraded, scope, lastErr)
		}
	}
	r.mu.Unlock()

	if timeout <= 0 {
		timeout = r.callTimeout
	}
	if timeout > maxCallTimeout {
		timeout = maxCallTimeout
	}

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	select {
	case r.sem <- struct{}{}:
	case <-callCtx.Done():
		return nil, callCtx.Err()
	}
	defer func() { <-r.sem }()

	inst, err := r.acquireInstance(callCtx)
	if err != nil {
		// A module that cannot even be instantiated is a plugin-level problem,
		// independent of any single hook's input, unless the caller's own
		// budget ran out or the runtime was closed.
		if ctx.Err() == nil && !r.closed.Load() && !errors.Is(err, ErrPoolClosed) {
			r.recordFailure("", err)
		}
		return nil, err
	}

	// Ensure per-call context timeout drives cancellation via wazero WithCloseOnContextDone.
	inst.Timeout = 0

	// Sentinel errors returned by the pluginhost runtime.
	var (
		out     []byte
		callErr error
	)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				callErr = fmt.Errorf("wasm panic in %s: %v", fnName, rec)
			}
		}()
		if !inst.FunctionExists(fnName) {
			callErr = fmt.Errorf("%w: %s", ErrFunctionNotExport, fnName)
			return
		}
		_, out, callErr = inst.CallWithContext(callCtx, fnName, input)
	}()

	if callErr == nil && len(out) > maxCallOutputBytes {
		callErr = fmt.Errorf("wasm output exceeds max %d bytes", maxCallOutputBytes)
		out = nil
	}

	if callErr != nil || callCtx.Err() != nil {
		// Never return a tainted/timed-out/trapped instance to the pool.
		_ = inst.Close(context.Background())
		if r.closed.Load() {
			return nil, ErrPoolClosed
		}
		// The caller's context ended (canceled client, or the hook pipeline's
		// shared budget was exhausted by an earlier slow plugin). That says
		// nothing about this plugin's health, so it must not be charged to it.
		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		if callErr == nil {
			callErr = callCtx.Err()
		}
		if !errors.Is(callErr, ErrFunctionNotExport) {
			r.recordFailure(scope, callErr)
		}
		return nil, callErr
	}

	r.recordSuccess(scope)
	r.releaseInstance(inst)
	return out, nil
}

// CallLifecycle invokes an optional lifecycle export (on_activate, on_deactivate, on_uninstall).
// If the WASM module does not export exportName, CallLifecycle returns nil (no-op).
func (r *PluginRuntime) CallLifecycle(ctx context.Context, exportName string, req plugingo.LifecycleEventRequest) error {
	switch exportName {
	case "on_activate", "on_deactivate", "on_uninstall":
	default:
		return fmt.Errorf("pluginhost: unsupported lifecycle export %q", exportName)
	}
	if req.Event == "" {
		req.Event = exportName
	}
	if req.Timestamp == 0 {
		req.Timestamp = time.Now().Unix()
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	out, err := r.Call(ctx, exportName, raw, r.callTimeout)
	if err != nil {
		if errors.Is(err, ErrFunctionNotExport) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(string(out)) == "" {
		return nil
	}
	var resp plugingo.LifecycleEventResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return fmt.Errorf("pluginhost: decode %s response: %w", exportName, err)
	}
	if !resp.OK {
		return fmt.Errorf("pluginhost: %s rejected: %s", exportName, resp.Error)
	}
	return nil
}

func (r *PluginRuntime) acquireInstance(ctx context.Context) (*extism.Plugin, error) {
	if r.closed.Load() {
		return nil, ErrPoolClosed
	}
	select {
	case inst, ok := <-r.pool:
		if ok && inst != nil {
			return inst, nil
		}
	default:
	}
	inst, err := r.compiled.Instance(ctx, extism.PluginInstanceConfig{})
	if err != nil {
		return nil, fmt.Errorf("pluginhost: instantiate %s: %w", r.spec.PluginID, err)
	}
	return inst, nil
}

func (r *PluginRuntime) releaseInstance(inst *extism.Plugin) {
	if inst == nil {
		return
	}
	r.poolMu.Lock()
	if r.closed.Load() {
		r.poolMu.Unlock()
		_ = inst.Close(context.Background())
		return
	}
	select {
	case r.pool <- inst:
		r.poolMu.Unlock()
	default:
		r.poolMu.Unlock()
		_ = inst.Close(context.Background())
	}
}

func failureBackoff(consecutive int) time.Duration {
	shift := min(max(consecutive-1, 0), 6)
	return min(time.Second<<shift, 60*time.Second)
}

// failingScopesLocked counts scopes that are persistently failing. Callers must hold r.mu.
func (r *PluginRuntime) failingScopesLocked() int {
	n := 0
	for _, h := range r.scopes {
		if h.consecutiveFailures >= scopeFailureThreshold {
			n++
		}
	}
	return n
}

// escalateLocked applies plugin-level degrade / crash-loop accounting for one
// failure. degradeNow says whether a Running plugin should become Degraded.
// Callers must hold r.mu.
func (r *PluginRuntime) escalateLocked(now time.Time, degradeNow bool) {
	if r.status == StatusDegraded {
		if r.degradedAt.IsZero() || now.Sub(r.degradedAt) > crashLoopWindow {
			r.degradedAt = now
			r.degradedFailures = 1
		} else {
			r.degradedFailures++
		}
		if r.degradedFailures >= crashLoopDisableThreshold {
			r.status = StatusDisabledCrashLoop
		}
	} else if degradeNow && r.status != StatusDisabledCrashLoop {
		r.status = StatusDegraded
		r.degradedAt = now
		r.degradedFailures = 0
	}
}

// recordFailure accounts one failed call. With an empty scope the failure is
// charged to the plugin as a whole (routes, ticks, events, instance-level
// crashes). With a scope (a hook stage) only that scope backs off; the plugin
// is only degraded / crash-loop disabled when several distinct scopes fail
// persistently, so one poison input cannot take every hook of a plugin down.
func (r *PluginRuntime) recordFailure(scope string, err error) {
	r.mu.Lock()
	now := r.clock()
	r.lastError = err.Error()
	prevStatus := r.status

	var (
		consecutive int
		backoff     time.Duration
	)
	if scope == "" {
		r.consecutiveFailures++
		consecutive = r.consecutiveFailures
		backoff = failureBackoff(consecutive)
		r.backoffUntil = now.Add(backoff)
		r.escalateLocked(now, r.consecutiveFailures >= defaultDegradeThreshold)
	} else {
		if r.scopes == nil {
			r.scopes = make(map[string]*scopeHealth)
		}
		h := r.scopes[scope]
		if h == nil {
			h = &scopeHealth{}
			r.scopes[scope] = h
		}
		h.consecutiveFailures++
		h.lastError = err.Error()
		consecutive = h.consecutiveFailures
		backoff = failureBackoff(consecutive)
		h.backoffUntil = now.Add(backoff)
		if multi := r.failingScopesLocked() >= multiScopeEscalation; multi || r.status == StatusDegraded {
			r.consecutiveFailures++
			r.backoffUntil = now.Add(failureBackoff(r.consecutiveFailures))
			r.escalateLocked(now, multi)
		}
	}
	newStatus := r.status
	cb := r.onStatusChange
	r.mu.Unlock()

	r.logger.Warn("plugin call failed",
		"plugin_id", r.spec.PluginID,
		"scope", scope,
		"consecutive_failures", consecutive,
		"backoff", backoff.String(),
		"error", err,
	)
	if cb != nil && prevStatus != newStatus {
		cb(r.spec.PluginID, newStatus, err.Error())
	}
}

func (r *PluginRuntime) recordSuccess(scope string) {
	r.mu.Lock()
	if scope != "" {
		delete(r.scopes, scope)
		if r.failingScopesLocked() >= multiScopeEscalation {
			// Other scopes are still failing persistently; the plugin as a
			// whole has not recovered yet.
			r.mu.Unlock()
			return
		}
	}
	if r.consecutiveFailures == 0 && r.status == StatusRunning {
		r.mu.Unlock()
		return
	}
	prevStatus := r.status
	r.consecutiveFailures = 0
	r.degradedAt = time.Time{}
	r.degradedFailures = 0
	r.lastError = ""
	r.backoffUntil = time.Time{}
	r.status = StatusRunning
	cb := r.onStatusChange
	r.mu.Unlock()

	if cb != nil && prevStatus != StatusRunning {
		cb(r.spec.PluginID, StatusRunning, "")
	}
}

// IsInBackoff reports whether the runtime is currently in crash-loop backoff or disabled.
func (r *PluginRuntime) IsInBackoff() bool {
	if r == nil || r.closed.Load() {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == StatusDisabledCrashLoop || r.status == StatusDisabledIncompatible || r.status == StatusStopped {
		return true
	}
	return !r.backoffUntil.IsZero() && r.clock().Before(r.backoffUntil)
}

// MaxInstances returns the configured maximum concurrent WASM instances for this runtime.
func (r *PluginRuntime) MaxInstances() int {
	if r == nil {
		return defaultMaxInstances
	}
	if n := cap(r.sem); n > 0 {
		return n
	}
	return defaultMaxInstances
}

// HostManager manages all active PluginRuntime instances in urmail-plugin-host.
type HostManager struct {
	mu                  sync.RWMutex
	plugins             map[string]*PluginRuntime
	logger              *slog.Logger
	onStatusChange      StatusChangeCallback
	safeModeChecker     SafeModeChecker
	recoveryModeChecker RecoveryModeChecker
	hookInvoker         HookInvoker
	// callContextSecret 是 host_call 转发时签名调用上下文用的密钥（URMAIL_PLUGIN_HOST_CONTROL_SECRET）。
	callContextSecret []byte

	safeModeReporter SafeModeReporter
	// safeModeStatusDriven is true when the control plane itself activates
	// safe mode while processing a disabled_crashloop status report.
	safeModeStatusDriven bool
	hookGuardV           *hookGuard
	safeModeWG           sync.WaitGroup
}

// NewHostManager creates a new HostManager.
func NewHostManager(logger *slog.Logger, onStatus StatusChangeCallback) *HostManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &HostManager{
		plugins:        make(map[string]*PluginRuntime),
		logger:         logger,
		onStatusChange: onStatus,
	}
}

// LoadOrUpdate compiles and loads a plugin or hot-reloads it if version/digest/config changed.
func (m *HostManager) LoadOrUpdate(ctx context.Context, spec PluginSpec) error {
	if !spec.Enabled {
		m.Unload(ctx, spec.PluginID)
		return nil
	}

	m.mu.RLock()
	existing := m.plugins[spec.PluginID]
	m.mu.RUnlock()

	if existing != nil &&
		existing.spec.Version == spec.Version &&
		existing.spec.Digest == spec.Digest &&
		existing.spec.ConfigDigest == spec.ConfigDigest &&
		existing.spec.DomainScope == spec.DomainScope &&
		slicesEqual(existing.spec.AllowedDomains, spec.AllowedDomains) &&
		approvedHooksEqual(existing.spec.ApprovedHooks, spec.ApprovedHooks) &&
		approvedHooksEqual(existing.spec.ApprovedBackendHooks, spec.ApprovedBackendHooks) &&
		slicesEqual(existing.spec.ApprovedHosts, spec.ApprovedHosts) &&
		slicesEqual(existing.spec.ApprovedHostCapabilities, spec.ApprovedHostCapabilities) &&
		existing.spec.OAuthClientID == spec.OAuthClientID &&
		existing.spec.OAuthClientSecret == spec.OAuthClientSecret {
		return nil
	}

	prevVersion := ""
	if existing != nil {
		prevVersion = existing.spec.Version
	}

	if len(spec.CallContextSecret) == 0 {
		spec.CallContextSecret = m.callContextSecret
	}
	rt, err := NewPluginRuntime(ctx, spec, m.logger, m.runtimeStatusCallback)
	if err != nil {
		return err
	}

	if prevVersion != "" && prevVersion != spec.Version {
		upgReqBytes, marshalErr := json.Marshal(plugingo.UpgradeRequest{
			FromVersion: prevVersion,
			ToVersion:   spec.Version,
		})
		if marshalErr != nil {
			_ = rt.Close(ctx)
			return marshalErr
		}
		out, upgErr := rt.Call(ctx, "on_upgrade", upgReqBytes, rt.callTimeout)
		if upgErr != nil {
			m.logger.Warn("on_upgrade skipped or failed",
				"plugin_id", spec.PluginID,
				"from_version", prevVersion,
				"to_version", spec.Version,
				"error", upgErr,
			)
		} else {
			var upgResp plugingo.UpgradeResponse
			if decErr := json.Unmarshal(out, &upgResp); decErr != nil {
				m.logger.Warn("on_upgrade response decode failed",
					"plugin_id", spec.PluginID,
					"from_version", prevVersion,
					"to_version", spec.Version,
					"error", decErr,
				)
			} else if !upgResp.OK {
				_ = rt.Close(ctx)
				return fmt.Errorf("pluginhost: on_upgrade %s (%s -> %s) rejected: %s", spec.PluginID, prevVersion, spec.Version, upgResp.Error)
			}
		}
	}

	if len(spec.ConfigJSON) > 0 {
		// Best-effort notify plugin of initial/updated config if it exports on_config_changed.
		if _, cfgErr := rt.Call(ctx, "on_config_changed", spec.ConfigJSON, rt.callTimeout); cfgErr != nil &&
			!errors.Is(cfgErr, ErrFunctionNotExport) {
			m.logger.Warn("on_config_changed failed", "plugin_id", spec.PluginID, "error", cfgErr)
		}
	}

	m.mu.Lock()
	old := m.plugins[spec.PluginID]
	m.plugins[spec.PluginID] = rt
	m.mu.Unlock()

	if old != nil {
		_ = old.Close(ctx)
	}
	// A reloaded plugin starts with a clean reject-rate breaker slate.
	m.guard().forgetPlugin(spec.PluginID)
	if existing == nil {
		actCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if actErr := rt.CallLifecycle(actCtx, "on_activate", plugingo.LifecycleEventRequest{
			Event:     "on_activate",
			Timestamp: time.Now().Unix(),
		}); actErr != nil {
			m.logger.Warn("on_activate failed", "plugin_id", spec.PluginID, "error", actErr)
		}
		cancel()
	}
	if m.onStatusChange != nil {
		m.onStatusChange(spec.PluginID, StatusRunning, "")
	}
	m.logger.Info("plugin loaded", "plugin_id", spec.PluginID, "version", spec.Version)
	return nil
}

// Unload removes a plugin and closes its WASM runtime and pool.
func (m *HostManager) Unload(ctx context.Context, pluginID string) {
	m.mu.Lock()
	old, ok := m.plugins[pluginID]
	if ok {
		delete(m.plugins, pluginID)
	}
	m.mu.Unlock()

	if ok && old != nil {
		deactBase := ctx
		if deactBase == nil || deactBase.Err() != nil {
			deactBase = context.Background()
		}
		deactCtx, cancel := context.WithTimeout(deactBase, 2*time.Second)
		if deactErr := old.CallLifecycle(deactCtx, "on_deactivate", plugingo.LifecycleEventRequest{
			Event:     "on_deactivate",
			Timestamp: time.Now().Unix(),
		}); deactErr != nil {
			m.logger.Warn("on_deactivate failed", "plugin_id", pluginID, "error", deactErr)
		}
		cancel()
		_ = old.Close(ctx)
		if m.onStatusChange != nil {
			m.onStatusChange(pluginID, StatusStopped, "")
		}
		m.logger.Info("plugin unloaded", "plugin_id", pluginID)
	}
}

// Get returns the PluginRuntime for pluginID, if loaded.
func (m *HostManager) Get(pluginID string) (*PluginRuntime, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt, ok := m.plugins[pluginID]
	return rt, ok
}

// ListIDs returns all currently loaded plugin IDs sorted deterministically.
func (m *HostManager) ListIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.plugins))
	for id := range m.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ListStatus returns the status of all loaded plugins.
func (m *HostManager) ListStatus() []PluginStatus {
	m.mu.RLock()
	rts := make([]*PluginRuntime, 0, len(m.plugins))
	for _, rt := range m.plugins {
		rts = append(rts, rt)
	}
	m.mu.RUnlock()

	out := make([]PluginStatus, 0, len(rts))
	for _, rt := range rts {
		out = append(out, rt.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PluginID < out[j].PluginID })
	return out
}

// Close closes all loaded plugin runtimes.
func (m *HostManager) Close(ctx context.Context) {
	m.mu.Lock()
	all := make([]*PluginRuntime, 0, len(m.plugins))
	for k, rt := range m.plugins {
		all = append(all, rt)
		delete(m.plugins, k)
	}
	m.mu.Unlock()

	for _, rt := range all {
		_ = rt.Close(ctx)
	}
}

// CallHTTP invokes handle_http on the specified plugin.
func (m *HostManager) CallHTTP(ctx context.Context, pluginID string, req plugingo.HTTPRequest) (plugingo.HTTPResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.HTTPResponse{}, ErrPluginNotFound
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.HTTPResponse{}, err
	}
	out, err := rt.Call(ctx, "handle_http", raw, rt.callTimeout)
	if err != nil {
		return plugingo.HTTPResponse{}, err
	}
	var resp plugingo.HTTPResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.HTTPResponse{}, fmt.Errorf("pluginhost: decode handle_http response: %w", err)
	}
	return resp, nil
}

// CallEvent invokes on_event on the specified plugin.
func (m *HostManager) CallEvent(ctx context.Context, pluginID string, env plugingo.EventEnvelope) (plugingo.EventResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.EventResponse{}, ErrPluginNotFound
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return plugingo.EventResponse{}, err
	}
	out, err := rt.Call(ctx, "on_event", raw, rt.callTimeout)
	if err != nil {
		return plugingo.EventResponse{}, err
	}
	var resp plugingo.EventResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.EventResponse{}, fmt.Errorf("pluginhost: decode on_event response: %w", err)
	}
	return resp, nil
}

// CallTick invokes on_tick on the specified plugin using tickTimeout.
func (m *HostManager) CallTick(ctx context.Context, pluginID string, req plugingo.TickRequest) (plugingo.TickResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.TickResponse{}, ErrPluginNotFound
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.TickResponse{}, err
	}
	out, err := rt.Call(ctx, "on_tick", raw, rt.tickTimeout)
	if err != nil {
		return plugingo.TickResponse{}, err
	}
	var resp plugingo.TickResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.TickResponse{}, fmt.Errorf("pluginhost: decode on_tick response: %w", err)
	}
	return resp, nil
}

// CallAction invokes on_action on the specified plugin.
func (m *HostManager) CallAction(ctx context.Context, pluginID string, req plugingo.ActionRequest) (plugingo.ActionResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.ActionResponse{}, ErrPluginNotFound
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.ActionResponse{}, err
	}
	out, err := rt.Call(ctx, "on_action", raw, rt.callTimeout)
	if err != nil {
		return plugingo.ActionResponse{}, err
	}
	var resp plugingo.ActionResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.ActionResponse{}, fmt.Errorf("pluginhost: decode on_action response: %w", err)
	}
	return resp, nil
}

// CallLifecycle invokes an optional lifecycle export on the specified plugin.
func (m *HostManager) CallLifecycle(ctx context.Context, pluginID, exportName string, req plugingo.LifecycleEventRequest) error {
	rt, ok := m.Get(pluginID)
	if !ok {
		return ErrPluginNotFound
	}
	return rt.CallLifecycle(ctx, exportName, req)
}

// RouteMatch represents a matched plugin route.
type RouteMatch struct {
	PluginID string
	Route    RouteSpec
	Runtime  *PluginRuntime
}

// MatchRoute finds the longest route of pluginID whose plugin-relative path
// matches relPath. Routes live in the per-plugin "/_plugin/<id>" namespace, so
// plugins can never shadow each other or any core route.
func (m *HostManager) MatchRoute(pluginID, relPath string) (RouteMatch, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rt, ok := m.plugins[pluginID]
	if !ok || rt == nil {
		return RouteMatch{}, false
	}
	var (
		best    RouteMatch
		bestLen int
		found   bool
	)
	for _, route := range rt.manifest.Routes {
		prefix := route.RelPath()
		if prefix == "" {
			continue
		}
		if matchPathPrefix(relPath, prefix) && (!found || len(prefix) > bestLen) {
			bestLen = len(prefix)
			best = RouteMatch{PluginID: pluginID, Route: route, Runtime: rt}
			found = true
		}
	}
	return best, found
}

func matchPathPrefix(reqPath, prefix string) bool {
	if prefix == "/" {
		return true
	}
	trimmed := strings.TrimRight(prefix, "/")
	if reqPath == trimmed {
		return true
	}
	return strings.HasPrefix(reqPath, trimmed+"/")
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func approvedHooksEqual(a, b []ApprovedHookSpec) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
