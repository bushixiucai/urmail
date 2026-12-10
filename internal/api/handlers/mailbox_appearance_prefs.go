package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

const (
	mailboxAppearancePrefsKey = "appearance"
	maxHomeWidgetConfigBytes  = 8 * 1024
)

var structuralAppearanceKeys = map[string]bool{
	"sidebar":             true,
	"list_row":            true,
	"reading_pane":        true,
	"compose":             true,
	"topbar":              true,
	"radius":              true,
	"font_stack":          true,
	"layout":              true,
	"login_background":    true,
	"login_tagline":       true,
	"identity":            true,
	"site_name":           true,
	"logo_url":            true,
	"favicon_url":         true,
	"primary_color_light": true,
	"primary_color_dark":  true,
	"color_mode_default":  true,
	"color_mode_locked":   true,
	"density_default":     true,
	"custom":              true,
}

var allowedAppearancePrefKeys = map[string]bool{
	"theme_id":             true,
	"supplement_theme_ids": true,
	"theme_mode":           true,
	"density":              true,
	"split_mode":           true,
	"mail_paper_light":     true,
	"sidebar_mode":         true,
	"pinned_apps":          true,
	"hidden_core_apps":     true,
	"home_widgets":         true,
}

// WorkspaceHomeWidgetPref configures a single workspace home widget for a mailbox.
type WorkspaceHomeWidgetPref struct {
	ID      string         `json:"id"`
	Enabled bool           `json:"enabled"`
	Order   int            `json:"order"`
	Size    string         `json:"size,omitempty"`
	Config  map[string]any `json:"config,omitempty"`
}

// MailboxAppearancePrefs extends theme.UserAppearancePrefs with workspace shell preferences.
type MailboxAppearancePrefs struct {
	theme.UserAppearancePrefs
	SidebarMode    string                    `json:"sidebar_mode,omitempty"`
	PinnedApps     []string                  `json:"pinned_apps,omitempty"`
	HiddenCoreApps []string                  `json:"hidden_core_apps,omitempty"`
	HomeWidgets    []WorkspaceHomeWidgetPref `json:"home_widgets,omitempty"`
}

// MailboxAppearancePrefsHandler serves per-mailbox non-structural appearance preferences
// synced via mailbox_settings.preferences["appearance"].
type MailboxAppearancePrefsHandler struct {
	PlatformPool    *db.Pool
	SettingsStore   MailboxSelfSettingsStore
	Themes          *theme.Service
	ThemeStore      theme.Store
	AppearanceStore theme.AppearanceStore
	DomainResolver  ThemeDomainResolver
	CoreVersion     string
}

func (h *MailboxAppearancePrefsHandler) settingsStore() MailboxSelfSettingsStore {
	if h == nil {
		return nil
	}
	if h.SettingsStore != nil {
		return h.SettingsStore
	}
	if h.PlatformPool != nil {
		return StoreMailboxSelfSettings{Pool: h.PlatformPool}
	}
	return nil
}

func (h *MailboxAppearancePrefsHandler) appearanceStore() theme.AppearanceStore {
	if h == nil {
		return nil
	}
	if h.AppearanceStore != nil {
		return h.AppearanceStore
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *MailboxAppearancePrefsHandler) themeServiceAndStore() (*theme.Service, theme.Store) {
	if h == nil {
		return nil, nil
	}
	tStore := h.ThemeStore
	if tStore == nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		tStore = theme.NewPGStore(h.PlatformPool.Pool)
	}
	tSvc := h.Themes
	if tSvc == nil && tStore != nil {
		tSvc = theme.NewService(tStore)
		if strings.TrimSpace(h.CoreVersion) != "" {
			tSvc.SetCoreVersion(h.CoreVersion)
		}
	}
	return tSvc, tStore
}

func (h *MailboxAppearancePrefsHandler) domainResolver() ThemeDomainResolver {
	if h != nil && h.DomainResolver != nil {
		return h.DomainResolver
	}
	var pool *db.Pool
	if h != nil {
		pool = h.PlatformPool
	}
	return &pgThemeDomainResolver{pool: pool}
}

// Get handles GET /api/v1/mailbox/preferences/appearance.
func (h *MailboxAppearancePrefsHandler) Get(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	sStore := h.settingsStore()
	if sStore == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	settings, err := sStore.Settings(c.Request.Context(), sess.TenantID, sess.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	prefs := extractMailboxAppearancePrefs(settings.Preferences)
	c.JSON(http.StatusOK, gin.H{
		"preferences": prefs,
		"version":     settings.Version,
	})
}

// Put handles PUT /api/v1/mailbox/preferences/appearance.
func (h *MailboxAppearancePrefsHandler) Put(c *gin.Context) {
	h.savePreferences(c, false)
}

// Patch handles PATCH /api/v1/mailbox/preferences/appearance.
func (h *MailboxAppearancePrefsHandler) Patch(c *gin.Context) {
	h.savePreferences(c, true)
}

func (h *MailboxAppearancePrefsHandler) savePreferences(c *gin.Context, mergeExisting bool) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	sStore := h.settingsStore()
	if sStore == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	var rawBody map[string]json.RawMessage
	if err := c.ShouldBindJSON(&rawBody); err != nil || rawBody == nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	for key := range rawBody {
		if structuralAppearanceKeys[key] {
			authError(c, http.StatusBadRequest, "APPEARANCE_STRUCTURAL_OVERRIDE_FORBIDDEN")
			return
		}
		if !allowedAppearancePrefKeys[key] {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}

	var base MailboxAppearancePrefs
	if mergeExisting {
		existing, err := sStore.Settings(c.Request.Context(), sess.TenantID, sess.MailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		base = extractMailboxAppearancePrefs(existing.Preferences)
	}

	prefs, ok := parseMailboxAppearancePrefs(rawBody, base, mergeExisting)
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, _, _ := h.domainResolver().ResolveMailboxDomain(ctx, sess.MailboxID, sess.Address)
	aStore := h.appearanceStore()
	tSvc, _ := h.themeServiceAndStore()

	_, ucEnabled, ucThemeIDs := resolveAppearanceConfig(ctx, aStore, domainID)

	_, updatingBase := rawBody["theme_id"]
	usePreferredBase := false
	if prefs.ThemeID != "" {
		if !ucEnabled || !slices.Contains(normalizeThemeIDList(ucThemeIDs), prefs.ThemeID) {
			if updatingBase {
				authError(c, http.StatusForbidden, "APPEARANCE_USER_CHOICE_FORBIDDEN")
				return
			}
		} else {
			rec, valid := resolveCompatibleThemeRecord(ctx, tSvc, prefs.ThemeID)
			usePreferredBase = valid && rec.Manifest.Class != theme.ThemeClassSupplement
		}
		if updatingBase && !usePreferredBase {
			authError(c, http.StatusForbidden, "APPEARANCE_USER_CHOICE_FORBIDDEN")
			return
		}
	}
	if _, updating := rawBody["supplement_theme_ids"]; updating {
		allowed := resolveAllowedThemeSupplements(ctx, tSvc, ucThemeIDs)
		for _, id := range prefs.SupplementThemeIDs {
			if !slices.ContainsFunc(allowed, func(item UserChoiceThemeItem) bool { return item.ID == id }) {
				authError(c, http.StatusForbidden, "APPEARANCE_USER_CHOICE_FORBIDDEN")
				return
			}
		}
	}

	effectiveThemeID := ""
	if usePreferredBase {
		effectiveThemeID = prefs.ThemeID
	}
	if effectiveThemeID == "" {
		if tSvc != nil {
			if resolved, err := tSvc.ResolveThemeForDomain(ctx, domainID, false); err == nil && resolved.ID != "" {
				effectiveThemeID = resolved.ID
			}
		}
		if effectiveThemeID == "" {
			effectiveThemeID = theme.BuiltinDefaultID
		}
	}

	options := resolveThemeOptions(ctx, aStore, domainID, effectiveThemeID)
	if options.ColorModeLocked != nil && *options.ColorModeLocked &&
		prefs.ThemeMode != "" && prefs.ThemeMode != options.ColorModeDefault {
		authError(c, http.StatusForbidden, "APPEARANCE_COLOR_MODE_LOCKED")
		return
	}

	nextVersion, err := h.saveAppearancePrefs(c.Request.Context(), sStore, sess.TenantID, sess.MailboxID, prefs)
	if errors.Is(err, ErrSettingsConflict) {
		authError(c, http.StatusConflict, "MAILBOX_SETTINGS_VERSION_CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"preferences": prefs,
		"version":     nextVersion,
	})
}

func (h *MailboxAppearancePrefsHandler) saveAppearancePrefs(
	ctx context.Context,
	sStore MailboxSelfSettingsStore,
	tenantID, mailboxID int64,
	prefs MailboxAppearancePrefs,
) (int64, error) {
	for attempt := 0; attempt < 2; attempt++ {
		existing, err := sStore.Settings(ctx, tenantID, mailboxID)
		if err != nil {
			return 0, err
		}
		merged, err := mergeAppearancePrefsIntoJSON(existing.Preferences, prefs)
		if err != nil {
			return 0, err
		}
		nextVersion, saveErr := sStore.SaveSettings(ctx, MailboxSettingsSave{
			TenantID:         tenantID,
			MailboxID:        mailboxID,
			DisplayName:      existing.DisplayName,
			SignatureText:    existing.SignatureText,
			SignatureHTML:    existing.SignatureHTML,
			Preferences:      merged,
			IdentityProfiles: existing.IdentityProfiles,
			ExpectedVersion:  existing.Version,
		})
		if errors.Is(saveErr, ErrSettingsConflict) && attempt == 0 {
			continue
		}
		return nextVersion, saveErr
	}
	return 0, ErrSettingsConflict
}

func parseMailboxAppearancePrefs(rawBody map[string]json.RawMessage, base MailboxAppearancePrefs, clearOnNull bool) (MailboxAppearancePrefs, bool) {
	prefs := base
	if raw, exists := rawBody["supplement_theme_ids"]; exists {
		var ids []string
		if json.Unmarshal(raw, &ids) != nil || len(ids) > 16 {
			return MailboxAppearancePrefs{}, false
		}
		prefs.SupplementThemeIDs = make([]string, 0, len(ids))
		for _, id := range ids {
			id = theme.NormalizeThemeID(id)
			if id == "" || len(id) > 64 {
				return MailboxAppearancePrefs{}, false
			}
			if !slices.Contains(prefs.SupplementThemeIDs, id) {
				prefs.SupplementThemeIDs = append(prefs.SupplementThemeIDs, id)
			}
		}
	}
	if raw, ok := rawBody["theme_id"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.ThemeID = ""
			}
		} else {
			var val string
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			prefs.ThemeID = theme.NormalizeThemeID(strings.TrimSpace(val))
		}
	}
	if raw, ok := rawBody["theme_mode"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.ThemeMode = ""
			}
		} else {
			var val string
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			val = strings.TrimSpace(val)
			if val != "" && !slices.Contains([]string{"light", "dark", "system"}, val) {
				return MailboxAppearancePrefs{}, false
			}
			prefs.ThemeMode = val
		}
	}
	if raw, ok := rawBody["density"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.Density = ""
			}
		} else {
			var val string
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			val = strings.TrimSpace(val)
			if val != "" && !slices.Contains([]string{"compact", "comfortable", "list_only"}, val) {
				return MailboxAppearancePrefs{}, false
			}
			prefs.Density = val
		}
	}
	if raw, ok := rawBody["split_mode"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.SplitMode = ""
			}
		} else {
			var val string
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			val = strings.TrimSpace(val)
			if val != "" && !slices.Contains([]string{"vertical", "horizontal", "none"}, val) {
				return MailboxAppearancePrefs{}, false
			}
			prefs.SplitMode = val
		}
	}
	if raw, ok := rawBody["mail_paper_light"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.MailPaperLight = nil
			}
		} else {
			var val bool
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			prefs.MailPaperLight = &val
		}
	}
	if raw, ok := rawBody["sidebar_mode"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.SidebarMode = ""
			}
		} else {
			var val string
			if json.Unmarshal(raw, &val) != nil {
				return MailboxAppearancePrefs{}, false
			}
			val = strings.TrimSpace(val)
			if val != "" && !slices.Contains([]string{"rail", "expanded"}, val) {
				return MailboxAppearancePrefs{}, false
			}
			prefs.SidebarMode = val
		}
	}
	if raw, ok := rawBody["pinned_apps"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.PinnedApps = nil
			}
		} else {
			var list []string
			if json.Unmarshal(raw, &list) != nil || len(list) > 50 {
				return MailboxAppearancePrefs{}, false
			}
			seen := make(map[string]struct{}, len(list))
			cleaned := make([]string, 0, len(list))
			for _, item := range list {
				id := strings.TrimSpace(item)
				if id == "" || len(id) > 64 {
					return MailboxAppearancePrefs{}, false
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				cleaned = append(cleaned, id)
			}
			prefs.PinnedApps = cleaned
		}
	}
	if raw, ok := rawBody["hidden_core_apps"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.HiddenCoreApps = nil
			}
		} else {
			var list []string
			if json.Unmarshal(raw, &list) != nil || len(list) > 16 {
				return MailboxAppearancePrefs{}, false
			}
			seen := make(map[string]struct{}, len(list))
			cleaned := make([]string, 0, len(list))
			for _, item := range list {
				id := strings.TrimSpace(item)
				if id == "" || len(id) > 32 {
					return MailboxAppearancePrefs{}, false
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				cleaned = append(cleaned, id)
			}
			prefs.HiddenCoreApps = cleaned
		}
	}
	if raw, ok := rawBody["home_widgets"]; ok {
		if isNullJSON(raw) {
			if clearOnNull {
				prefs.HomeWidgets = nil
			}
		} else {
			var widgets []WorkspaceHomeWidgetPref
			if json.Unmarshal(raw, &widgets) != nil || len(widgets) > 50 {
				return MailboxAppearancePrefs{}, false
			}
			seen := make(map[string]struct{}, len(widgets))
			cleaned := make([]WorkspaceHomeWidgetPref, 0, len(widgets))
			for _, w := range widgets {
				id := strings.TrimSpace(w.ID)
				if id == "" || len(id) > 64 {
					return MailboxAppearancePrefs{}, false
				}
				if _, dup := seen[id]; dup {
					return MailboxAppearancePrefs{}, false
				}
				size := strings.TrimSpace(w.Size)
				if size != "" && size != "1x1" && size != "2x1" {
					return MailboxAppearancePrefs{}, false
				}
				if w.Config != nil {
					cfgBytes, err := json.Marshal(w.Config)
					if err != nil || len(cfgBytes) > maxHomeWidgetConfigBytes {
						return MailboxAppearancePrefs{}, false
					}
				}
				seen[id] = struct{}{}
				cleaned = append(cleaned, WorkspaceHomeWidgetPref{
					ID:      id,
					Enabled: w.Enabled,
					Order:   w.Order,
					Size:    size,
					Config:  w.Config,
				})
			}
			prefs.HomeWidgets = cleaned
		}
	}
	return prefs, true
}

func isNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func extractMailboxAppearancePrefs(raw json.RawMessage) MailboxAppearancePrefs {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return MailboxAppearancePrefs{}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(trimmed, &obj) != nil || obj == nil {
		return MailboxAppearancePrefs{}
	}
	appRaw, ok := obj[mailboxAppearancePrefsKey]
	if !ok || isNullJSON(appRaw) {
		return MailboxAppearancePrefs{}
	}
	var prefs MailboxAppearancePrefs
	if json.Unmarshal(appRaw, &prefs) != nil {
		return MailboxAppearancePrefs{}
	}
	return prefs
}

func mergeAppearancePrefsIntoJSON(existingRaw json.RawMessage, prefs MailboxAppearancePrefs) (json.RawMessage, error) {
	prefsMap := make(map[string]json.RawMessage)
	if trimmed := bytes.TrimSpace(existingRaw); len(trimmed) > 0 {
		var existing map[string]json.RawMessage
		if json.Unmarshal(trimmed, &existing) == nil && existing != nil {
			prefsMap = existing
		}
	}
	appBytes, err := json.Marshal(prefs)
	if err != nil {
		return nil, err
	}
	prefsMap[mailboxAppearancePrefsKey] = appBytes
	return json.Marshal(prefsMap)
}
