package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// WorkspaceExtensionItem describes an ESM extension (plugin or active theme)
// returned by GET /workspace/extensions.
type WorkspaceExtensionItem struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Version     string   `json:"version"`
	EntryURL    string   `json:"entryUrl"`
	Stylesheets []string `json:"stylesheets"`
	// UIContract is the minimum core UI contract version the extension
	// declares (defaults to 1). The frontend refuses to import extensions that
	// require a newer contract than it implements.
	UIContract int `json:"ui_contract"`
}

// WorkspaceExtensionPluginCandidate holds the fields needed to evaluate whether
// an installed plugin should be included in the workspace ESM extensions list.
type WorkspaceExtensionPluginCandidate struct {
	Record            plugin.PluginRecord
	SignatureVerified bool
	DomainAllowed     bool
	// Digest is the stored package digest ("sha256:<hex>"); it becomes the
	// :digest segment of the /_ext URL.
	Digest string
	// PublisherRevoked is true when the package publisher is revoked or no longer trusted.
	PublisherRevoked bool
}

// WorkspaceExtensionThemeCandidate holds the active domain theme metadata needed
// to evaluate whether it should be included in the workspace ESM extensions list.
type WorkspaceExtensionThemeCandidate struct {
	Record            theme.ThemeRecord
	SignatureVerified bool
	// Digest is the stored package digest ("sha256:<hex>") of the active version.
	Digest string
	// PublisherRevoked is true when the package publisher is revoked or no longer trusted.
	PublisherRevoked bool
}

// WorkspaceExtensionsStore abstracts database queries for workspace ESM extension discovery.
type WorkspaceExtensionsStore interface {
	ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (int64, string, error)
	ListESMPluginCandidates(ctx context.Context, domainID int64) ([]WorkspaceExtensionPluginCandidate, error)
	ResolveActiveDomainTheme(ctx context.Context, domainID int64) (*WorkspaceExtensionThemeCandidate, error)
}

// WorkspaceExtensionsHandler serves GET /workspace/extensions for mailbox sessions.
type WorkspaceExtensionsHandler struct {
	PlatformPool *db.Pool
	Store        WorkspaceExtensionsStore
	// Recovery overrides the PostgreSQL-backed global recovery state (tests).
	Recovery ExtRecoveryProvider
	// CoreVersion is the running core version used to re-evaluate theme compatibility.
	CoreVersion string

	recovery recoveryHolder
}

func pluginUIContract(m plugin.Manifest) int {
	if m.Compatibility == nil {
		return 1
	}
	return normalizeUIContract(m.Compatibility.UIContract)
}

func themeUIContract(m theme.ThemeManifest) int {
	if m.Compatibility == nil {
		return 1
	}
	return normalizeUIContract(m.Compatibility.UIContract)
}

// normalizeUIContract maps an unset (zero) manifest ui_contract to version 1.
func normalizeUIContract(v int) int {
	if v <= 0 {
		return 1
	}
	return v
}

// extURL builds the digest-addressed /_ext URL for one file of a package.
func extURL(kind, id, version, digestTag, rel string) string {
	return fmt.Sprintf("/_ext/%s/%s/%s/%s/%s", kind, url.PathEscape(id), url.PathEscape(version), digestTag, rel)
}

// RegisterMailboxRoutes mounts /workspace/extensions onto the mailbox router group.
func (h *WorkspaceExtensionsHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace/extensions", h.GetWorkspaceExtensions)
}

func (h *WorkspaceExtensionsHandler) store() WorkspaceExtensionsStore {
	if h.Store != nil {
		return h.Store
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return &pgWorkspaceExtensionsStore{
		pgPluginResolver: pgPluginResolver{pool: h.PlatformPool},
	}
}

// GetWorkspaceExtensions handles GET /api/v1/mailbox/workspace/extensions
// (and /api/v1/workspace/extensions).
func (h *WorkspaceExtensionsHandler) GetWorkspaceExtensions(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	// Safe mode (contract 3): under global recovery or an explicit ?safe_mode=1
	// the client receives no extension code and no theme assets at all.
	globalSafe, requestSafe := extRecoveryActive(c, h.recovery.get(h.Recovery, h.PlatformPool))
	if globalSafe || requestSafe {
		extNoStore(c)
		c.JSON(http.StatusOK, gin.H{"extensions": []WorkspaceExtensionItem{}, "safe_mode": true})
		return
	}

	store := h.store()
	if store == nil {
		c.JSON(http.StatusOK, gin.H{"extensions": []WorkspaceExtensionItem{}, "safe_mode": false})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, _, _ := store.ResolveMailboxDomain(ctx, sess.MailboxID, sess.Address)

	extensions := make([]WorkspaceExtensionItem, 0)

	candidates, err := store.ListESMPluginCandidates(ctx, domainID)
	if err == nil {
		for _, cand := range candidates {
			rec := cand.Record
			if !isPluginRunningAndEnabled(rec) || !cand.DomainAllowed || !cand.SignatureVerified || cand.PublisherRevoked {
				continue
			}
			if !esmAuthStillValid(rec.ESMAuthorized, rec.ESMAuthorizedPublisher, rec.Publisher, "esm") {
				continue
			}
			if rec.ESMRenderMode != "esm" {
				continue
			}
			if rec.Manifest.Frontend == nil || strings.TrimSpace(rec.Manifest.Frontend.Entry) == "" {
				continue
			}
			version := strings.TrimSpace(rec.ActiveVersion)
			if version == "" {
				version = strings.TrimSpace(rec.Version)
			}
			if version == "" {
				continue
			}
			digestTag := extDigestTag(cand.Digest, nil)
			if digestTag == "" {
				continue
			}

			entry := strings.TrimPrefix(strings.TrimSpace(rec.Manifest.Frontend.Entry), "/")
			entryURL := extURL("plugins", rec.ID, version, digestTag, entry)
			stylesheets := make([]string, 0, len(rec.Manifest.Frontend.Stylesheets))
			for _, ss := range rec.Manifest.Frontend.Stylesheets {
				trimmed := strings.TrimPrefix(strings.TrimSpace(ss), "/")
				if trimmed == "" {
					continue
				}
				stylesheets = append(stylesheets, extURL("plugins", rec.ID, version, digestTag, trimmed))
			}

			extensions = append(extensions, WorkspaceExtensionItem{
				ID:          rec.ID,
				Kind:        "plugin",
				Version:     version,
				EntryURL:    entryURL,
				Stylesheets: stylesheets,
				UIContract:  pluginUIContract(rec.Manifest),
			})
		}
	}

	activeTheme, err := store.ResolveActiveDomainTheme(ctx, domainID)
	if err == nil && activeTheme != nil {
		tRec := activeTheme.Record
		themeSvc := theme.NewService(nil)
		if strings.TrimSpace(h.CoreVersion) != "" {
			themeSvc.SetCoreVersion(h.CoreVersion)
		}
		digestTag := extDigestTag(activeTheme.Digest, nil)
		if themeSvc.ThemeDeliverable(tRec) &&
			digestTag != "" &&
			activeTheme.SignatureVerified &&
			!activeTheme.PublisherRevoked &&
			esmAuthStillValid(tRec.ESMAuthorized, tRec.ESMAuthorizedPublisher, tRec.Publisher, tRec.ESMRenderMode) &&
			tRec.ESMRenderMode == "esm" &&
			tRec.Manifest.Frontend != nil &&
			strings.TrimSpace(tRec.Manifest.Frontend.Entry) != "" &&
			strings.TrimSpace(tRec.ActiveVersion) != "" {
			entry := strings.TrimPrefix(strings.TrimSpace(tRec.Manifest.Frontend.Entry), "/")
			entryURL := extURL("themes", tRec.ID, tRec.ActiveVersion, digestTag, entry)
			themeStylesheets := make([]string, 0, len(tRec.Manifest.Stylesheets))
			for _, ss := range tRec.Manifest.Stylesheets {
				trimmed := strings.TrimPrefix(strings.TrimSpace(ss), "/")
				if trimmed == "" {
					continue
				}
				themeStylesheets = append(themeStylesheets, extURL("themes", tRec.ID, tRec.ActiveVersion, digestTag, trimmed))
			}
			extensions = append(extensions, WorkspaceExtensionItem{
				ID:          tRec.ID,
				Kind:        "theme",
				Version:     tRec.ActiveVersion,
				EntryURL:    entryURL,
				Stylesheets: themeStylesheets,
				UIContract:  themeUIContract(tRec.Manifest),
			})
		}
	}

	c.JSON(http.StatusOK, gin.H{"extensions": extensions, "safe_mode": false})
}

type pgWorkspaceExtensionsStore struct {
	pgPluginResolver
}

func (s *pgWorkspaceExtensionsStore) ListESMPluginCandidates(ctx context.Context, domainID int64) ([]WorkspaceExtensionPluginCandidate, error) {
	if s.pool == nil || s.pool.Pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT p.id,
		        COALESCE(NULLIF(p.active_version, ''), p.version) AS version,
		        p.enabled,
		        COALESCE(p.status, ''),
		        p.manifest,
		        COALESCE(p.esm_authorized, false),
		        COALESCE(p.esm_render_mode, 'iframe'),
		        COALESCE(pkg.signature, ''),
		        COALESCE(`+extPackageDigestSQL("pkg")+`, ''),
		        COALESCE(p.publisher, ''),
		        COALESCE(p.esm_authorized_publisher, ''),
		        `+extPublisherRevokedSQL("COALESCE(p.publisher, '')")+` AS publisher_revoked,
		        (
		            COALESCE(NULLIF(p.domain_scope, ''), 'all') = 'all'
		            OR ($1 > 0 AND EXISTS (
		                SELECT 1
		                  FROM integration.plugin_domain_scopes ds
		                 WHERE ds.plugin_id = p.id
		                   AND ds.domain_id = $1
		            ))
		        ) AS domain_allowed
		   FROM integration.plugins p
		   LEFT JOIN integration.plugin_packages pkg
		     ON pkg.plugin_id = p.id
		    AND pkg.version = COALESCE(NULLIF(p.active_version, ''), p.version)
		  WHERE p.enabled = true
		    AND COALESCE(p.esm_authorized, false) = true
		    AND COALESCE(p.esm_render_mode, 'iframe') = 'esm'
		  ORDER BY p.id ASC`,
		domainID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []WorkspaceExtensionPluginCandidate
	for rows.Next() {
		var rec plugin.PluginRecord
		var manifestBytes []byte
		var sig, digest string
		var domainAllowed, publisherRevoked bool
		if err := rows.Scan(
			&rec.ID,
			&rec.Version,
			&rec.Enabled,
			&rec.Status,
			&manifestBytes,
			&rec.ESMAuthorized,
			&rec.ESMRenderMode,
			&sig,
			&digest,
			&rec.Publisher,
			&rec.ESMAuthorizedPublisher,
			&publisherRevoked,
			&domainAllowed,
		); err != nil {
			return nil, err
		}
		if len(manifestBytes) > 0 && string(manifestBytes) != "null" {
			if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
				continue
			}
		}
		out = append(out, WorkspaceExtensionPluginCandidate{
			Record:            rec,
			SignatureVerified: strings.TrimSpace(sig) != "",
			DomainAllowed:     domainAllowed,
			Digest:            digest,
			PublisherRevoked:  publisherRevoked,
		})
	}
	return out, rows.Err()
}

func (s *pgWorkspaceExtensionsStore) ResolveActiveDomainTheme(ctx context.Context, domainID int64) (*WorkspaceExtensionThemeCandidate, error) {
	if s.pool == nil || s.pool.Pool == nil {
		return nil, nil
	}

	var themeID string
	if domainID > 0 {
		err := s.pool.QueryRow(ctx,
			`SELECT theme_id
			   FROM integration.appearance_settings
			  WHERE scope = 'domain' AND domain_id = $1
			  LIMIT 1`,
			domainID,
		).Scan(&themeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}

	if themeID == "" {
		err := s.pool.QueryRow(ctx,
			`SELECT theme_id
			   FROM integration.appearance_settings
			  WHERE scope = 'platform'
			  LIMIT 1`,
		).Scan(&themeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}

	if strings.TrimSpace(themeID) == "" {
		return nil, nil
	}

	var (
		rec               theme.ThemeRecord
		manifestBytes     []byte
		sig               string
		digest            string
		signatureVerified bool
		publisherRevoked  bool
	)
	err := s.pool.QueryRow(ctx,
		`SELECT t.id,
		        t.active_version,
		        COALESCE(t.status, ''),
		        t.manifest,
		        COALESCE(t.esm_authorized, false),
		        COALESCE(t.esm_render_mode, 'none'),
		        COALESCE(pkg.signature, ''),
		        COALESCE(pkg.signature_verified, false),
		        COALESCE(`+extPackageDigestSQL("pkg")+`, ''),
		        COALESCE(t.publisher, ''),
		        COALESCE(t.esm_authorized_publisher, ''),
		        `+extPublisherRevokedSQL("COALESCE(t.publisher, '')")+` AS publisher_revoked
		   FROM integration.themes t
		   LEFT JOIN integration.theme_packages pkg
		     ON pkg.theme_id = t.id
		    AND pkg.version = t.active_version
		  WHERE t.id = $1`,
		themeID,
	).Scan(
		&rec.ID,
		&rec.ActiveVersion,
		&rec.Status,
		&manifestBytes,
		&rec.ESMAuthorized,
		&rec.ESMRenderMode,
		&sig,
		&signatureVerified,
		&digest,
		&rec.Publisher,
		&rec.ESMAuthorizedPublisher,
		&publisherRevoked,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(manifestBytes) > 0 && string(manifestBytes) != "null" && string(manifestBytes) != "{}" {
		if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
			// A corrupt manifest must never be delivered; treat the theme as absent.
			rec.Status = theme.StatusDisabledCorrupt
			rec.ESMAuthorized = false
		}
	}
	return &WorkspaceExtensionThemeCandidate{
		Record:            rec,
		SignatureVerified: signatureVerified && strings.TrimSpace(sig) != "",
		Digest:            digest,
		PublisherRevoked:  publisherRevoked,
	}, nil
}
