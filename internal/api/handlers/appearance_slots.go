package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// AppearanceSlotsPluginStore abstracts plugin listing and domain-scope filtering for slot mapping.
type AppearanceSlotsPluginStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
}

// AppearanceSlotPluginEntry describes a plugin UI slot binding under a supported theme slot.
type AppearanceSlotPluginEntry struct {
	PluginID   string `json:"plugin_id"`
	PluginName string `json:"plugin_name"`
	Version    string `json:"version"`
	SlotID     string `json:"slot_id,omitempty"`
	Slot       string `json:"slot"`
	Kind       string `json:"kind,omitempty"`
	LabelKey   string `json:"label_key,omitempty"`
	TitleKey   string `json:"title_key,omitempty"`
	Icon       string `json:"icon,omitempty"`
	Path       string `json:"path,omitempty"`
	IframeURL  string `json:"iframe_url,omitempty"`
}

// AppearanceSlotsHandler serves GET /api/v1/console/appearance/slots.
type AppearanceSlotsHandler struct {
	PlatformPool    *db.Pool
	ThemeStore      theme.Store
	AppearanceStore theme.AppearanceStore
	PluginStore     AppearanceSlotsPluginStore
}

func (h *AppearanceSlotsHandler) themeStore() theme.Store {
	if h != nil && h.ThemeStore != nil {
		return h.ThemeStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *AppearanceSlotsHandler) appearanceStore() theme.AppearanceStore {
	if h != nil && h.AppearanceStore != nil {
		return h.AppearanceStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *AppearanceSlotsHandler) pluginStore() AppearanceSlotsPluginStore {
	if h != nil && h.PluginStore != nil {
		return h.PluginStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

// GetSlots handles GET /api/v1/console/appearance/slots.
// It returns the active theme's supported_ui_slots mapped to installed and enabled
// plugins declaring each slot.
func (h *AppearanceSlotsHandler) GetSlots(c *gin.Context) {
	var domainID *int64
	if rawDomainID := strings.TrimSpace(c.Query("domain_id")); rawDomainID != "" {
		parsed, err := strconv.ParseInt(rawDomainID, 10, 64)
		if err != nil || parsed <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_APPEARANCE_SCOPE")
			return
		}
		domainID = &parsed
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})

	activeThemeID := theme.BuiltinVellumID
	if aStore := h.appearanceStore(); aStore != nil {
		if base, err := aStore.GetAppearanceSettings(ctx, theme.ScopePlatform, nil); err == nil && strings.TrimSpace(base.ThemeID) != "" {
			activeThemeID = strings.TrimSpace(base.ThemeID)
		} else if err != nil && !errors.Is(err, theme.ErrThemeNotFound) {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		if domainID != nil {
			if dom, err := aStore.GetAppearanceSettings(ctx, theme.ScopeDomain, domainID); err == nil && strings.TrimSpace(dom.ThemeID) != "" {
				activeThemeID = strings.TrimSpace(dom.ThemeID)
			} else if err != nil && !errors.Is(err, theme.ErrThemeNotFound) {
				authError(c, http.StatusInternalServerError, "DB_ERROR")
				return
			}
		}
	}

	var supportedSlots []string
	var declaredRegions []theme.ThemeRegionManifest
	if tStore := h.themeStore(); tStore != nil {
		tRec, err := tStore.GetTheme(ctx, activeThemeID)
		switch {
		case err == nil:
			supportedSlots = slices.Clone(tRec.Manifest.SupportedUISlots)
			declaredRegions = slices.Clone(tRec.Manifest.Regions)
		case errors.Is(err, theme.ErrThemeNotFound) && theme.IsBuiltinThemeID(activeThemeID):
			supportedSlots = slices.Clone(theme.BuiltinVellumManifest().SupportedUISlots)
		case !errors.Is(err, theme.ErrThemeNotFound):
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
	} else if theme.IsBuiltinThemeID(activeThemeID) {
		supportedSlots = slices.Clone(theme.BuiltinVellumManifest().SupportedUISlots)
	}
	if supportedSlots == nil {
		supportedSlots = []string{}
	}
	if declaredRegions == nil {
		declaredRegions = []theme.ThemeRegionManifest{}
	}

	slotsMap := make(map[string][]AppearanceSlotPluginEntry, len(supportedSlots))
	for _, slot := range supportedSlots {
		slotsMap[slot] = []AppearanceSlotPluginEntry{}
	}
	for _, reg := range declaredRegions {
		if reg.ID != "" {
			if _, ok := slotsMap[reg.ID]; !ok {
				slotsMap[reg.ID] = []AppearanceSlotPluginEntry{}
			}
		}
	}

	if pStore := h.pluginStore(); pStore != nil {
		records, err := pStore.ListPlugins(ctx)
		if err != nil {
			authError(c, http.StatusInternalServerError, "DB_ERROR")
			return
		}
		for _, rec := range records {
			if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
				continue
			}
			if domainID != nil {
				allowed, allowErr := pStore.IsPluginAllowedForDomain(ctx, rec.ID, *domainID)
				if allowErr != nil || !allowed {
					continue
				}
			}
			pluginName := strings.TrimSpace(rec.Manifest.Name)
			if pluginName == "" {
				pluginName = rec.ID
			}
			for _, uiSlot := range rec.Manifest.UISlots {
				if len(slotsMap) > 0 {
					if _, supported := slotsMap[uiSlot.Slot]; !supported {
						continue
					}
				}
				slotsMap[uiSlot.Slot] = append(slotsMap[uiSlot.Slot], AppearanceSlotPluginEntry{
					PluginID:   rec.ID,
					PluginName: pluginName,
					Version:    rec.Version,
					SlotID:     uiSlot.ID,
					Slot:       uiSlot.Slot,
					Kind:       uiSlot.Kind,
					LabelKey:   uiSlot.LabelKey,
					TitleKey:   uiSlot.TitleKey,
					Icon:       uiSlot.Icon,
					Path:       uiSlot.Path,
					IframeURL:  uiSlot.IframeURL,
				})
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"theme_id":           activeThemeID,
		"supported_ui_slots": supportedSlots,
		"regions":            declaredRegions,
		"slots":              slotsMap,
	})
}
