package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

var appearanceSHA256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

type stepUpUserIDCtxKey struct{}

// WithStepUpUserID attaches the authenticated user ID to ctx for local step-up verification.
func WithStepUpUserID(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, stepUpUserIDCtxKey{}, userID)
}

// NewLocalStepUpVerifier returns a StepUpVerifier that validates tokens issued by AuthHandler.StepUp.
func NewLocalStepUpVerifier() func(ctx context.Context, r *http.Request, stepUpToken string) (string, error) {
	return func(ctx context.Context, _ *http.Request, stepUpToken string) (string, error) {
		uid, _ := ctx.Value(stepUpUserIDCtxKey{}).(int64)
		method, ok := ValidateStepUpToken(uid, stepUpToken)
		if !ok {
			return "", errors.New("invalid or expired step-up token")
		}
		return method, nil
	}
}

// AppearanceHandler serves appearance settings, drafts, publishing,
// safe asset uploads, and legacy brand migration reports.
type AppearanceHandler struct {
	PlatformPool   *db.Pool
	Store          theme.AppearanceStore
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
}

func (h *AppearanceHandler) appearanceStore() theme.AppearanceStore {
	if h == nil {
		return nil
	}
	if h.Store != nil {
		return h.Store
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *AppearanceHandler) platformCtx(c *gin.Context) context.Context {
	return isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
}

func (h *AppearanceHandler) authorizeScope(c *gin.Context, rawScope string, domainID *int64, allowPlatformForSelected bool) (string, *int64, bool) {
	scope := strings.TrimSpace(rawScope)
	if scope == "" {
		scope = theme.ScopePlatform
	}
	access := middleware.GetAdminAccess(c)
	switch scope {
	case theme.ScopePlatform:
		if domainID != nil {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
			return "", nil, false
		}
		// Platform appearance is platform-wide: only super admins and admins whose
		// domain scope is explicitly "all" may change it. Default-deny any other
		// (selected / unknown) scope so a domain admin can never alter it.
		if !allowPlatformForSelected && !adminHasPlatformAppearanceAccess(access) {
			authError(c, http.StatusForbidden, "DOMAIN_SCOPE_DENIED")
			return "", nil, false
		}
		return theme.ScopePlatform, nil, true
	case theme.ScopeDomain:
		if domainID == nil || *domainID <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
			return "", nil, false
		}
		if access != nil && !rbac.DomainAllowed(access.IsSuperAdmin, access.DomainScope, access.AllowedDomainIDs, *domainID) {
			authError(c, http.StatusForbidden, "DOMAIN_SCOPE_DENIED")
			return "", nil, false
		}
		return theme.ScopeDomain, domainID, true
	default:
		authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
		return "", nil, false
	}
}

// adminHasPlatformAppearanceAccess reports whether the admin may change
// platform-wide appearance. A nil access (no RBAC context, e.g. internal
// callers and unit tests) keeps the historical behavior; route-level RBAC
// guards real requests.
func adminHasPlatformAppearanceAccess(access *middleware.AdminAccess) bool {
	if access == nil || access.IsSuperAdmin {
		return true
	}
	return access.DomainScope == "" || access.DomainScope == rbac.DomainScopeAll
}

// GetSettings handles GET /api/v1/console/appearance/settings.
func (h *AppearanceHandler) GetSettings(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	rawScope := strings.TrimSpace(c.Query("scope"))
	var domainIDPtr *int64
	if rawDomainID := strings.TrimSpace(c.Query("domain_id")); rawDomainID != "" {
		parsed, err := strconv.ParseInt(rawDomainID, 10, 64)
		if err != nil || parsed <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
			return
		}
		domainIDPtr = &parsed
	}

	scope, domainID, ok := h.authorizeScope(c, rawScope, domainIDPtr, true)
	if !ok {
		return
	}

	ctx := h.platformCtx(c)
	platformBaseline, err := aStore.GetAppearanceSettings(ctx, theme.ScopePlatform, nil)
	if errors.Is(err, theme.ErrThemeNotFound) {
		platformBaseline = theme.AppearanceSettingsRecord{
			Scope:              theme.ScopePlatform,
			ThemeID:            theme.BuiltinDefaultID,
			UserChoiceThemeIDs: []string{},
		}
	} else if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	var settings theme.AppearanceSettingsRecord
	if scope == theme.ScopePlatform {
		settings = platformBaseline
	} else {
		settings, err = aStore.GetAppearanceSettings(ctx, theme.ScopeDomain, domainID)
		if errors.Is(err, theme.ErrThemeNotFound) {
			settings = theme.AppearanceSettingsRecord{
				Scope:               theme.ScopeDomain,
				DomainID:            domainID,
				UserChoiceInherited: true,
				UserChoiceThemeIDs:  []string{},
			}
		} else if err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
	}

	targetThemeID := theme.BuiltinDefaultID

	platformOptions, err := aStore.GetThemeOptions(ctx, theme.ScopePlatform, nil, targetThemeID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	themeOptions := platformOptions
	if scope == theme.ScopeDomain {
		themeOptions, err = aStore.GetThemeOptions(ctx, theme.ScopeDomain, domainID, targetThemeID)
		if err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
	}

	builtinOpts := theme.BuiltinDefaultOptions()
	variations := theme.BuiltinDefaultStyleVariations()
	var baseTokens []byte
	if b, ok := theme.GetBuiltinTheme(targetThemeID); ok {
		baseTokens = theme.NormalizeThemeTokensJSON(b.TokensJSON)
	} else {
		baseTokens = theme.NormalizeThemeTokensJSON(nil)
	}

	effIdentity := platformBaseline.Identity
	effOptions := theme.MergeThemeOptions(builtinOpts, platformOptions.Options)
	if scope == theme.ScopeDomain {
		effIdentity = theme.MergeSiteIdentity(platformBaseline.Identity, settings.Identity)
		effOptions = theme.MergeThemeOptions(builtinOpts, platformOptions.Options, themeOptions.Options)
	}
	resolvedTokens, activeVariation := theme.MergeAndResolveTokens(baseTokens, variations, effOptions, effIdentity)

	c.JSON(http.StatusOK, gin.H{
		"settings":               settings,
		"platform_baseline":      platformBaseline,
		"theme_options":          themeOptions,
		"platform_options":       platformOptions,
		"tokens":                 resolvedTokens,
		"style_variations":       variations,
		"active_style_variation": activeVariation,
		"effective": gin.H{
			"theme_id":               targetThemeID,
			"identity":               effIdentity,
			"options":                effOptions,
			"tokens":                 resolvedTokens,
			"style_variations":       variations,
			"active_style_variation": activeVariation,
		},
	})
}

func effectiveSettingsThemeID(rec theme.AppearanceSettingsRecord, fallback string) string {
	if rec.DraftThemeID != nil && strings.TrimSpace(*rec.DraftThemeID) != "" {
		return strings.TrimSpace(*rec.DraftThemeID)
	}
	if strings.TrimSpace(rec.ThemeID) != "" {
		return strings.TrimSpace(rec.ThemeID)
	}
	return fallback
}

// SaveDraft handles PUT /api/v1/console/appearance/draft.
func (h *AppearanceHandler) SaveDraft(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	var req struct {
		Scope              string                     `json:"scope"`
		DomainID           *int64                     `json:"domain_id"`
		ThemeID            *string                    `json:"theme_id"`
		IdentityDraft      *theme.SiteIdentity        `json:"identity_draft"`
		OptionsDraft       *theme.ThemeOptionsPayload `json:"options_draft"`
		UserChoiceEnabled  *bool                      `json:"user_choice_enabled"`
		InheritUserChoice  bool                       `json:"inherit_user_choice"`
		UserChoiceThemeIDs []string                   `json:"user_choice_theme_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	scope, domainID, ok := h.authorizeScope(c, req.Scope, req.DomainID, false)
	if !ok {
		return
	}

	if req.InheritUserChoice && (scope != theme.ScopeDomain || req.UserChoiceEnabled != nil || req.UserChoiceThemeIDs != nil) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ctx := h.platformCtx(c)

	var draftThemeID *string
	if req.ThemeID != nil {
		trimmed := theme.NormalizeThemeID(strings.TrimSpace(*req.ThemeID))
		if trimmed != "" {
			if trimmed == theme.BuiltinHighContrastID {
				authError(c, http.StatusConflict, "THEME_INCOMPATIBLE")
				return
			}
			if trimmed != theme.BuiltinDefaultID {
				authError(c, http.StatusBadRequest, "THEME_NOT_FOUND")
				return
			}
			draftThemeID = &trimmed
		}
	}

	if req.UserChoiceThemeIDs != nil {
		cleaned := make([]string, 0, len(req.UserChoiceThemeIDs))
		for _, id := range req.UserChoiceThemeIDs {
			tid := theme.NormalizeThemeID(strings.TrimSpace(id))
			if tid == "" {
				continue
			}
			if !theme.IsBuiltinThemeID(tid) {
				authError(c, http.StatusBadRequest, "INVALID_USER_CHOICE_THEME")
				return
			}
			if !slices.Contains(cleaned, tid) {
				cleaned = append(cleaned, tid)
			}
		}
		req.UserChoiceThemeIDs = cleaned
	}

	var validatedIdentity *theme.SiteIdentity
	if req.IdentityDraft != nil {
		cleanID, err := theme.ValidateSiteIdentity(*req.IdentityDraft)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE")
			return
		}
		validatedIdentity = &cleanID
	}

	var validatedOpts *theme.ThemeOptionsPayload
	if req.OptionsDraft != nil {
		// Retired pre-v3 layout controls never enter a newly saved appearance draft.
		req.OptionsDraft.Layout = theme.ThemeLayoutOptions{}
		cleanOpts, err := theme.ValidateThemeOptions(*req.OptionsDraft)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE")
			return
		}
		validatedOpts = &cleanOpts
	}

	saved, err := aStore.SaveAppearanceDraft(ctx, scope, domainID, draftThemeID, validatedIdentity, req.UserChoiceEnabled, req.UserChoiceThemeIDs, req.InheritUserChoice)
	if err != nil {
		if errors.Is(err, theme.ErrInvalidAppearance) || errors.Is(err, theme.ErrInvalidScope) {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE")
			return
		}
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	var savedOpts *theme.ThemeOptionsRecord
	if validatedOpts != nil {
		optThemeID := effectiveSettingsThemeID(saved, theme.BuiltinDefaultID)
		optsRec, err := aStore.SaveThemeOptionsDraft(ctx, scope, domainID, optThemeID, *validatedOpts)
		if err != nil {
			if errors.Is(err, theme.ErrInvalidAppearance) {
				authError(c, http.StatusBadRequest, "INVALID_APPEARANCE")
				return
			}
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		savedOpts = &optsRec
	}

	resp := gin.H{"settings": saved}
	if savedOpts != nil {
		resp["theme_options"] = savedOpts
	}
	c.JSON(http.StatusOK, resp)
}

// Publish handles POST /api/v1/console/appearance/publish.
func (h *AppearanceHandler) Publish(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	var req struct {
		Scope            string `json:"scope"`
		DomainID         *int64 `json:"domain_id"`
		ExpectedRevision int64  `json:"expected_revision"`
		StepUpToken      string `json:"step_up_token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	scope, domainID, ok := h.authorizeScope(c, req.Scope, req.DomainID, false)
	if !ok {
		return
	}

	ctx := h.platformCtx(c)
	actorUserID, _ := middleware.GetUserID(c)
	if h.stepUpSupplied(c, req.StepUpToken) {
		if !h.verifyStepUp(c, actorUserID, req.StepUpToken) {
			return
		}
	}

	published, err := aStore.PublishAppearance(ctx, scope, domainID, req.ExpectedRevision, actorUserID)
	if errors.Is(err, theme.ErrRevisionConflict) {
		authError(c, http.StatusConflict, "APPEARANCE_REVISION_CONFLICT")
		return
	}
	if errors.Is(err, theme.ErrThemeNotFound) {
		authError(c, http.StatusNotFound, "APPEARANCE_SETTINGS_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{"settings": published})
}

func (h *AppearanceHandler) stepUpSupplied(c *gin.Context, bodyToken string) bool {
	return strings.TrimSpace(bodyToken) != "" ||
		strings.TrimSpace(c.GetHeader("X-UrMail-Step-Up")) != "" ||
		strings.TrimSpace(c.GetHeader("X-Step-Up-Token")) != ""
}

// verifyStepUp validates the Step-Up token from the request body or the
// X-UrMail-Step-Up / X-Step-Up-Token headers. It fails closed: a missing
// verifier or token denies the request.
func (h *AppearanceHandler) verifyStepUp(c *gin.Context, actorID int64, bodyToken string) bool {
	tok := strings.TrimSpace(bodyToken)
	if tok == "" {
		tok = strings.TrimSpace(c.GetHeader("X-UrMail-Step-Up"))
	}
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

// DiscardDraft handles POST /api/v1/console/appearance/discard.
func (h *AppearanceHandler) DiscardDraft(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	var req struct {
		Scope    string `json:"scope"`
		DomainID *int64 `json:"domain_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	scope, domainID, ok := h.authorizeScope(c, req.Scope, req.DomainID, false)
	if !ok {
		return
	}

	rec, err := aStore.DiscardAppearanceDraft(h.platformCtx(c), scope, domainID)
	if errors.Is(err, theme.ErrThemeNotFound) {
		authError(c, http.StatusNotFound, "APPEARANCE_SETTINGS_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"settings": rec})
}

// ResetInheritance handles POST /api/v1/console/appearance/reset-inheritance.
func (h *AppearanceHandler) ResetInheritance(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	var req struct {
		DomainID int64    `json:"domain_id"`
		Keys     []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.DomainID <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
		return
	}

	access := middleware.GetAdminAccess(c)
	if access != nil && !rbac.DomainAllowed(access.IsSuperAdmin, access.DomainScope, access.AllowedDomainIDs, req.DomainID) {
		authError(c, http.StatusForbidden, "DOMAIN_SCOPE_DENIED")
		return
	}

	if err := aStore.ResetDomainInheritance(h.platformCtx(c), req.DomainID, req.Keys); err != nil {
		if errors.Is(err, theme.ErrInvalidScope) {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
			return
		}
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// UploadAsset handles POST /api/v1/console/appearance/assets.
func (h *AppearanceHandler) UploadAsset(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	const maxMultipartOverhead = 64 << 10
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, theme.MaxAppearanceAssetBytes+maxMultipartOverhead)

	fh, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			authError(c, http.StatusRequestEntityTooLarge, "ASSET_TOO_LARGE")
			return
		}
		authError(c, http.StatusBadRequest, "INVALID_ASSET_UPLOAD")
		return
	}

	f, err := fh.Open()
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_ASSET_UPLOAD")
		return
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, theme.MaxAppearanceAssetBytes+1))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_ASSET_UPLOAD")
		return
	}

	shaHex, mimeType, err := theme.ValidateAppearanceAsset(raw)
	if errors.Is(err, theme.ErrAssetTooLarge) {
		authError(c, http.StatusRequestEntityTooLarge, "ASSET_TOO_LARGE")
		return
	}
	if errors.Is(err, theme.ErrUnsupportedAsset) {
		authError(c, http.StatusBadRequest, "UNSUPPORTED_ASSET")
		return
	}
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_ASSET_UPLOAD")
		return
	}

	var createdBy *int64
	if uid, ok := middleware.GetUserID(c); ok && uid > 0 {
		createdBy = &uid
	}

	saved, err := aStore.SaveAppearanceAsset(h.platformCtx(c), theme.AppearanceAssetRecord{
		SHA256:    shaHex,
		MIME:      mimeType,
		SizeBytes: len(raw),
		Bytes:     raw,
		CreatedBy: createdBy,
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"sha256":     saved.SHA256,
		"mime":       saved.MIME,
		"size_bytes": saved.SizeBytes,
		"url":        "/api/v1/appearance/assets/" + saved.SHA256,
	})
}

// GetAsset handles GET /api/v1/appearance/assets/:sha256.
func (h *AppearanceHandler) GetAsset(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	shaHex := strings.ToLower(strings.TrimSpace(c.Param("sha256")))
	if !appearanceSHA256HexRe.MatchString(shaHex) {
		authError(c, http.StatusBadRequest, "INVALID_ASSET_HASH")
		return
	}

	asset, err := aStore.GetAppearanceAsset(h.platformCtx(c), shaHex)
	if errors.Is(err, theme.ErrAssetRecordMissing) {
		authError(c, http.StatusNotFound, "ASSET_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}

	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Data(http.StatusOK, asset.MIME, asset.Bytes)
}

// ListMigrationReports handles GET /api/v1/console/appearance/migration-reports.
func (h *AppearanceHandler) ListMigrationReports(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}

	reports, err := aStore.ListAppearanceMigrationReports(h.platformCtx(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if reports == nil {
		reports = []theme.AppearanceMigrationReport{}
	}
	c.JSON(http.StatusOK, gin.H{"reports": reports})
}

// DismissMigrationReport handles DELETE /api/v1/console/appearance/migration-reports
// and DELETE /api/v1/console/appearance/migration-reports/:id.
func (h *AppearanceHandler) DismissMigrationReport(c *gin.Context) {
	aStore := h.appearanceStore()
	if aStore == nil {
		authError(c, http.StatusServiceUnavailable, "APPEARANCE_STORE_UNAVAILABLE")
		return
	}
	if access := middleware.GetAdminAccess(c); !adminHasPlatformAppearanceAccess(access) {
		authError(c, http.StatusForbidden, "DOMAIN_SCOPE_DENIED")
		return
	}

	var id int64
	if raw := strings.TrimSpace(c.Param("id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE")
			return
		}
		id = parsed
	}

	if err := aStore.DeleteAppearanceMigrationReport(h.platformCtx(c), id); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"dismissed": true})
}
