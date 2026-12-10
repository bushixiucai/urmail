package pluginhost

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const (
	defaultHTTPControlTimeout = 15 * time.Second
	maxPackageDownloadBytes   = 64 << 20 // 64 MiB
)

type cachedPluginPackage struct {
	version string
	digest  string
	bytes   []byte
}

type hostControlPluginsPayload struct {
	Plugins            []hostControlPluginItem `json:"plugins"`
	SafeModeStages     map[string]string       `json:"safe_mode_stages,omitempty"`
	RecoveryModeActive bool                    `json:"recovery_mode_active"`
}

type hostControlPluginItem struct {
	ID                       string             `json:"id"`
	ActiveVersion            string             `json:"active_version"`
	Digest                   string             `json:"digest"`
	SchemaVersion            int                `json:"schema_version"`
	ApprovedHosts            []string           `json:"approved_hosts"`
	ApprovedHostCapabilities []string           `json:"approved_host_capabilities"`
	DomainScope              string             `json:"domain_scope"`
	AllowedDomains           []string           `json:"allowed_domains"`
	ApprovedHooks            []ApprovedHookSpec `json:"approved_hooks"`
	ApprovedBackendHooks     []ApprovedHookSpec `json:"approved_backend_hooks,omitempty"`
	OAuthClientID            string             `json:"oauth_client_id"`
	OAuthClientSecret        string             `json:"oauth_client_secret,omitempty"`
	ConfigJSON               json.RawMessage    `json:"config_json,omitempty"`
	EventSecret              string             `json:"event_secret,omitempty"`
}

// HTTPPluginSource loads enabled plugins, .urplug binaries, safe-mode state, and
// SSE change notifications from urmaild's /api/plugin/v1/_host/* control plane.
type HTTPPluginSource struct {
	GatewayURL      string
	InternalSecret  string
	ProxyURL        string
	AllowHTTP       bool
	CoreVersion     string
	DefaultEventSec []byte
	HTTPClient      *http.Client
	Logger          *slog.Logger

	cacheMu sync.Mutex
	cache   map[string]cachedPluginPackage

	safeModeMu     sync.RWMutex
	safeModeStages map[string]string
	recoveryMode   atomic.Bool

	transportMu      sync.Mutex
	gatewayTransport *http.Transport
}

var (
	_ PluginSource               = (*HTTPPluginSource)(nil)
	_ StatusReporter             = (*HTTPPluginSource)(nil)
	_ IncompatibleStatusReporter = (*HTTPPluginSource)(nil)
	_ SafeModeChecker            = (*HTTPPluginSource)(nil)
	_ RecoveryModeChecker        = (*HTTPPluginSource)(nil)
	_ PluginChangeWatcher        = (*HTTPPluginSource)(nil)
	_ StatusDrivenSafeMode       = (*HTTPPluginSource)(nil)
)

// ControlPlaneActivatesSafeMode reports that the gateway control plane writes
// integration.hook_stage_safe_mode itself when ReportStatus delivers
// disabled_crashloop, so no separate safe-mode call is needed.
func (s *HTTPPluginSource) ControlPlaneActivatesSafeMode() bool { return true }

func (s *HTTPPluginSource) baseHTTPURL() (string, error) {
	raw := strings.TrimSpace(s.GatewayURL)
	if raw == "" {
		return "", errors.New("pluginhost: empty gateway url")
	}
	if strings.HasPrefix(raw, "unix://") {
		return "http://unix", nil
	}
	return strings.TrimRight(raw, "/"), nil
}

func (s *HTTPPluginSource) client(timeout time.Duration) *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	if strings.HasPrefix(s.GatewayURL, "unix://") {
		s.transportMu.Lock()
		tr := s.gatewayTransport
		if tr == nil {
			sockPath := strings.TrimPrefix(s.GatewayURL, "unix://")
			tr = &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				},
				MaxIdleConns:    16,
				IdleConnTimeout: 60 * time.Second,
			}
			s.gatewayTransport = tr
		}
		s.transportMu.Unlock()
		return &http.Client{
			Timeout:   timeout,
			Transport: tr,
		}
	}
	return newGatewayHTTPClient(s.GatewayURL, timeout)
}

func (s *HTTPPluginSource) doRequest(ctx context.Context, method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	base, err := s.baseHTTPURL()
	if err != nil {
		return nil, err
	}
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
	if err != nil {
		return nil, err
	}
	if sec := strings.TrimSpace(s.InternalSecret); sec != "" {
		req.Header.Set("X-Urmail-Internal-Secret", sec)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.client(timeout).Do(req)
}

// ListEnabledPlugins fetches enabled plugin metadata from /api/plugin/v1/_host/plugins
// and downloads .urplug bytes only when (version, digest) is not cached.
func (s *HTTPPluginSource) ListEnabledPlugins(ctx context.Context) ([]PluginSpec, error) {
	if s == nil {
		return nil, errors.New("pluginhost: nil http plugin source")
	}
	resp, err := s.doRequest(ctx, http.MethodGet, "/api/plugin/v1/_host/plugins", nil, defaultHTTPControlTimeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("pluginhost: list plugins returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var payload hostControlPluginsPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("pluginhost: decode list plugins response: %w", err)
	}

	s.safeModeMu.Lock()
	s.safeModeStages = make(map[string]string, len(payload.SafeModeStages))
	for k, v := range payload.SafeModeStages {
		s.safeModeStages[k] = v
	}
	s.safeModeMu.Unlock()
	s.recoveryMode.Store(payload.RecoveryModeActive)

	activeIDs := make(map[string]struct{}, len(payload.Plugins))
	specs := make([]PluginSpec, 0, len(payload.Plugins))
	for _, item := range payload.Plugins {
		activeIDs[item.ID] = struct{}{}
		pkgBytes, err := s.getOrFetchPackage(ctx, item.ID, item.ActiveVersion, item.Digest)
		if err != nil {
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch plugin package", "plugin_id", item.ID, "version", item.ActiveVersion, "error", err)
			}
			continue
		}

		// An absent list means "nothing approved", never "everything declared".
		approvedHostCaps := item.ApprovedHostCapabilities
		if approvedHostCaps == nil {
			approvedHostCaps = []string{}
		}

		eventSec := []byte(item.EventSecret)
		if len(eventSec) == 0 {
			eventSec = s.DefaultEventSec
		}

		var tp TokenProvider
		if (item.OAuthClientID == "" || item.OAuthClientSecret == "") && len(eventSec) > 0 {
			tp = &hmacPluginTokenProvider{pluginID: item.ID, secret: eventSec}
		}

		cfgJSON := []byte(item.ConfigJSON)
		cfgSum := sha256.Sum256(cfgJSON)

		var gwClient *http.Client
		if strings.HasPrefix(strings.TrimSpace(s.GatewayURL), "unix://") {
			gwClient = s.client(defaultGatewayTimeout)
		}

		specs = append(specs, PluginSpec{
			PluginID:                 item.ID,
			Version:                  item.ActiveVersion,
			Digest:                   item.Digest,
			Enabled:                  true,
			PackageBytes:             pkgBytes,
			ApprovedHosts:            item.ApprovedHosts,
			ApprovedHostCapabilities: approvedHostCaps,
			DomainScope:              item.DomainScope,
			AllowedDomains:           item.AllowedDomains,
			ApprovedHooks:            item.ApprovedHooks,
			ApprovedBackendHooks:     item.ApprovedBackendHooks,
			ExplicitAllowedOrigins:   extractExplicitAllowedOrigins(cfgJSON),
			OAuthClientID:            item.OAuthClientID,
			OAuthClientSecret:        item.OAuthClientSecret,
			TokenProvider:            tp,
			GatewayURL:               s.GatewayURL,
			GatewayClient:            gwClient,
			ProxyURL:                 s.ProxyURL,
			AllowHTTP:                s.AllowHTTP,
			CoreVersion:              s.CoreVersion,
			EventSecret:              eventSec,
			ConfigJSON:               cfgJSON,
			ConfigDigest:             hex.EncodeToString(cfgSum[:]),
		})
	}

	s.cacheMu.Lock()
	for id := range s.cache {
		if _, ok := activeIDs[id]; !ok {
			delete(s.cache, id)
		}
	}
	s.cacheMu.Unlock()

	return specs, nil
}

func (s *HTTPPluginSource) getOrFetchPackage(ctx context.Context, pluginID, version, digest string) ([]byte, error) {
	s.cacheMu.Lock()
	if s.cache != nil {
		if cached, ok := s.cache[pluginID]; ok && cached.version == version && cached.digest == digest && len(cached.bytes) > 0 {
			s.cacheMu.Unlock()
			return cached.bytes, nil
		}
	}
	s.cacheMu.Unlock()

	pkgPath := fmt.Sprintf("/api/plugin/v1/_host/plugins/%s/package/%s", url.PathEscape(pluginID), url.PathEscape(version))
	resp, err := s.doRequest(ctx, http.MethodGet, pkgPath, nil, defaultHTTPControlTimeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("pluginhost: fetch package returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	pkgBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxPackageDownloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(pkgBytes) > maxPackageDownloadBytes {
		return nil, errors.New("pluginhost: package exceeds maximum download size")
	}
	// Never trust the control plane's (version, digest) pair or the cache key:
	// recompute the canonical tree digest from the downloaded bytes and refuse
	// to load anything that does not match what was announced.
	if err := verifyPackageDigest(pkgBytes, digest); err != nil {
		return nil, fmt.Errorf("pluginhost: package %s@%s rejected: %w", pluginID, version, err)
	}

	s.cacheMu.Lock()
	if s.cache == nil {
		s.cache = make(map[string]cachedPluginPackage)
	}
	s.cache[pluginID] = cachedPluginPackage{
		version: version,
		digest:  digest,
		bytes:   pkgBytes,
	}
	s.cacheMu.Unlock()

	return pkgBytes, nil
}

// ReportStatus posts runtime status updates to /api/plugin/v1/_host/plugins/:id/status.
func (s *HTTPPluginSource) ReportStatus(ctx context.Context, pluginID, status, lastError string) error {
	if s == nil {
		return nil
	}
	body, err := json.Marshal(map[string]string{
		"status":     status,
		"last_error": lastError,
	})
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/plugin/v1/_host/plugins/%s/status", url.PathEscape(pluginID))
	resp, err := s.doRequest(ctx, http.MethodPost, path, body, defaultHTTPControlTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("pluginhost: report status returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// ReportIncompatible posts incompatibility reports to /api/plugin/v1/_host/plugins/:id/incompatible.
func (s *HTTPPluginSource) ReportIncompatible(ctx context.Context, pluginID string, report contracts.CompatibilityReport) error {
	if s == nil {
		return nil
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/plugin/v1/_host/plugins/%s/incompatible", url.PathEscape(pluginID))
	resp, err := s.doRequest(ctx, http.MethodPost, path, body, defaultHTTPControlTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("pluginhost: report incompatible returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// IsStageInSafeMode reports whether stage is currently in safe mode based on the
// latest control-plane snapshot.
func (s *HTTPPluginSource) IsStageInSafeMode(_ context.Context, stage string) (active bool, reason string, err error) {
	if s == nil {
		return false, "", nil
	}
	s.safeModeMu.RLock()
	defer s.safeModeMu.RUnlock()
	if s.safeModeStages == nil {
		return false, "", nil
	}
	r, ok := s.safeModeStages[stage]
	return ok, r, nil
}

// IsRecoveryModeActive reports whether host recovery mode (urmailctl safe-mode) is active.
func (s *HTTPPluginSource) IsRecoveryModeActive(_ context.Context) (bool, string, error) {
	if s == nil {
		return false, "", nil
	}
	if s.recoveryMode.Load() {
		return true, "recovery_mode", nil
	}
	return false, "", nil
}

// WatchChanges subscribes to /api/plugin/v1/_host/events SSE stream and signals notifyCh
// whenever a plugin_changed event arrives, reconnecting with exponential backoff.
func (s *HTTPPluginSource) WatchChanges(ctx context.Context, notifyCh chan<- struct{}) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.watchOnce(ctx, notifyCh)
		if ctx.Err() != nil {
			return
		}
		if s.Logger != nil {
			s.Logger.Warn("http plugin SSE stream disconnected, retrying", "error", err, "backoff", backoff.String())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (s *HTTPPluginSource) watchOnce(ctx context.Context, notifyCh chan<- struct{}) error {
	resp, err := s.doRequest(ctx, http.MethodGet, "/api/plugin/v1/_host/events", nil, 0)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("sse returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var eventName string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if eventName == "plugin_changed" {
				select {
				case notifyCh <- struct{}{}:
				default:
				}
			}
			eventName = ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errors.New("sse stream closed")
}

// canonicalPackageDigest recomputes the canonical tree digest of a .urplug
// archive: sha256 over every regular entry except "signature", sorted by name,
// each framed as name NUL len NUL data NUL. It mirrors the control plane's
// digest so the two sides can be compared without trusting either cache.
func canonicalPackageDigest(pkgBytes []byte) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(pkgBytes))
	if err != nil {
		return "", fmt.Errorf("open gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	entries := make(map[string][]byte)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
			return "", fmt.Errorf("invalid archive path %q", hdr.Name)
		}
		if _, dup := entries[clean]; dup {
			return "", fmt.Errorf("duplicate archive entry %q", clean)
		}
		if hdr.Size < 0 || total+hdr.Size > maxExtractTotalBytes {
			return "", errors.New("archive exceeds maximum extracted size")
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
		if err != nil {
			return "", fmt.Errorf("read entry %q: %w", clean, err)
		}
		if int64(len(data)) > hdr.Size {
			return "", fmt.Errorf("entry %q exceeded declared size", clean)
		}
		total += int64(len(data))
		entries[clean] = data
	}

	names := make([]string, 0, len(entries))
	for name := range entries {
		if name == "signature" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		data := entries[name]
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// verifyPackageDigest checks that pkgBytes hash to the announced digest. An
// empty announced digest is rejected: a package whose identity cannot be
// verified must not be loaded.
func verifyPackageDigest(pkgBytes []byte, announced string) error {
	want := strings.ToLower(strings.TrimSpace(announced))
	if want == "" {
		return errors.New("control plane announced no package digest")
	}
	if !strings.HasPrefix(want, "sha256:") {
		want = "sha256:" + want
	}
	got, err := canonicalPackageDigest(pkgBytes)
	if err != nil {
		return fmt.Errorf("compute package digest: %w", err)
	}
	if got != want {
		return fmt.Errorf("package digest mismatch: announced %s, computed %s", want, got)
	}
	return nil
}
