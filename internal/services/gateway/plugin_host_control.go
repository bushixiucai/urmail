package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	hostControlKeepaliveInterval = 25 * time.Second
	hostControlNotifyChannel     = "urmail_plugin_changed"
)

// HostControlApprovedHook mirrors the hook metadata needed by urmail-plugin-host.
type HostControlApprovedHook struct {
	Stage            string `json:"stage"`
	Kind             string `json:"kind,omitempty"`
	Priority         int    `json:"priority"`
	TimeoutMS        int    `json:"timeout_ms"`
	FailPolicy       string `json:"fail_policy"`
	SecurityCritical bool   `json:"security_critical"`
	// Approved is true only for hooks the operator explicitly approved; the host
	// must ignore entries where it is false.
	Approved bool `json:"approved"`
	Enabled  bool `json:"enabled"`
	// AttachmentContent is set only for attachment.scan@1 hooks whose app was granted attachment-content access (M4).
	AttachmentContent bool `json:"attachment_content,omitempty"`
}

// HostControlPluginItem describes one enabled plugin for urmail-plugin-host without inlining .urplug bytes.
type HostControlPluginItem struct {
	ID                       string                    `json:"id"`
	ActiveVersion            string                    `json:"active_version"`
	Digest                   string                    `json:"digest"`
	SchemaVersion            int                       `json:"schema_version"`
	ApprovedHosts            []string                  `json:"approved_hosts"`
	ApprovedHostCapabilities []string                  `json:"approved_host_capabilities"`
	DomainScope              string                    `json:"domain_scope"`
	AllowedDomains           []string                  `json:"allowed_domains"`
	ApprovedHooks            []HostControlApprovedHook `json:"approved_hooks"`
	ApprovedBackendHooks     []HostControlApprovedHook `json:"approved_backend_hooks,omitempty"`
	OAuthClientID            string                    `json:"oauth_client_id"`
	OAuthClientSecret        string                    `json:"oauth_client_secret,omitempty"`
	ConfigJSON               json.RawMessage           `json:"config_json,omitempty"`
	EventSecret              string                    `json:"event_secret,omitempty"`
}

// HostControlPluginsResponse is returned by GET /api/plugin/v1/_host/plugins.
type HostControlPluginsResponse struct {
	Plugins            []HostControlPluginItem `json:"plugins"`
	SafeModeStages     map[string]string       `json:"safe_mode_stages,omitempty"`
	RecoveryModeActive bool                    `json:"recovery_mode_active"`
}

// PluginHostControlStore abstracts persistence and event streaming for /api/plugin/v1/_host/*.
type PluginHostControlStore interface {
	ListEnabledHostPlugins(ctx context.Context) (HostControlPluginsResponse, error)
	GetPluginPackageBytes(ctx context.Context, pluginID, version string) ([]byte, error)
	SubscribePluginEvents(ctx context.Context) (<-chan string, error)
	ReportPluginStatus(ctx context.Context, pluginID, status, lastError string) error
	ReportPluginIncompatible(ctx context.Context, pluginID string, report contracts.CompatibilityReport) error
}

// PluginHostControlDeps configures /api/plugin/v1/_host/* routes.
type PluginHostControlDeps struct {
	InternalSecret string
	Store          PluginHostControlStore
}

// RegisterPluginHostControlRoutes mounts internal plugin-host control plane endpoints onto rg
// (typically /api/plugin/v1/_host).
func RegisterPluginHostControlRoutes(rg *gin.RouterGroup, deps PluginHostControlDeps) {
	if rg == nil {
		return
	}
	h := &pluginHostControlHandler{deps: deps}
	// The control plane is reachable only through the plugin unix socket; the main
	// listener answers 404 so the secret is never even probed from the network.
	rg.Use(pluginSocketOnlyMiddleware())
	rg.Use(h.authMiddleware())

	rg.GET("/plugins", h.listPlugins)
	rg.GET("/plugins/:id/package/:version", h.getPackage)
	rg.GET("/events", h.streamEvents)
	rg.POST("/plugins/:id/status", h.reportStatus)
	rg.POST("/plugins/:id/incompatible", h.reportIncompatible)
}

type pluginHostControlHandler struct {
	deps PluginHostControlDeps
}

func (h *pluginHostControlHandler) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		expected := strings.TrimSpace(h.deps.InternalSecret)
		provided := strings.TrimSpace(c.GetHeader("X-Urmail-Internal-Secret"))
		if expected == "" || provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "invalid or missing internal secret"))
			c.Abort()
			return
		}
		c.Next()
	}
}

func (h *pluginHostControlHandler) listPlugins(c *gin.Context) {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin host control store unavailable"))
		return
	}
	resp, err := h.deps.Store.ListEnabledHostPlugins(c.Request.Context())
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}
	if resp.Plugins == nil {
		resp.Plugins = []HostControlPluginItem{}
	}
	c.JSON(http.StatusOK, resp)
}

func (h *pluginHostControlHandler) getPackage(c *gin.Context) {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin host control store unavailable"))
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
	version := strings.TrimSpace(c.Param("version"))
	if pluginID == "" || version == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "plugin id and version are required"))
		return
	}
	pkgBytes, err := h.deps.Store.GetPluginPackageBytes(c.Request.Context(), pluginID, version)
	if err != nil {
		if errors.Is(err, plugin.ErrPackageNotFound) || errors.Is(err, plugin.ErrPluginNotFound) || errors.Is(err, pgx.ErrNoRows) {
			problem.Write(c, problem.NotFound("PACKAGE_NOT_FOUND", "Not Found", "plugin package not found"))
			return
		}
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}
	c.Data(http.StatusOK, "application/octet-stream", pkgBytes)
}

func (h *pluginHostControlHandler) streamEvents(c *gin.Context) {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin host control store unavailable"))
		return
	}
	ctx := c.Request.Context()
	eventsCh, err := h.deps.Store.SubscribePluginEvents(ctx)
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})

	flusher, _ := c.Writer.(http.Flusher)
	_, _ = c.Writer.Write([]byte(": connected\n\n"))
	if flusher != nil {
		flusher.Flush()
	}

	ticker := time.NewTicker(hostControlKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case payload, ok := <-eventsCh:
			if !ok {
				return
			}
			data, _ := json.Marshal(map[string]string{"plugin_id": payload})
			_, _ = fmt.Fprintf(c.Writer, "event: plugin_changed\ndata: %s\n\n", data)
			if flusher != nil {
				flusher.Flush()
			}
		case <-ticker.C:
			_, _ = c.Writer.Write([]byte(": keepalive\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (h *pluginHostControlHandler) reportStatus(c *gin.Context) {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin host control store unavailable"))
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
	if pluginID == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "plugin id is required"))
		return
	}
	var req struct {
		Status    string `json:"status"`
		LastError string `json:"last_error"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	req.Status = strings.TrimSpace(req.Status)
	if req.Status == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "status is required"))
		return
	}
	if err := h.deps.Store.ReportPluginStatus(c.Request.Context(), pluginID, req.Status, req.LastError); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) || errors.Is(err, pgx.ErrNoRows) {
			problem.Write(c, problem.NotFound("PLUGIN_NOT_FOUND", "Not Found", "plugin not found"))
			return
		}
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostControlHandler) reportIncompatible(c *gin.Context) {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin host control store unavailable"))
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
	if pluginID == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "plugin id is required"))
		return
	}
	var report contracts.CompatibilityReport
	if err := c.ShouldBindJSON(&report); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if err := h.deps.Store.ReportPluginIncompatible(c.Request.Context(), pluginID, report); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) || errors.Is(err, pgx.ErrNoRows) {
			problem.Write(c, problem.NotFound("PLUGIN_NOT_FOUND", "Not Found", "plugin not found"))
			return
		}
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type pgPluginHostControlStore struct {
	logger         *zap.Logger
	pool           *pgxpool.Pool
	pepper         string
	cipher         sso.ConfigCipher
	internalSecret string
}

func (s *pgPluginHostControlStore) ListEnabledHostPlugins(ctx context.Context) (HostControlPluginsResponse, error) {
	if s == nil || s.pool == nil {
		return HostControlPluginsResponse{}, errors.New("gateway: nil pgx pool")
	}

	const q = `
		SELECT
			p.id,
			p.active_version,
			pkg.digest,
			CASE WHEN p.manifest->>'schema_version' ~ '^[0-9]{1,6}$'
			     THEN (p.manifest->>'schema_version')::int ELSE 0 END,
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
					'approved', true,
					'enabled', h.enabled,
					-- M4: attachment bytes only reach an attachment.scan@1 hook the administrator explicitly
					-- granted content access (and whose content scope is still approved).
					'attachment_content', (h.stage = 'attachment.scan@1'
						AND 'attachment:scan_content' = ANY(COALESCE(p.approved_scopes, '{}'))
						AND COALESCE((SELECT s.content_granted FROM integration.plugin_pipeline_settings s WHERE s.plugin_id = p.id), false))
				) ORDER BY h.priority ASC, h.stage ASC)
				FROM integration.plugin_hooks h
				WHERE h.plugin_id = p.id AND h.enabled = true
				  -- hookapproval.ApprovedPredicate: same stage AND the registered hook
				  -- still fits inside the approved envelope (priority equal, timeout not
				  -- longer, security_critical / fail-closed not beyond the approval), so
				  -- a hook raised by an upgrade is never served on the old approval.
				  AND ` + hookapproval.ApprovedPredicate + `
			), '[]'::json)::text,
			COALESCE(p.approved_backend_hooks, '[]'::jsonb)::text,
			COALESCE(p.oauth_client_id, ''),
			COALESCE(p.oauth_client_secret_encrypted, ''),
			COALESCE(p.config_encrypted, '')
		FROM integration.plugins p
		JOIN integration.plugin_packages pkg
		  ON pkg.plugin_id = p.id AND pkg.version = p.active_version
		WHERE p.enabled = true
		ORDER BY p.id ASC
	`

	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return HostControlPluginsResponse{}, err
	}
	defer rows.Close()

	out := HostControlPluginsResponse{
		Plugins:        []HostControlPluginItem{},
		SafeModeStages: make(map[string]string),
	}

	for rows.Next() {
		var (
			item                   HostControlPluginItem
			approvedHooksJS        string
			approvedBackendHooksJS string
			oauthSecretEnc         string
			configEnc              string
		)
		if err := rows.Scan(
			&item.ID,
			&item.ActiveVersion,
			&item.Digest,
			&item.SchemaVersion,
			&item.ApprovedHosts,
			&item.ApprovedHostCapabilities,
			&item.DomainScope,
			&item.AllowedDomains,
			&approvedHooksJS,
			&approvedBackendHooksJS,
			&item.OAuthClientID,
			&oauthSecretEnc,
			&configEnc,
		); err != nil {
			// One unreadable plugin row must not hide every other plugin from the host.
			if s.logger != nil {
				s.logger.Warn("skipping unreadable plugin row in host control listing", zap.String("plugin_id", item.ID), zap.Error(err))
			}
			continue
		}
		// An absent list means "nothing approved", never "everything declared".
		if item.ApprovedHostCapabilities == nil {
			item.ApprovedHostCapabilities = []string{}
		}
		if approvedHooksJS != "" && approvedHooksJS != "[]" {
			_ = json.Unmarshal([]byte(approvedHooksJS), &item.ApprovedHooks)
		}
		if approvedBackendHooksJS != "" && approvedBackendHooksJS != "[]" {
			var rawBackend []struct {
				Hook             string `json:"hook"`
				Type             string `json:"type"`
				Priority         int    `json:"priority"`
				TimeoutMS        int    `json:"timeout_ms"`
				FailPolicy       string `json:"fail_policy"`
				SecurityCritical bool   `json:"security_critical"`
			}
			if err := json.Unmarshal([]byte(approvedBackendHooksJS), &rawBackend); err == nil {
				for _, bh := range rawBackend {
					kind := strings.TrimSpace(bh.Type)
					if kind == "" {
						kind = "filter"
					}
					item.ApprovedBackendHooks = append(item.ApprovedBackendHooks, HostControlApprovedHook{
						Stage:            bh.Hook,
						Kind:             kind,
						Priority:         bh.Priority,
						TimeoutMS:        bh.TimeoutMS,
						FailPolicy:       bh.FailPolicy,
						SecurityCritical: bh.SecurityCritical,
						Approved:         true,
						Enabled:          true,
					})
				}
			}
		}
		if oauthSecretEnc != "" && s.pepper != "" {
			if sec, decErr := plugin.DecryptOAuthClientSecret(s.pepper, oauthSecretEnc); decErr == nil {
				item.OAuthClientSecret = sec
			}
		}
		if configEnc != "" && s.pepper != "" {
			if plain, decErr := plugin.DecryptPluginConfig(s.pepper, configEnc); decErr == nil {
				item.ConfigJSON = plain
			} else if s.cipher != nil {
				if legacyPlain, legErr := s.cipher.Decrypt(configEnc); legErr == nil {
					item.ConfigJSON = json.RawMessage(legacyPlain)
				}
			}
		}
		if len(item.ConfigJSON) == 0 {
			item.ConfigJSON = json.RawMessage(`{}`)
		}
		item.EventSecret = s.internalSecret
		out.Plugins = append(out.Plugins, item)
	}
	if err := rows.Err(); err != nil {
		return HostControlPluginsResponse{}, err
	}

	smRows, err := s.pool.Query(ctx,
		`SELECT stage, COALESCE(reason::text, '{}')
		 FROM integration.hook_stage_safe_mode
		 WHERE acked_at IS NULL`,
	)
	if err == nil {
		defer smRows.Close()
		for smRows.Next() {
			var stage, reason string
			if scanErr := smRows.Scan(&stage, &reason); scanErr == nil {
				out.SafeModeStages[stage] = reason
			}
		}
	}

	var recoveryActive bool
	_ = s.pool.QueryRow(ctx, `SELECT COALESCE((SELECT active FROM ops.recovery_mode_state WHERE id = 1), false)`).Scan(&recoveryActive)
	out.RecoveryModeActive = recoveryActive

	return out, nil
}

func (s *pgPluginHostControlStore) GetPluginPackageBytes(ctx context.Context, pluginID, version string) ([]byte, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("gateway: nil pgx pool")
	}
	var pkgBytes []byte
	err := s.pool.QueryRow(ctx,
		`SELECT package_bytes FROM integration.plugin_packages WHERE plugin_id = $1 AND version = $2`,
		pluginID, version,
	).Scan(&pkgBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, plugin.ErrPackageNotFound
	}
	if err != nil {
		return nil, err
	}
	return pkgBytes, nil
}

func (s *pgPluginHostControlStore) SubscribePluginEvents(ctx context.Context) (<-chan string, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("gateway: nil pgx pool")
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+hostControlNotifyChannel); err != nil {
		conn.Release()
		return nil, err
	}

	ch := make(chan string, 16)
	go func() {
		defer close(ch)
		defer conn.Release()
		for {
			n, waitErr := conn.Conn().WaitForNotification(ctx)
			if waitErr != nil {
				return
			}
			select {
			case ch <- n.Payload:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

func (s *pgPluginHostControlStore) ReportPluginStatus(ctx context.Context, pluginID, status, lastError string) error {
	if s == nil || s.pool == nil {
		return errors.New("gateway: nil pgx pool")
	}
	if status == "disabled_crashloop" {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()

		tag, err := tx.Exec(ctx,
			`UPDATE integration.plugins
			 SET enabled = false,
			     status = 'disabled_crashloop',
			     last_error = $2,
			     updated_at = now()
			 WHERE id = $1`,
			pluginID, lastError,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return plugin.ErrPluginNotFound
		}
		// Read the security_critical fail-closed stages BEFORE the hooks are
		// disabled below: once the plugin is gone its stages would otherwise let
		// mail through unfiltered, so they go into safe mode (SMTP answers 451)
		// in the same transaction.
		critical, err := criticalFailClosedStagesFor(ctx, tx, false, []string{pluginID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_hooks SET enabled = false WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		for _, stage := range critical[pluginID] {
			if err := activateHookStageSafeMode(ctx, tx, stage, safeModeReason(pluginID, "crash_loop", lastError)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_capabilities SET enabled = false WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_event_subscriptions SET enabled = false WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO public.operational_alerts (alert_key, kind, state)
			 VALUES ($1, 'warning', 'firing')
			 ON CONFLICT (alert_key) DO UPDATE
			 SET kind = EXCLUDED.kind,
			     state = 'firing',
			     first_seen_at = CASE WHEN public.operational_alerts.state = 'resolved' THEN now() ELSE public.operational_alerts.first_seen_at END,
			     last_seen_at = now(),
			     resolved_at = NULL`,
			"plugin_crashloop:"+pluginID,
		); err != nil {
			return err
		}
		detailBytes, _ := json.Marshal(map[string]any{"last_error": lastError})
		if _, err := tx.Exec(ctx,
			`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
			 VALUES (0, 1, 'plugin.runtime_disabled_crashloop', $1, '', 'internal_host', $2)`,
			pluginID, string(detailBytes),
		); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, hostControlNotifyChannel, pluginID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE integration.plugins SET status = $2, last_error = $3, updated_at = now() WHERE id = $1`,
		pluginID, status, lastError,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return plugin.ErrPluginNotFound
	}
	return nil
}

func (s *pgPluginHostControlStore) ReportPluginIncompatible(ctx context.Context, pluginID string, report contracts.CompatibilityReport) error {
	if s == nil || s.pool == nil {
		return errors.New("gateway: nil pgx pool")
	}
	reasonBytes, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("gateway: marshal incompatible reason: %w", err)
	}
	lastErr := fmt.Sprintf("plugin %s incompatible with core %s", pluginID, report.CheckedCoreVer)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var version string
	err = tx.QueryRow(ctx,
		`UPDATE integration.plugins
		 SET enabled = false,
		     status = 'disabled_incompatible',
		     was_enabled_before_incompat = true,
		     incompatible_reason = $2,
		     checked_core_version = $3,
		     last_error = $4,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING COALESCE(NULLIF(active_version, ''), version)`,
		pluginID, reasonBytes, report.CheckedCoreVer, lastErr,
	).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return plugin.ErrPluginNotFound
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_hooks SET enabled = false WHERE plugin_id = $1`,
		pluginID,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_capabilities SET enabled = false WHERE plugin_id = $1`,
		pluginID,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_event_subscriptions SET enabled = false WHERE plugin_id = $1`,
		pluginID,
	); err != nil {
		return err
	}

	// Activate hook_stage_safe_mode if any approved/declared hook is security_critical + fail_closed.
	rows, err := tx.Query(ctx,
		`SELECT DISTINCT stage
		 FROM integration.plugin_hooks
		 WHERE plugin_id = $1 AND security_critical = true AND fail_policy IN ('fail-closed', 'closed')`,
		pluginID,
	)
	if err != nil {
		return err
	}
	var criticalStages []string
	for rows.Next() {
		var stage string
		if scanErr := rows.Scan(&stage); scanErr == nil && stage != "" {
			criticalStages = append(criticalStages, stage)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, stage := range criticalStages {
		smReason, _ := json.Marshal(map[string]any{
			"plugin_id":        pluginID,
			"plugin_version":   version,
			"core_version":     report.CheckedCoreVer,
			"failed_contracts": report.FailedContracts,
		})
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.hook_stage_safe_mode (stage, reason, entered_at, acked_by, acked_at)
			 VALUES ($1, $2, now(), NULL, NULL)
			 ON CONFLICT (stage) DO UPDATE
			 SET reason = EXCLUDED.reason,
			     entered_at = now(),
			     acked_by = NULL,
			     acked_at = NULL`,
			stage, smReason,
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
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO public.operational_alerts (alert_key, kind, state)
		 VALUES ($1, 'warning', 'firing')
		 ON CONFLICT (alert_key) DO UPDATE
		 SET kind = EXCLUDED.kind,
		     state = 'firing',
		     first_seen_at = CASE WHEN public.operational_alerts.state = 'resolved' THEN now() ELSE public.operational_alerts.first_seen_at END,
		     last_seen_at = now(),
		     resolved_at = NULL`,
		"plugin_incompatible:"+pluginID,
	); err != nil {
		return err
	}

	detailBytes, _ := json.Marshal(map[string]any{
		"version":          version,
		"core_version":     report.CheckedCoreVer,
		"failed_contracts": report.FailedContracts,
	})
	if _, err := tx.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
		 VALUES (0, 1, 'plugin.runtime_disabled_incompatible', $1, '', 'internal_host', $2)`,
		pluginID, string(detailBytes),
	); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, hostControlNotifyChannel, pluginID); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// pluginHostControlSecret returns the shared secret guarding the _host control plane. It
// resolves through pluginsecret (URMAIL_PLUGIN_HOST_CONTROL_SECRET, falling back to
// URMAIL_PLUGIN_INTERNAL_SECRET with a one-time warning), the same function the plugin host
// uses, so both ends can never disagree. The urp_host. data-plane tokens keep being signed
// with URMAIL_PLUGIN_INTERNAL_SECRET only.
func pluginHostControlSecret(_ *zap.Logger) string {
	return pluginsecret.HostControl(os.Getenv, nil)
}
