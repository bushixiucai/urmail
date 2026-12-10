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
	crashLoopWindow           = 15 * time.Minute
	maxExtractTotalBytes      = 64 << 20 // 64 MiB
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
type RouteSpec struct {
	PathPrefix string `json:"path_prefix"`
	Kind       string `json:"kind"` // "http" | "static"
	Auth       string `json:"auth,omitempty"`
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

// BackendHookSpec declares a WordPress-style filter or action hook in manifest v4.
type BackendHookSpec struct {
	Hook             string `json:"hook"`
	Type             string `json:"type"` // "filter" | "action"
	Priority         int    `json:"priority,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// ManifestV2 is the subset of manifest.json v2/v3 needed by the WASM host.
type ManifestV2 struct {
	SchemaVersion    int                          `json:"schema_version,omitempty"`
	Kind             string                       `json:"kind,omitempty"`
	ID               string                       `json:"id"`
	Name             string                       `json:"name,omitempty"`
	Version          string                       `json:"version"`
	Publisher        string                       `json:"publisher,omitempty"`
	Description      string                       `json:"description,omitempty"`
	License          string                       `json:"license,omitempty"`
	MinHostVersion   string                       `json:"min_host_version,omitempty"`
	Compatibility    *contracts.PluginCompatInput `json:"compatibility,omitempty"`
	Wasm             WasmConfig                   `json:"wasm,omitempty"`
	Scopes           []string                     `json:"scopes,omitempty"`
	Delegated        []string                     `json:"delegated_scopes,omitempty"`
	HostCapabilities []string                     `json:"host_capabilities,omitempty"`
	Provides         []string                     `json:"provides,omitempty"`
	Hooks            []contracts.HookCompatSpec   `json:"hooks,omitempty"`
	BackendHooks     []BackendHookSpec            `json:"backend_hooks,omitempty"`
	UISlots          []struct {
		Slot string `json:"slot"`
	} `json:"ui_slots,omitempty"`
	Events       []string     `json:"events,omitempty"`
	Routes       []RouteSpec  `json:"routes,omitempty"`
	AllowedHosts []string     `json:"allowed_hosts,omitempty"`
	Ticks        []TickSpec   `json:"ticks,omitempty"`
	Actions      []ActionSpec `json:"actions,omitempty"`
}

var defaultV2HostCapabilities = []string{
	"core:api@1",
	"core:kv@1",
	"net:http@1",
}

// EffectiveHostCapabilities returns the host capabilities declared by the
// manifest, or the legacy v2 defaults when SchemaVersion < 3 and
// HostCapabilities is empty (never auto-granting net:imap_smtp@1).
func (m ManifestV2) EffectiveHostCapabilities() []string {
	if len(m.HostCapabilities) > 0 {
		return append([]string(nil), m.HostCapabilities...)
	}
	if m.SchemaVersion < 3 {
		return append([]string(nil), defaultV2HostCapabilities...)
	}
	return nil
}

// EffectiveCompatibility builds a contracts.PluginCompatInput from the manifest,
// supplying legacy v2 defaults when SchemaVersion < 3.
func (m ManifestV2) EffectiveCompatibility() contracts.PluginCompatInput {
	var in contracts.PluginCompatInput
	if m.Compatibility != nil {
		in = *m.Compatibility
	}
	if m.SchemaVersion < 3 {
		if in.HostABI == "" {
			in.HostABI = ">=" + contracts.CurrentPluginHostABI
		}
		if in.HostAPI == "" {
			in.HostAPI = ">=" + contracts.CurrentPluginHostAPI
		}
		if in.UrmailVersion == "" {
			if m.MinHostVersion != "" {
				in.UrmailVersion = ">=" + m.MinHostVersion
			} else {
				in.UrmailVersion = ">=1.0.0"
			}
		}
	}
	if len(in.Hooks) == 0 && len(m.Hooks) > 0 {
		in.Hooks = append([]contracts.HookCompatSpec(nil), m.Hooks...)
	}
	if len(in.Provides) == 0 && len(m.Provides) > 0 {
		in.Provides = append([]string(nil), m.Provides...)
	}
	if len(in.Events) == 0 && len(m.Events) > 0 {
		in.Events = append([]string(nil), m.Events...)
	}
	if len(in.HostCapabilities) == 0 {
		in.HostCapabilities = m.EffectiveHostCapabilities()
	}
	if len(in.UISlots) == 0 && len(m.UISlots) > 0 {
		slots := make([]string, 0, len(m.UISlots))
		for _, s := range m.UISlots {
			if s.Slot != "" {
				slots = append(slots, s.Slot)
			}
		}
		in.UISlots = slots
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
type ApprovedHookSpec struct {
	Stage            string `json:"stage"`
	Kind             string `json:"kind,omitempty"`
	Priority         int    `json:"priority"`
	TimeoutMS        int    `json:"timeout_ms"`
	FailPolicy       string `json:"fail_policy"`
	SecurityCritical bool   `json:"security_critical"`
	Enabled          bool   `json:"enabled"`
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
	ConfigJSON               []byte
	ConfigDigest             string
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
	onStatusChange      StatusChangeCallback
	logger              *slog.Logger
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
	compatReport := contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), contents.Manifest.EffectiveCompatibility())
	if !compatReport.Compatible {
		return nil, &IncompatibleLoadError{
			PluginID: spec.PluginID,
			Report:   compatReport,
		}
	}

	var approvedHostCaps []string
	if spec.ApprovedHostCapabilities != nil {
		approvedHostCaps = append([]string(nil), spec.ApprovedHostCapabilities...)
	} else if contents.Manifest.SchemaVersion < 3 && len(contents.Manifest.HostCapabilities) == 0 {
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

	env := &HostEnv{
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
	var needOnFilter, needOnHookAction bool
	for _, bh := range contents.Manifest.BackendHooks {
		switch bh.Type {
		case "action":
			needOnHookAction = true
		case "filter", "":
			needOnFilter = true
		}
	}
	if needOnHook || needOnFilter || needOnHookAction {
		probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
		probeInst, probeErr := compiled.Instance(probeCtx, extism.PluginInstanceConfig{})
		probeCancel()
		if probeErr != nil {
			_ = compiled.Close(context.Background())
			return nil, fmt.Errorf("pluginhost: instantiate %s for hook probe: %w", spec.PluginID, probeErr)
		}
		var missing []contracts.FailedContract
		for _, check := range []struct {
			needed bool
			export string
		}{
			{needOnHook, "on_hook"},
			{needOnFilter, "on_filter"},
			{needOnHookAction, "on_hook_action"},
		} {
			if check.needed && !probeInst.FunctionExists(check.export) {
				missing = append(missing, contracts.FailedContract{
					Kind:     "hook_export",
					ID:       check.export,
					Required: "exported",
					Actual:   "missing",
				})
			}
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

	r.mu.Lock()
	if !r.backoffUntil.IsZero() && time.Now().Before(r.backoffUntil) {
		lastErr := r.lastError
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrPluginDegraded, lastErr)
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
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		if callErr == nil {
			callErr = callCtx.Err()
		}
		if !errors.Is(callErr, ErrFunctionNotExport) {
			r.recordFailure(callErr)
		}
		return nil, callErr
	}

	r.recordSuccess()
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

func (r *PluginRuntime) recordFailure(err error) {
	r.mu.Lock()
	r.consecutiveFailures++
	r.lastError = err.Error()
	shift := min(r.consecutiveFailures-1, 6)
	backoff := min(time.Second<<shift, 60*time.Second)
	r.backoffUntil = time.Now().Add(backoff)

	now := time.Now()
	prevStatus := r.status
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
	} else if r.consecutiveFailures >= defaultDegradeThreshold && r.status != StatusDisabledCrashLoop {
		r.status = StatusDegraded
		r.degradedAt = now
		r.degradedFailures = 0
	}
	newStatus := r.status
	cb := r.onStatusChange
	r.mu.Unlock()

	r.logger.Warn("plugin call failed",
		"plugin_id", r.spec.PluginID,
		"consecutive_failures", r.consecutiveFailures,
		"backoff", backoff.String(),
		"error", err,
	)
	if cb != nil && prevStatus != newStatus {
		cb(r.spec.PluginID, newStatus, err.Error())
	}
}

func (r *PluginRuntime) recordSuccess() {
	r.mu.Lock()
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
	return !r.backoffUntil.IsZero() && time.Now().Before(r.backoffUntil)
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
	filterInvoker       FilterInvoker
	hookActionInvoker   HookActionInvoker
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

	rt, err := NewPluginRuntime(ctx, spec, m.logger, m.onStatusChange)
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

// MatchRoute finds the longest path_prefix route matching reqPath across all loaded plugins.
func (m *HostManager) MatchRoute(reqPath string) (RouteMatch, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Sentinel errors returned by the pluginhost runtime.
	var (
		best    RouteMatch
		bestLen int
		found   bool
	)
	for id, rt := range m.plugins {
		for _, route := range rt.manifest.Routes {
			prefix := route.PathPrefix
			if prefix == "" {
				continue
			}
			if matchPathPrefix(reqPath, prefix) && (!found || len(prefix) > bestLen || (len(prefix) == bestLen && id < best.PluginID)) {
				bestLen = len(prefix)
				best = RouteMatch{
					PluginID: id,
					Route:    route,
					Runtime:  rt,
				}
				found = true
			}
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
