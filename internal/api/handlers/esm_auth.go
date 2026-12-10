package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ESMAuthRecord represents the ESM execution authorization state of a plugin or theme.
type ESMAuthRecord struct {
	ID                     string     `json:"id"`
	Kind                   string     `json:"kind"`
	Publisher              string     `json:"publisher,omitempty"`
	ESMAuthorized          bool       `json:"esm_authorized"`
	ESMAuthorizedPublisher string     `json:"esm_authorized_publisher,omitempty"`
	ESMAuthorizedAt        *time.Time `json:"esm_authorized_at,omitempty"`
	ESMAuthorizedBy        *int64     `json:"esm_authorized_by,omitempty"`
}

// ESMAuthStore abstracts updating esm_authorized metadata for plugins and themes.
type ESMAuthStore interface {
	SetPluginESMAuth(ctx context.Context, pluginID string, authorized bool, actorUserID int64, reason string) (ESMAuthRecord, error)
	SetThemeESMAuth(ctx context.Context, themeID string, authorized bool, actorUserID int64, reason string) (ESMAuthRecord, error)
}

// ESMAuthHandler handles super-admin Step-Up ESM authorization and revocation.
type ESMAuthHandler struct {
	PlatformPool   *db.Pool
	Store          ESMAuthStore
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
}

// ShouldRevokeESMAuth returns true when the package publisher changes or when the
// frontend render mode switches from an isolated/iframe mode into same-origin ESM.
func ShouldRevokeESMAuth(prevPublisher, nextPublisher, prevMode, nextMode string) bool {
	prevPub := strings.ToLower(strings.TrimSpace(prevPublisher))
	nextPub := strings.ToLower(strings.TrimSpace(nextPublisher))
	if prevPub != nextPub {
		return true
	}
	prevM := strings.ToLower(strings.TrimSpace(prevMode))
	nextM := strings.ToLower(strings.TrimSpace(nextMode))
	return nextM == "esm" && prevM != "esm"
}

func (h *ESMAuthHandler) store() ESMAuthStore {
	if h != nil && h.Store != nil {
		return h.Store
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgESMAuthStore{pool: h.PlatformPool}
	}
	return nil
}

func (h *ESMAuthHandler) verifyStepUp(c *gin.Context, actorID int64, token string) bool {
	tok := strings.TrimSpace(token)
	if tok == "" {
		tok = strings.TrimSpace(c.GetHeader("X-Step-Up-Token"))
	}
	if tok == "" {
		authError(c, http.StatusForbidden, "STEP_UP_REQUIRED")
		return false
	}
	verifier := h.StepUpVerifier
	if verifier == nil {
		verifier = NewLocalStepUpVerifier()
	}
	sctx := WithStepUpUserID(c.Request.Context(), actorID)
	if _, err := verifier(sctx, c.Request, tok); err != nil {
		authError(c, http.StatusForbidden, "STEP_UP_INVALID")
		return false
	}
	return true
}

// AuthorizePluginESM handles POST /api/v1/console/plugins/:plugin_id/esm-auth.
func (h *ESMAuthHandler) AuthorizePluginESM(c *gin.Context) {
	access := middleware.GetAdminAccess(c)
	if access == nil || !access.IsSuperAdmin {
		authError(c, http.StatusForbidden, "SUPER_ADMIN_REQUIRED")
		return
	}
	actorID, _ := middleware.GetUserID(c)
	if actorID <= 0 {
		authError(c, http.StatusUnauthorized, "AUTH_REQUIRED")
		return
	}

	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}

	var req struct {
		Authorized  *bool  `json:"authorized"`
		StepUpToken string `json:"step_up_token"`
		Reason      string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Authorized == nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if !h.verifyStepUp(c, actorID, req.StepUpToken) {
		return
	}

	st := h.store()
	if st == nil {
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := st.SetPluginESMAuth(ctx, pluginID, *req.Authorized, actorID, strings.TrimSpace(req.Reason))
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, rec)
}

// AuthorizeThemeESM handles POST /api/v1/console/themes/:theme_id/esm-auth.
func (h *ESMAuthHandler) AuthorizeThemeESM(c *gin.Context) {
	access := middleware.GetAdminAccess(c)
	if access == nil || !access.IsSuperAdmin {
		authError(c, http.StatusForbidden, "SUPER_ADMIN_REQUIRED")
		return
	}
	actorID, _ := middleware.GetUserID(c)
	if actorID <= 0 {
		authError(c, http.StatusUnauthorized, "AUTH_REQUIRED")
		return
	}

	themeID := strings.TrimSpace(c.Param("id"))
	if themeID == "" {
		themeID = strings.TrimSpace(c.Param("theme_id"))
	}
	if !pluginSlugPattern.MatchString(themeID) {
		authError(c, http.StatusBadRequest, "INVALID_THEME_ID")
		return
	}

	var req struct {
		Authorized  *bool  `json:"authorized"`
		StepUpToken string `json:"step_up_token"`
		Reason      string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Authorized == nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if !h.verifyStepUp(c, actorID, req.StepUpToken) {
		return
	}

	st := h.store()
	if st == nil {
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := st.SetThemeESMAuth(ctx, themeID, *req.Authorized, actorID, strings.TrimSpace(req.Reason))
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) {
			authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, rec)
}

type pgESMAuthStore struct {
	pool *db.Pool
}

func (s *pgESMAuthStore) SetPluginESMAuth(ctx context.Context, pluginID string, authorized bool, actorUserID int64, reason string) (ESMAuthRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ESMAuthRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec ESMAuthRecord
	rec.Kind = "plugin"
	err = tx.QueryRow(ctx,
		`UPDATE integration.plugins
		    SET esm_authorized = $2,
		        esm_authorized_publisher = CASE WHEN $2 THEN COALESCE(publisher, '') ELSE '' END,
		        esm_authorized_at = CASE WHEN $2 THEN NOW() ELSE NULL END,
		        esm_authorized_by = CASE WHEN $2 THEN $3::bigint ELSE NULL END,
		        esm_render_mode = CASE
		          WHEN $2 AND COALESCE(manifest->'frontend'->>'render_mode', '') = 'esm' THEN 'esm'
		          ELSE esm_render_mode
		        END,
		        updated_at = NOW()
		  WHERE id = $1
		  RETURNING id,
		            COALESCE(publisher, ''),
		            esm_authorized,
		            COALESCE(esm_authorized_publisher, ''),
		            esm_authorized_at,
		            esm_authorized_by`,
		pluginID, authorized, actorUserID,
	).Scan(&rec.ID, &rec.Publisher, &rec.ESMAuthorized, &rec.ESMAuthorizedPublisher, &rec.ESMAuthorizedAt, &rec.ESMAuthorizedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return ESMAuthRecord{}, plugin.ErrPluginNotFound
	}
	if err != nil {
		return ESMAuthRecord{}, err
	}

	detail, _ := json.Marshal(map[string]any{
		"kind":       "plugin",
		"authorized": authorized,
		"publisher":  rec.Publisher,
		"reason":     reason,
	})
	action := "plugin.esm_revoked"
	if authorized {
		action = "plugin.esm_authorized"
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, auth_method, detail)
		 VALUES ($1, 1, $2, $3, 'step_up', $4::jsonb)`,
		actorUserID, action, pluginID, string(detail),
	); err != nil {
		return ESMAuthRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return ESMAuthRecord{}, err
	}
	return rec, nil
}

func (s *pgESMAuthStore) SetThemeESMAuth(ctx context.Context, themeID string, authorized bool, actorUserID int64, reason string) (ESMAuthRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ESMAuthRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec ESMAuthRecord
	rec.Kind = "theme"
	err = tx.QueryRow(ctx,
		`UPDATE integration.themes
		    SET esm_authorized = $2,
		        esm_authorized_publisher = CASE WHEN $2 THEN COALESCE(publisher, '') ELSE '' END,
		        esm_authorized_at = CASE WHEN $2 THEN NOW() ELSE NULL END,
		        esm_authorized_by = CASE WHEN $2 THEN $3::bigint ELSE NULL END,
		        esm_render_mode = CASE
		          WHEN $2 AND COALESCE(manifest->'frontend'->>'entry', '') <> '' THEN 'esm'
		          ELSE esm_render_mode
		        END,
		        updated_at = NOW()
		  WHERE id = $1
		  RETURNING id,
		            COALESCE(publisher, ''),
		            esm_authorized,
		            COALESCE(esm_authorized_publisher, ''),
		            esm_authorized_at,
		            esm_authorized_by`,
		themeID, authorized, actorUserID,
	).Scan(&rec.ID, &rec.Publisher, &rec.ESMAuthorized, &rec.ESMAuthorizedPublisher, &rec.ESMAuthorizedAt, &rec.ESMAuthorizedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return ESMAuthRecord{}, theme.ErrThemeNotFound
	}
	if err != nil {
		return ESMAuthRecord{}, err
	}

	detail, _ := json.Marshal(map[string]any{
		"kind":       "theme",
		"authorized": authorized,
		"publisher":  rec.Publisher,
		"reason":     reason,
	})
	action := "theme.esm_revoked"
	if authorized {
		action = "theme.esm_authorized"
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, auth_method, detail)
		 VALUES ($1, 1, $2, $3, 'step_up', $4::jsonb)`,
		actorUserID, action, themeID, string(detail),
	); err != nil {
		return ESMAuthRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return ESMAuthRecord{}, err
	}
	return rec, nil
}
