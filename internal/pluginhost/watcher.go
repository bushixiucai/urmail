package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
)

const (
	pluginNotifyChannel      = "urmail_plugin_changed"
	defaultReconcileInterval = 30 * time.Second
)

// PluginSource abstracts loading enabled plugins and reporting status updates.
type PluginSource interface {
	ListEnabledPlugins(ctx context.Context) ([]PluginSpec, error)
}

// StatusReporter persists plugin runtime status transitions.
type StatusReporter interface {
	ReportStatus(ctx context.Context, pluginID, status, lastError string) error
}

// IncompatibleStatusReporter persists plugin incompatibility auto-disable transitions.
type IncompatibleStatusReporter interface {
	ReportIncompatible(ctx context.Context, pluginID string, report contracts.CompatibilityReport) error
}

// PluginChangeWatcher is an optional PluginSource extension that pushes
// hot-reload notifications (e.g. via SSE) without direct PostgreSQL access.
type PluginChangeWatcher interface {
	WatchChanges(ctx context.Context, notifyCh chan<- struct{})
}

// SecretDecryptor decrypts encrypted plugin config or OAuth client secrets.
type SecretDecryptor interface {
	Decrypt(ciphertext []byte) ([]byte, error)
}

// PGPluginSource reads enabled plugins and .urplug packages from PostgreSQL.
type PGPluginSource struct {
	Pool            *pgxpool.Pool
	GatewayURL      string
	ProxyURL        string
	Decryptor       SecretDecryptor
	DefaultEventSec []byte
	AllowHTTP       bool
	CoreVersion     string
	Logger          *slog.Logger
}

// ListEnabledPlugins queries enabled plugins joined with their active .urplug package.
func (s *PGPluginSource) ListEnabledPlugins(ctx context.Context) ([]PluginSpec, error) {
	if s == nil || s.Pool == nil {
		return nil, errors.New("pluginhost: nil pgx pool")
	}

	const q = `
		SELECT
			p.id,
			p.active_version,
			pkg.digest,
			pkg.package_bytes,
			COALESCE((p.manifest->>'schema_version')::int, 0),
			COALESCE(p.approved_hosts, '{}'),
			COALESCE(p.approved_host_capabilities, '{}'),
			COALESCE(p.domain_scope, 'all'),
			COALESCE((
				SELECT array_agg(d.fqdn ORDER BY d.fqdn)
				FROM integration.plugin_domain_scopes pds
				JOIN public.domains d ON d.id = pds.domain_id
				WHERE pds.plugin_id = p.id
			), '{}'),
			COALESCE((
				SELECT json_agg(json_build_object(
					'stage', h.stage,
					'priority', h.priority,
					'timeout_ms', h.timeout_ms,
					'fail_policy', h.fail_policy,
					'security_critical', h.security_critical,
					'approved', ` + hookapproval.ApprovedPredicate + `,
					'enabled', h.enabled,
					-- M4: attachment bytes only reach an attachment.scan@1 hook the administrator explicitly
					-- granted content access (and whose content scope is still approved).
					'attachment_content', (h.stage = 'attachment.scan@1'
						AND 'attachment:scan_content' = ANY(COALESCE(p.approved_scopes, '{}'))
						AND COALESCE((SELECT s.content_granted FROM integration.plugin_pipeline_settings s WHERE s.plugin_id = p.id), false))
				) ORDER BY h.priority ASC, h.stage ASC)
				FROM integration.plugin_hooks h
				WHERE h.plugin_id = p.id AND h.enabled = true
			), '[]'::json)::text,
			COALESCE(p.approved_backend_hooks, '[]'::jsonb)::text,
			COALESCE(p.oauth_client_id, ''),
			COALESCE(p.config_encrypted, '')::bytea
		FROM integration.plugins p
		JOIN integration.plugin_packages pkg
		  ON pkg.plugin_id = p.id AND pkg.version = p.active_version
		WHERE p.enabled = true
		  AND p.id NOT LIKE 'local.%'
	` // 声明式应用（local.*）没有 wasm 进程，不进入宿主管理；由核心直接执行。

	rows, err := s.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var specs []PluginSpec
	for rows.Next() {
		var (
			id                      string
			version                 string
			digest                  string
			pkgBytes                []byte
			schemaVersion           int
			approvedHosts           []string
			approvedHostCaps        []string
			domainScope             string
			allowedDomains          []string
			approvedHooksRaw        string
			approvedBackendHooksRaw string
			oauthClientID           string
			configEnc               []byte
		)
		if err := rows.Scan(
			&id,
			&version,
			&digest,
			&pkgBytes,
			&schemaVersion,
			&approvedHosts,
			&approvedHostCaps,
			&domainScope,
			&allowedDomains,
			&approvedHooksRaw,
			&approvedBackendHooksRaw,
			&oauthClientID,
			&configEnc,
		); err != nil {
			return nil, err
		}
		// An absent list means "nothing approved", never "everything declared".
		if approvedHostCaps == nil {
			approvedHostCaps = []string{}
		}

		var approvedHooks []ApprovedHookSpec
		if approvedHooksRaw != "" && approvedHooksRaw != "[]" {
			if unmErr := json.Unmarshal([]byte(approvedHooksRaw), &approvedHooks); unmErr != nil {
				if s.Logger != nil {
					s.Logger.Warn("failed to decode approved plugin hooks", "plugin_id", id, "error", unmErr)
				}
			}
		}

		var approvedBackendHooks []ApprovedHookSpec
		if approvedBackendHooksRaw != "" && approvedBackendHooksRaw != "[]" {
			var rawBackend []struct {
				Hook             string `json:"hook"`
				Type             string `json:"type"`
				Priority         int    `json:"priority"`
				TimeoutMS        int    `json:"timeout_ms"`
				FailPolicy       string `json:"fail_policy"`
				SecurityCritical bool   `json:"security_critical"`
			}
			if unmErr := json.Unmarshal([]byte(approvedBackendHooksRaw), &rawBackend); unmErr == nil {
				for _, bh := range rawBackend {
					kind := strings.TrimSpace(bh.Type)
					if kind == "" {
						kind = "filter"
					}
					approvedBackendHooks = append(approvedBackendHooks, ApprovedHookSpec{
						Stage:            bh.Hook,
						Kind:             kind,
						Priority:         bh.Priority,
						TimeoutMS:        bh.TimeoutMS,
						FailPolicy:       bh.FailPolicy,
						SecurityCritical: bh.SecurityCritical,
						Enabled:          true,
						// The column holds only administrator-approved backend hooks.
						Approved: true,
					})
				}
			}
		}

		var configJSON []byte
		if len(configEnc) > 0 && s.Decryptor != nil {
			dec, decErr := s.Decryptor.Decrypt(configEnc)
			if decErr != nil {
				if s.Logger != nil {
					s.Logger.Warn("failed to decrypt plugin config", "plugin_id", id, "error", decErr)
				}
			} else {
				configJSON = dec
			}
		}

		var tp TokenProvider
		if len(s.DefaultEventSec) > 0 {
			tp = &hmacPluginTokenProvider{pluginID: id, secret: s.DefaultEventSec}
		}

		cfgSum := sha256.Sum256(configJSON)
		specs = append(specs, PluginSpec{
			PluginID:                 id,
			Version:                  version,
			Digest:                   digest,
			Enabled:                  true,
			PackageBytes:             pkgBytes,
			ApprovedHosts:            approvedHosts,
			ApprovedHostCapabilities: approvedHostCaps,
			DomainScope:              domainScope,
			AllowedDomains:           allowedDomains,
			ApprovedHooks:            approvedHooks,
			ApprovedBackendHooks:     approvedBackendHooks,
			ExplicitAllowedOrigins:   extractExplicitAllowedOrigins(configJSON),
			OAuthClientID:            oauthClientID,
			TokenProvider:            tp,
			GatewayURL:               s.GatewayURL,
			ProxyURL:                 s.ProxyURL,
			AllowHTTP:                s.AllowHTTP,
			CoreVersion:              s.CoreVersion,
			EventSecret:              s.DefaultEventSec,
			ConfigJSON:               configJSON,
			ConfigDigest:             hex.EncodeToString(cfgSum[:]),
		})
	}
	return specs, rows.Err()
}

// IsRecoveryModeActive reports whether ops.recovery_mode_state is active.
func (s *PGPluginSource) IsRecoveryModeActive(ctx context.Context) (bool, string, error) {
	if s == nil || s.Pool == nil {
		return false, "", nil
	}
	var active bool
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE((SELECT active FROM ops.recovery_mode_state WHERE id = 1), false)`).Scan(&active)
	if active {
		return true, "recovery_mode", err
	}
	return false, "", err
}

type hmacPluginTokenProvider struct {
	pluginID string
	secret   []byte
}

func (p *hmacPluginTokenProvider) Token(_ context.Context) (string, error) {
	exp := strconv.FormatInt(time.Now().UTC().Add(5*time.Minute).Unix(), 10)
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(p.pluginID + "|" + exp))
	sig := hex.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("urp_host.%s.%s.%s", p.pluginID, exp, sig), nil
}

func extractExplicitAllowedOrigins(configJSON []byte) []string {
	if len(configJSON) == 0 {
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(configJSON, &cfg); err != nil || cfg == nil {
		return nil
	}
	allowPrivate, _ := cfg["allow_private_endpoint"].(bool)
	if !allowPrivate {
		allowPrivate, _ = cfg["allow_private_endpoints"].(bool)
	}
	if !allowPrivate {
		return nil
	}
	seen := make(map[string]struct{})
	addOrigin := func(raw string) {
		if origin, ok := normalizeOrigin(raw); ok {
			seen[origin] = struct{}{}
			return
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "imap://") || strings.HasPrefix(lower, "imaps://") ||
			strings.HasPrefix(lower, "smtp://") || strings.HasPrefix(lower, "smtps://") {
			seen[strings.TrimRight(lower, "/")] = struct{}{}
			return
		}
		if host, port, err := net.SplitHostPort(trimmed); err == nil && host != "" && port != "" {
			seen[net.JoinHostPort(strings.ToLower(strings.Trim(host, "[]")), port)] = struct{}{}
			return
		}
		if !strings.ContainsAny(trimmed, " /:@") {
			seen[strings.ToLower(strings.Trim(trimmed, "[]"))] = struct{}{}
		}
	}
	if ep, ok := cfg["endpoint"].(string); ok {
		addOrigin(ep)
	}
	for _, key := range []string{"allowed_private_endpoints", "approved_byok_endpoints"} {
		if arr, ok := cfg[key].([]any); ok {
			for _, item := range arr {
				if s, ok := item.(string); ok {
					addOrigin(s)
				}
			}
		}
	}
	if accts, ok := cfg["accounts"].([]any); ok {
		for _, item := range accts {
			switch v := item.(type) {
			case string:
				addOrigin(v)
			case map[string]any:
				for _, k := range []string{"endpoint", "url", "host"} {
					if s, ok := v[k].(string); ok {
						addOrigin(s)
					}
				}
				addHostWithPort(addOrigin, v, "imap_host", "imap_port")
				addHostWithPort(addOrigin, v, "smtp_host", "smtp_port")
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for origin := range seen {
		out = append(out, origin)
	}
	sort.Strings(out)
	return out
}

func addHostWithPort(add func(string), obj map[string]any, hostKey, portKey string) {
	host, _ := obj[hostKey].(string)
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	if portNum, ok := obj[portKey].(float64); ok && portNum > 0 && portNum <= 65535 {
		add(net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(portNum))))
		return
	}
	add(host)
}

func normalizeOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", false
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return fmt.Sprintf("%s://%s:%s", scheme, host, port), true
}

// IsStageInSafeMode reports whether stage currently has an unacknowledged safe-mode entry.
func (s *PGPluginSource) IsStageInSafeMode(ctx context.Context, stage string) (active bool, reason string, err error) {
	if s == nil || s.Pool == nil {
		return false, "", nil
	}
	var reasonRaw string
	err = s.Pool.QueryRow(ctx,
		`SELECT COALESCE(reason::text, '{}') FROM integration.hook_stage_safe_mode WHERE stage = $1 AND acked_at IS NULL`,
		stage,
	).Scan(&reasonRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, reasonRaw, nil
}

// ReportStatus updates integration.plugins.status and last_error in PostgreSQL.
func (s *PGPluginSource) ReportStatus(ctx context.Context, pluginID, status, lastError string) error {
	if s == nil || s.Pool == nil {
		return nil
	}
	_, err := s.Pool.Exec(ctx,
		`UPDATE integration.plugins SET status = $2, last_error = $3 WHERE id = $1`,
		pluginID, status, lastError,
	)
	return err
}

var _ SafeModeReporter = (*PGPluginSource)(nil)

// ReportHookStageSafeMode (re)activates integration.hook_stage_safe_mode for
// stage and raises a critical operational alert. It is used when a plugin that
// owns a security-critical fail-closed hook is disabled by crash-loop
// protection, mirroring what the incompatibility path does in the control plane.
func (s *PGPluginSource) ReportHookStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error {
	if s == nil || s.Pool == nil || strings.TrimSpace(stage) == "" {
		return nil
	}
	if len(reason) == 0 {
		reason = json.RawMessage(`{}`)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`INSERT INTO integration.hook_stage_safe_mode (stage, reason, entered_at, acked_by, acked_at)
		 VALUES ($1, $2, now(), NULL, NULL)
		 ON CONFLICT (stage) DO UPDATE
		 SET reason = EXCLUDED.reason,
		     entered_at = now(),
		     acked_by = NULL,
		     acked_at = NULL`,
		stage, []byte(reason),
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO public.operational_alerts (alert_key, kind, state)
		 VALUES ($1, 'critical', 'firing')
		 ON CONFLICT (alert_key) DO UPDATE
		 SET kind = EXCLUDED.kind,
		     state = 'firing',
		     first_seen_at = CASE WHEN public.operational_alerts.state = 'resolved' THEN now() ELSE public.operational_alerts.first_seen_at END,
		     last_seen_at = now(),
		     resolved_at = NULL`,
		"hook_stage_safe_mode:"+stage,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ReportIncompatible disables an incompatible plugin and persists its
// compatibility failure report in PostgreSQL.
func (s *PGPluginSource) ReportIncompatible(ctx context.Context, pluginID string, report contracts.CompatibilityReport) error {
	if s == nil || s.Pool == nil {
		return nil
	}
	reasonJSON, err := json.Marshal(report)
	if err != nil {
		return err
	}
	lastErr := (&IncompatibleLoadError{PluginID: pluginID, Report: report}).Error()
	_, err = s.Pool.Exec(ctx,
		`UPDATE integration.plugins SET enabled = false, status = 'disabled_incompatible', was_enabled_before_incompat = true, incompatible_reason = $2, last_error = $3 WHERE id = $1`,
		pluginID, string(reasonJSON), lastErr,
	)
	return err
}

// Watcher reconciles enabled plugins via PG LISTEN/NOTIFY and periodic fallback polling.
type Watcher struct {
	source            PluginSource
	pool              *pgxpool.Pool
	manager           *HostManager
	scheduler         *Scheduler
	reconcileInterval time.Duration
	logger            *slog.Logger

	reconcileMu sync.Mutex
}

// NewWatcher creates a Watcher. pool may be nil in tests using a custom PluginSource.
func NewWatcher(source PluginSource, pool *pgxpool.Pool, manager *HostManager, scheduler *Scheduler, interval time.Duration, logger *slog.Logger) *Watcher {
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	// Sources that can activate hook-stage safe mode (the PostgreSQL source)
	// let the manager notify the control plane when a plugin that protects an
	// SMTP/auth stage is disabled by crash-loop protection.
	if reporter, ok := source.(SafeModeReporter); ok && manager != nil {
		manager.SetSafeModeReporter(reporter)
	}
	// The gateway control plane (HTTPPluginSource) writes safe mode itself when
	// it receives the disabled_crashloop status report.
	if sd, ok := source.(StatusDrivenSafeMode); ok && manager != nil && sd.ControlPlaneActivatesSafeMode() {
		manager.SetSafeModeStatusDriven(true)
	}
	return &Watcher{
		source:            source,
		pool:              pool,
		manager:           manager,
		scheduler:         scheduler,
		reconcileInterval: interval,
		logger:            logger,
	}
}

// Reconcile fetches enabled plugins from source and updates HostManager and Scheduler.
func (w *Watcher) Reconcile(ctx context.Context) error {
	if w.source == nil {
		return nil
	}
	w.reconcileMu.Lock()
	defer w.reconcileMu.Unlock()

	specs, err := w.source.ListEnabledPlugins(ctx)
	if err != nil {
		return err
	}

	desired := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		if !spec.Enabled {
			continue
		}
		desired[spec.PluginID] = struct{}{}
		loadCtx, loadCancel := context.WithTimeout(ctx, 10*time.Second)
		loadErr := w.manager.LoadOrUpdate(loadCtx, spec)
		loadCancel()
		if loadErr != nil {
			w.logger.Error("failed to load plugin", "plugin_id", spec.PluginID, "version", spec.Version, "error", loadErr)
			var incompatErr *IncompatibleLoadError
			if errors.As(loadErr, &incompatErr) {
				if incompatReporter, ok := w.source.(IncompatibleStatusReporter); ok {
					if repErr := incompatReporter.ReportIncompatible(ctx, spec.PluginID, incompatErr.Report); repErr != nil {
						w.logger.Warn("failed to report incompatible plugin status", "plugin_id", spec.PluginID, "error", repErr)
					}
				} else if reporter, ok := w.source.(StatusReporter); ok {
					if repErr := reporter.ReportStatus(ctx, spec.PluginID, StatusDisabledIncompatible, loadErr.Error()); repErr != nil {
						w.logger.Warn("failed to report incompatible plugin status", "plugin_id", spec.PluginID, "error", repErr)
					}
				}
				continue
			}
			if errors.Is(loadErr, ErrPluginIncompatible) {
				if reporter, ok := w.source.(StatusReporter); ok {
					if repErr := reporter.ReportStatus(ctx, spec.PluginID, StatusDisabledIncompatible, loadErr.Error()); repErr != nil {
						w.logger.Warn("failed to report incompatible plugin status", "plugin_id", spec.PluginID, "error", repErr)
					}
				}
				continue
			}
			if reporter, ok := w.source.(StatusReporter); ok {
				if repErr := reporter.ReportStatus(ctx, spec.PluginID, StatusDegraded, loadErr.Error()); repErr != nil {
					w.logger.Warn("failed to report degraded plugin status", "plugin_id", spec.PluginID, "error", repErr)
				}
			}
		}
	}

	for _, id := range w.manager.ListIDs() {
		if _, ok := desired[id]; !ok {
			if stages := w.manager.criticalFailClosedStages(id); len(stages) > 0 {
				// The host cannot tell an administrator disable from a publisher
				// revocation; the control plane that performed the disable owns
				// activating hook_stage_safe_mode for these stages.
				w.logger.Warn("plugin with security-critical fail-closed hooks left the enabled set",
					"plugin_id", id, "stages", strings.Join(stages, ","))
			}
			w.manager.Unload(ctx, id)
		}
	}

	if w.scheduler != nil {
		w.scheduler.Sync()
	}
	return nil
}

// Run performs an initial reconciliation and then watches for PG notifications and periodic ticks.
func (w *Watcher) Run(ctx context.Context) {
	if err := w.Reconcile(ctx); err != nil && ctx.Err() == nil {
		w.logger.Warn("initial plugin reconciliation failed", "error", err)
	}

	notifyCh := make(chan struct{}, 1)
	if cw, ok := w.source.(PluginChangeWatcher); ok {
		go cw.WatchChanges(ctx, notifyCh)
	} else if w.pool != nil {
		go w.listenLoop(ctx, notifyCh)
	}

	ticker := time.NewTicker(w.reconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-notifyCh:
			if err := w.Reconcile(ctx); err != nil && ctx.Err() == nil {
				w.logger.Warn("notify-triggered plugin reconciliation failed", "error", err)
			}
		case <-ticker.C:
			if err := w.Reconcile(ctx); err != nil && ctx.Err() == nil {
				w.logger.Warn("periodic plugin reconciliation failed", "error", err)
			}
		}
	}
}

func (w *Watcher) listenLoop(ctx context.Context, notifyCh chan<- struct{}) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := w.listenOnce(ctx, notifyCh)
		if ctx.Err() != nil {
			return
		}
		w.logger.Warn("pg LISTEN loop disconnected, retrying", "error", err, "backoff", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (w *Watcher) listenOnce(ctx context.Context, notifyCh chan<- struct{}) error {
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+pluginNotifyChannel); err != nil {
		return err
	}

	// Trigger a reconcile after (re)subscribing so no events during reconnect are missed.
	select {
	case notifyCh <- struct{}{}:
	default:
	}

	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			return err
		}
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	}
}
