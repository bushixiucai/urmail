package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	storepg "github.com/bushixiucai/urmail/internal/store"
)

const connectedAppBindTokenTTL = 5 * time.Minute

// MailboxConnectedAppsHandler serves generic webmail-side connected app
// (plugin account link & delegation grant) endpoints.
type MailboxConnectedAppsHandler struct {
	AppPool      *db.Pool
	PlatformPool *db.Pool
	Secrets      SecretsBox
	ConfigPepper string
	// PluginHostBaseURL, InternalSecret and HTTPClient are used to ask the
	// plugin for its bind presentation (deep link / hint). InternalSecret is the
	// plugin-host CONTROL secret (it authenticates /_internal/call). Leaving PluginHostBaseURL empty disables the
	// lookup; the bind token is then returned without presentation fields.
	PluginHostBaseURL string
	InternalSecret    string
	HTTPClient        *http.Client
}

type connectedAppSummary struct {
	PluginID        string               `json:"plugin_id"`
	Name            string               `json:"name"`
	Version         string               `json:"version"`
	Description     string               `json:"description,omitempty"`
	ContentPolicy   string               `json:"content_policy,omitempty"`
	DelegatedScopes []string             `json:"delegated_scopes"`
	Links           []connectedAppLinkVM `json:"links"`
}

type connectedAppLinkVM struct {
	ID                int64          `json:"id"`
	PluginID          string         `json:"plugin_id"`
	MailboxID         int64          `json:"mailbox_id"`
	ExternalSubject   string         `json:"external_subject"`
	ContentPolicy     string         `json:"content_policy,omitempty"`
	DelegatedScopes   []string       `json:"delegated_scopes"`
	IsActiveSelection bool           `json:"is_active_selection"`
	Preferences       map[string]any `json:"preferences,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
}

func extractPluginConfigMap(pepper, configEnc string) map[string]any {
	if strings.TrimSpace(configEnc) == "" {
		return nil
	}
	plain, err := plugin.DecryptPluginConfig(pepper, configEnc)
	if err != nil || len(plain) == 0 {
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return nil
	}
	return cfg
}

func resolvePluginContentPolicy(manifest plugin.Manifest, cfg map[string]any) string {
	if p, _ := cfg["content_policy"].(string); strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	if len(manifest.ConfigSchema) > 0 {
		var schema struct {
			Properties map[string]struct {
				Default string `json:"default"`
			} `json:"properties"`
		}
		if json.Unmarshal(manifest.ConfigSchema, &schema) == nil {
			if cp, ok := schema.Properties["content_policy"]; ok {
				if strings.TrimSpace(cp.Default) != "" {
					return strings.TrimSpace(cp.Default)
				}
				return "notify_only"
			}
		}
	}
	return ""
}

// ListConnectedApps returns enabled plugins supporting mailbox delegation and
// the authenticated mailbox's active account links.
func (h *MailboxConnectedAppsHandler) ListConnectedApps(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.AppPool == nil || h.PlatformPool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_UNAVAILABLE")
		return
	}

	ctx := c.Request.Context()
	rows, err := h.PlatformPool.Pool.Query(ctx,
		`SELECT id, COALESCE(NULLIF(active_version, ''), version), manifest, COALESCE(config_encrypted, '')
		 FROM integration.plugins
		 WHERE enabled = true
		 ORDER BY id ASC`,
	)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	defer rows.Close()

	apps := make([]connectedAppSummary, 0)
	byID := make(map[string]int)
	policyByID := make(map[string]string)
	for rows.Next() {
		var id, version, configEnc string
		var manifestRaw []byte
		if err := rows.Scan(&id, &version, &manifestRaw, &configEnc); err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		var manifest plugin.Manifest
		_ = json.Unmarshal(manifestRaw, &manifest)
		if manifest.ID == "" {
			manifest.ID = id
		}
		if !manifest.SupportsAccountLinking() {
			continue
		}
		if manifest.Name == "" {
			manifest.Name = id
		}
		cfgMap := extractPluginConfigMap(h.ConfigPepper, configEnc)
		policy := resolvePluginContentPolicy(manifest, cfgMap)
		policyByID[id] = policy
		apps = append(apps, connectedAppSummary{
			PluginID:        id,
			Name:            manifest.Name,
			Version:         version,
			Description:     manifest.Description,
			ContentPolicy:   policy,
			DelegatedScopes: manifest.DelegatedScopes,
			Links:           []connectedAppLinkVM{},
		})
	}
	if err := rows.Err(); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	access := plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
	visible := make([]connectedAppSummary, 0, len(apps))
	for _, app := range apps {
		ok, err := access.IsEnabled(ctx, plugin.AppPlugin, app.PluginID, session.TenantID, session.MailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			return
		}
		if ok {
			byID[app.PluginID] = len(visible)
			visible = append(visible, app)
		}
	}
	apps = visible

	tx, err := h.AppPool.TenantTx(ctx, session.TenantID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	linkRows, err := tx.Query(ctx,
		`SELECT id, plugin_id, mailbox_id, external_subject,
		        delegated_scopes, is_active_selection, preferences, created_at
		 FROM integration.plugin_account_links
		 WHERE tenant_id = $1
		   AND mailbox_id = $2
		   AND revoked_at IS NULL
		 ORDER BY created_at DESC`,
		session.TenantID, session.MailboxID,
	)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	defer linkRows.Close()

	allLinks := make([]connectedAppLinkVM, 0)
	for linkRows.Next() {
		var link connectedAppLinkVM
		var prefsRaw []byte
		if err := linkRows.Scan(
			&link.ID, &link.PluginID, &link.MailboxID, &link.ExternalSubject,
			&link.DelegatedScopes, &link.IsActiveSelection,
			&prefsRaw, &link.CreatedAt,
		); err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		if len(prefsRaw) > 0 {
			_ = json.Unmarshal(prefsRaw, &link.Preferences)
		}
		if lp, _ := link.Preferences["content_policy"].(string); strings.TrimSpace(lp) != "" {
			link.ContentPolicy = strings.TrimSpace(lp)
		} else if pp := policyByID[link.PluginID]; pp != "" {
			link.ContentPolicy = pp
		}
		allLinks = append(allLinks, link)
		if idx, exists := byID[link.PluginID]; exists {
			apps[idx].Links = append(apps[idx].Links, link)
		}
	}
	if err := linkRows.Err(); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	_ = tx.Commit(ctx)

	c.JSON(http.StatusOK, gin.H{
		"apps":  apps,
		"links": allLinks,
	})
}

// CreateBindToken issues a 5-minute one-time bind token for linking the
// authenticated mailbox to the specified enabled plugin.
func (h *MailboxConnectedAppsHandler) CreateBindToken(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.AppPool == nil || h.PlatformPool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_UNAVAILABLE")
		return
	}
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if pluginID == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	var req struct {
		DelegatedScopes []string `json:"delegated_scopes"`
	}
	_ = c.ShouldBindJSON(&req)

	ctx := c.Request.Context()
	var approved []string
	var manifestRaw []byte
	err := h.PlatformPool.Pool.QueryRow(ctx,
		`SELECT approved_scopes, manifest FROM integration.plugins WHERE id = $1`,
		pluginID,
	).Scan(&approved, &manifestRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	access := plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, pluginID, session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	if !enabled {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}

	var manifest plugin.Manifest
	_ = json.Unmarshal(manifestRaw, &manifest)
	if manifest.ID == "" {
		manifest.ID = pluginID
	}
	if !manifest.SupportsAccountLinking() {
		authError(c, http.StatusBadRequest, "PLUGIN_ACCOUNT_LINKING_UNSUPPORTED")
		return
	}

	allowed := make(map[string]struct{}, len(manifest.DelegatedScopes))
	for _, s := range manifest.DelegatedScopes {
		if slices.Contains(approved, s) {
			allowed[s] = struct{}{}
		}
	}
	granted := make([]string, 0, len(manifest.DelegatedScopes))
	if len(req.DelegatedScopes) == 0 {
		for _, scope := range manifest.DelegatedScopes {
			if _, ok := allowed[scope]; ok {
				granted = append(granted, scope)
			}
		}
	} else {
		seen := make(map[string]struct{}, len(req.DelegatedScopes))
		for _, s := range req.DelegatedScopes {
			s = strings.TrimSpace(s)
			if _, ok := allowed[s]; ok {
				if _, dup := seen[s]; !dup {
					seen[s] = struct{}{}
					granted = append(granted, s)
				}
			}
		}
	}

	tokBytes := make([]byte, 24)
	if _, err := rand.Read(tokBytes); err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	plainToken := hex.EncodeToString(tokBytes)
	sum := sha256.Sum256([]byte(plainToken))
	tokenHash := hex.EncodeToString(sum[:])

	now := time.Now().UTC()
	exp := now.Add(connectedAppBindTokenTTL)

	tx, err := h.AppPool.TenantTx(ctx, session.TenantID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Record or refresh explicit user consent in mailbox_plugin_grants for this
	// authenticated mailbox; preserve any narrower active grant when no explicit
	// delegated_scopes were passed in the request.
	var existingAdded bool
	var existingScopes []string
	var existingRevokedAt *time.Time
	grantErr := tx.QueryRow(ctx,
		`SELECT added_to_workspace, COALESCE(granted_scopes, '{}'), revoked_at
		   FROM integration.mailbox_plugin_grants
		  WHERE tenant_id = $1 AND mailbox_id = $2 AND plugin_id = $3`,
		session.TenantID, session.MailboxID, pluginID,
	).Scan(&existingAdded, &existingScopes, &existingRevokedAt)
	if grantErr != nil && !errors.Is(grantErr, pgx.ErrNoRows) {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if grantErr == nil && existingRevokedAt == nil && existingAdded && len(req.DelegatedScopes) == 0 && len(existingScopes) > 0 {
		narrowed := make([]string, 0, len(granted))
		for _, s := range granted {
			if slices.Contains(existingScopes, s) {
				narrowed = append(narrowed, s)
			}
		}
		granted = narrowed
	}
	if len(manifest.DelegatedScopes) > 0 && len(granted) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO integration.mailbox_plugin_grants
		     (tenant_id, mailbox_id, plugin_id, added_to_workspace, granted_scopes, granted_at, revoked_at, updated_at)
		 VALUES ($1, $2, $3, true, $4, now(), NULL, now())
		 ON CONFLICT (tenant_id, mailbox_id, plugin_id) DO UPDATE
		 SET added_to_workspace = true,
		     granted_scopes     = EXCLUDED.granted_scopes,
		     granted_at         = now(),
		     revoked_at         = NULL,
		     updated_at         = now()`,
		session.TenantID, session.MailboxID, pluginID, granted,
	); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	_, err = tx.Exec(ctx,
		`INSERT INTO integration.plugin_bind_tokens (
			token_hash, tenant_id, plugin_id, mailbox_id, user_id, delegated_scopes, expires_at, created_at
		) VALUES ($1, $2, $3, $4, NULL, $5, $6, $7)`,
		tokenHash, session.TenantID, pluginID, session.MailboxID, granted, exp, now,
	)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if h.Secrets != nil && h.PlatformPool != nil {
		prefix, plaintext, err := generateAppPasswordToken()
		if err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		hash, err := domainMail.HashPassword(plaintext)
		if err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		sealed, err := h.Secrets.EncryptString(plaintext)
		if err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		var createdPW storepg.PlatformCreateMailboxAppPasswordRow
		if err := runMailboxPlatformTx(ctx, h.PlatformPool, func(ptx pgx.Tx) error {
			var err error
			createdPW, err = storepg.NewCompat(ptx).PlatformCreateMailboxAppPassword(ctx, storepg.PlatformCreateMailboxAppPasswordParams{
				TenantID:     session.TenantID,
				MailboxID:    session.MailboxID,
				Name:         "plugin-" + pluginID,
				Prefix:       prefix,
				PasswordHash: hash,
				Scopes:       "imap,smtp",
				ExpiresAt:    0,
			})
			return err
		}); err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		secretPayload, _ := json.Marshal(map[string]any{
			"app_password_id":    createdPW.ID,
			"sealed_mail_secret": sealed,
			"mailbox_address":    session.Address,
		})
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_kv (plugin_id, key, value, expires_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (plugin_id, key) DO UPDATE
			 SET value = EXCLUDED.value, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at`,
			pluginID, "_bind_secret:"+tokenHash, secretPayload, exp, now,
		); err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	resp := gin.H{
		"token":            plainToken,
		"plugin_id":        pluginID,
		"delegated_scopes": granted,
		"expires_at":       exp.Format(time.RFC3339),
	}
	// The core knows nothing about any particular app: the plugin itself says how
	// the token is presented to the user (deep link, copyable command, hint).
	if info := h.fetchBindInfo(ctx, pluginID, plainToken, session.TenantID, session.MailboxID); !info.empty() {
		info.applyTo(resp)
	}
	c.JSON(http.StatusOK, resp)
}

// RevokeLink revokes an active plugin account link owned by the authenticated mailbox.
func (h *MailboxConnectedAppsHandler) RevokeLink(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.AppPool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_UNAVAILABLE")
		return
	}
	linkID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || linkID <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ctx := c.Request.Context()
	tx, err := h.AppPool.TenantTx(ctx, session.TenantID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prefsRaw []byte
	err = tx.QueryRow(ctx,
		`UPDATE integration.plugin_account_links
		 SET revoked_at = now()
		 WHERE id = $1
		   AND tenant_id = $2
		   AND mailbox_id = $3
		   AND revoked_at IS NULL
		 RETURNING preferences`,
		linkID, session.TenantID, session.MailboxID,
	).Scan(&prefsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "LINK_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if h.PlatformPool != nil && len(prefsRaw) > 0 {
		var prefs map[string]any
		if json.Unmarshal(prefsRaw, &prefs) == nil {
			if rawID, ok := prefs["app_password_id"]; ok {
				var pwID int64
				switch v := rawID.(type) {
				case float64:
					pwID = int64(v)
				case int64:
					pwID = v
				}
				if pwID > 0 {
					_ = runMailboxPlatformTx(ctx, h.PlatformPool, func(ptx pgx.Tx) error {
						_, err := ptx.Exec(ctx,
							`UPDATE public.mailbox_app_passwords
							 SET revoked_at = now()
							 WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3 AND revoked_at IS NULL`,
							pwID, session.TenantID, session.MailboxID,
						)
						return err
					})
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
