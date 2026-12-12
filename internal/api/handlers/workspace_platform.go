package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// WorkspaceProviderCaller sends mailbox-scoped requests to the plugin host.
type WorkspaceProviderCaller interface {
	Call(context.Context, string, plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

// WorkspacePlatformHandler serves workspace notifications, search and application capabilities.
type WorkspacePlatformHandler struct {
	recovery     recoveryHolder
	badges       badgeGuard
	PlatformPool *db.Pool
	Native       *MailboxNativeHandler
	Directory    *org.Service
	Provider     WorkspaceProviderCaller
	Access       workspace.MemberAppAccess
	// Collections 为声明式集合（core:collections@1）的统一搜索来源；为空时按 PlatformPool 惰性构造。
	Collections *collectionsvc.Service
	// InstalledApps 覆盖已安装应用的读取（测试与无库环境使用）；为空时读取平台库。
	InstalledApps func(context.Context) ([]plugin.PluginRecord, error)
	// Sync 为可写来源链路 API（M5 T2）；非空时 GET /workspace/dav-sources 的每个来源追加 sync 块。
	Sync *WorkspaceSyncHandler
}

// RegisterMemberRoutes registers the member-facing platform routes.
func (h *WorkspacePlatformHandler) RegisterMemberRoutes(r gin.IRouter) {
	r.GET("/workspace/widgets", h.listWidgets)
	r.GET("/workspace/widgets/:plugin_id/:widget", h.readWidget)
	r.GET("/workspace/ui-actions", h.listUIActions)
	r.POST("/workspace/ui-actions/:plugin_id/:action", h.invokeUIAction)
	r.POST("/workspace/ui-actions/:plugin_id/:action/badges", h.listUIBadges)
	r.POST("/workspace/search", h.Search)
	r.GET("/capabilities", h.Capabilities)
	r.GET("/workspace/notifications", h.ListNotifications)
	r.PATCH("/workspace/notifications/:id/read", h.MarkRead)
	r.GET("/workspace/notifications/preferences", h.Preferences)
	r.PUT("/workspace/notifications/preferences", h.SetPreference)
}

func (h *WorkspacePlatformHandler) access() workspace.MemberAppAccess {
	if h.Access != nil {
		return h.Access
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
}

func (h *WorkspacePlatformHandler) notifications() workspace.Notifications {
	return workspace.Notifications{Pool: h.PlatformPool, Access: h.access()}
}

func platformRequestContext(c *gin.Context) context.Context {
	return isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
}

// ListNotifications returns notifications visible to the authenticated mailbox.
func (h *WorkspacePlatformHandler) ListNotifications(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	limit, err := strconv.ParseInt(c.DefaultQuery("limit", "30"), 10, 32)
	before, e := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	unread, ue := strconv.ParseBool(c.DefaultQuery("unread", "false"))
	if err != nil || e != nil || ue != nil {
		writeWorkspaceError(c, workspace.ErrInvalidInput)
		return
	}
	items, err := h.notifications().List(platformRequestContext(c), sess.TenantID, sess.MailboxID, before, int32(limit), unread)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// MarkRead marks the requested notification as read.
func (h *WorkspacePlatformHandler) MarkRead(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		writeWorkspaceError(c, workspace.ErrInvalidInput)
		return
	}
	if err := h.notifications().MarkRead(platformRequestContext(c), sess.TenantID, sess.MailboxID, id); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Preferences returns the notification preferences available to the member.
func (h *WorkspacePlatformHandler) Preferences(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	prefs, err := h.notifications().Preferences(platformRequestContext(c), sess.TenantID, sess.MailboxID)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": prefs})
}

// SetPreference updates a single notification channel preference.
func (h *WorkspacePlatformHandler) SetPreference(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	var body struct {
		Source  string `json:"source_app"`
		Type    string `json:"type_id"`
		Channel string `json:"channel"`
		Enabled *bool  `json:"enabled"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Enabled == nil {
		writeWorkspaceError(c, workspace.ErrInvalidInput)
		return
	}
	if err := h.notifications().SetPreference(platformRequestContext(c), sess.TenantID, sess.MailboxID, body.Source, body.Type, body.Channel, *body.Enabled); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListNotificationPolicies lists notification policies for the administrator.
func (h *WorkspacePlatformHandler) ListNotificationPolicies(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	ctx := platformRequestContext(c)
	records, err := h.installed(ctx)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	declared := map[[2]string]bool{}
	for _, rec := range records {
		if !rec.ApprovedByOperator || rec.Manifest.Providers == nil {
			continue
		}
		for _, source := range rec.Manifest.Providers.NotificationSources {
			id := "plugin:" + rec.ID
			declared[[2]string{id, source.Type}] = true
			err := store.New(h.PlatformPool).WorkspaceRegisterNotificationType(ctx, store.WorkspaceRegisterNotificationTypeParams{SourceApp: id, TypeID: source.Type, DefaultInapp: slices.Contains(source.DefaultChannels, "inapp")})
			if err != nil {
				writeWorkspaceError(c, err)
				return
			}
		}
	}
	rows, err := h.PlatformPool.Query(ctx, `SELECT source_app,type_id,default_inapp,mandatory_inapp FROM workspace.notification_types ORDER BY source_app,type_id`)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	defer rows.Close()
	policies := []store.WorkspaceNotificationTypes{}
	for rows.Next() {
		var item store.WorkspaceNotificationTypes
		if err := rows.Scan(&item.SourceApp, &item.TypeID, &item.DefaultInapp, &item.MandatoryInapp); err != nil {
			writeWorkspaceError(c, err)
			return
		}
		if !strings.HasPrefix(item.SourceApp, "plugin:") || declared[[2]string{item.SourceApp, item.TypeID}] {
			policies = append(policies, item)
		}
	}
	if err := rows.Err(); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"policies": policies})
}

// SetNotificationPolicy is mounted on the authenticated console write route.
func (h *WorkspacePlatformHandler) SetNotificationPolicy(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	var body struct {
		Source    string `json:"source_app"`
		Type      string `json:"type_id"`
		Default   *bool  `json:"default_inapp"`
		Mandatory *bool  `json:"mandatory_inapp"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Default == nil || body.Mandatory == nil {
		writeWorkspaceError(c, workspace.ErrInvalidInput)
		return
	}
	if err := h.notifications().SetTypePolicy(platformRequestContext(c), body.Source, body.Type, *body.Default, *body.Mandatory); err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *WorkspacePlatformHandler) installed(ctx context.Context) ([]plugin.PluginRecord, error) {
	if h.InstalledApps != nil {
		return h.InstalledApps(ctx)
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil, db.ErrNilPool
	}
	records, _, err := plugin.NewPGStore(h.PlatformPool.Pool).ListPluginsTolerant(ctx)
	return records, err
}

// Capabilities lists the capabilities declared by visible applications.
func (h *WorkspacePlatformHandler) Capabilities(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	ctx := platformRequestContext(c)
	access := h.access()
	if access == nil {
		authError(c, 503, "APP_ACCESS_UNAVAILABLE")
		return
	}
	type entry struct {
		Source string          `json:"source"`
		Key    string          `json:"key"`
		Value  json.RawMessage `json:"value"`
	}
	caps := []entry{}
	for _, app := range plugin.BuiltinApps() {
		on, err := access.IsEnabled(ctx, plugin.AppBuiltin, app.ID, sess.TenantID, sess.MailboxID)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
		if on {
			caps = append(caps, entry{"core:" + app.ID, app.ID, json.RawMessage("true")})
		}
	}
	var records []plugin.PluginRecord
	if !h.externalRecovery(c) {
		var err error
		records, err = h.installed(ctx)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
	}
	for _, rec := range records {
		if rec.Manifest.Providers == nil || len(rec.Manifest.Providers.Capabilities) == 0 {
			continue
		}
		on, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, sess.TenantID, sess.MailboxID)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
		if on {
			for _, cap := range rec.Manifest.Providers.Capabilities {
				caps = append(caps, entry{"plugin:" + rec.ID, cap.Key, cap.Value})
			}
		}
	}
	raw, err := json.Marshal(gin.H{"capabilities": caps})
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	hash := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(hash[:]) + `"`
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	if etagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(304)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// Search streams authorized search results as each source completes.
func (h *WorkspacePlatformHandler) Search(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	var q workspace.SearchQuery
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	if c.ShouldBindJSON(&q) != nil || q.Normalize() != nil {
		writeWorkspaceError(c, workspace.ErrInvalidInput)
		return
	}
	ctx, cancel := context.WithTimeout(platformRequestContext(c), 1500*time.Millisecond)
	defer cancel()
	access := h.access()
	if access == nil {
		authError(c, 503, "APP_ACCESS_UNAVAILABLE")
		return
	}
	core := h.coreSearchSources(c, sess, access)
	var batches = make(chan workspace.SearchGroup, 8)
	finished := make(chan struct{}, 2)
	run := func(sources []workspace.SearchSource) {
		defer func() { finished <- struct{}{} }()
		_ = workspace.Search(ctx, q, sources, func(batch workspace.SearchGroup) error {
			select {
			case batches <- batch:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}
	go run(core)
	if h.externalRecovery(c) {
		finished <- struct{}{}
	} else {
		go func() { run(h.pluginSearchSources(ctx, sess, access)) }()
	}
	c.Header("Cache-Control", "private, no-store")
	stream := strings.Contains(c.GetHeader("Accept"), "application/x-ndjson")
	if stream {
		c.Header("Content-Type", "application/x-ndjson")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)
	}
	groups := []workspace.SearchGroup{}
	encoder := json.NewEncoder(c.Writer)
	emit := func(batch workspace.SearchGroup) bool {
		if !stream {
			groups = append(groups, batch)
			return true
		}
		if err := encoder.Encode(batch); err != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}
	for pending := 2; pending > 0; {
		select {
		case batch := <-batches:
			if !emit(batch) {
				return
			}
		case <-finished:
			pending--
		case <-ctx.Done():
			pending = 0
		}
	}
	for len(batches) > 0 {
		if !emit(<-batches) {
			return
		}
	}
	if !stream {
		sort.Slice(groups, func(i, j int) bool { return groups[i].Source < groups[j].Source })
		c.JSON(http.StatusOK, gin.H{"groups": groups})
	}
}

func (h *WorkspacePlatformHandler) pluginSearchSources(ctx context.Context, sess webmail.Session, access workspace.MemberAppAccess) []workspace.SearchSource {
	var sources []workspace.SearchSource
	if src, ok := h.collectionsSearchSource(sess, access); ok {
		sources = append(sources, src)
	}
	records, err := h.installed(ctx)
	if err == nil {
		for _, rec := range records {
			if rec.Manifest.Providers == nil || h.Provider == nil {
				continue
			}
			for _, provider := range rec.Manifest.Providers.Search {
				src := "plugin:" + rec.ID + "/" + provider.ID
				sources = append(sources, workspace.SearchSource{ID: src, Authorize: func(ctx context.Context) (bool, error) {
					on, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, sess.TenantID, sess.MailboxID)
					if err != nil || !on {
						return false, err
					}
					return access.HasDelegatedScopes(ctx, sess.TenantID, sess.MailboxID, rec.ID, []string{"search:query"})
				}, Run: func(ctx context.Context, q workspace.SearchQuery) ([]workspace.SearchItem, error) {
					q.Sources = nil
					payload, err := json.Marshal(q)
					if err != nil {
						return nil, err
					}
					slog.InfoContext(ctx, "workspace search provider", "provider", src)
					resp, err := h.Provider.Call(ctx, rec.ID, plugingo.ProviderRequest{Contract: plugingo.ProviderSearch, ID: provider.ID, MailboxID: sess.MailboxID, Operation: "search", Payload: payload})
					if err != nil || !resp.OK {
						return nil, errors.New("search unavailable")
					}
					var out struct {
						Items []workspace.SearchItem `json:"items"`
					}
					if err := json.Unmarshal(resp.Data, &out); err != nil {
						return nil, err
					}
					return slices.DeleteFunc(out.Items, func(item workspace.SearchItem) bool { return !slices.Contains(provider.Types, item.Type) }), nil
				}})
			}
		}
	}
	return sources
}

func (h *WorkspacePlatformHandler) coreSearchSources(c *gin.Context, sess webmail.Session, access workspace.MemberAppAccess) []workspace.SearchSource {
	var password string
	if h.Native != nil {
		password, _ = recoverSessionPassword(c, h.Native.Vault, h.Native.Secrets)
	}
	out := make([]workspace.SearchSource, 0, 6)
	for _, id := range []string{"mail", "contacts", "directory", "calendar", "tasks", "notes"} {
		out = append(out, workspace.SearchSource{ID: id, Authorize: func(ctx context.Context) (bool, error) {
			app := id
			if id == "directory" {
				app = "contacts"
			}
			return access.IsEnabled(ctx, plugin.AppBuiltin, app, sess.TenantID, sess.MailboxID)
		}, Run: func(ctx context.Context, q workspace.SearchQuery) ([]workspace.SearchItem, error) {
			switch id {
			case "mail":
				return h.searchMail(ctx, sess, password, q)
			case "directory":
				if h.Directory == nil {
					return nil, errors.New("directory unavailable")
				}
				members, err := h.Directory.ListVisibleDirectoryMembers(ctx, sess.MailboxID, nil, nil, q.Query)
				if err != nil {
					return nil, err
				}
				result := []workspace.SearchItem{}
				for _, m := range members {
					id := strconv.FormatInt(m.MailboxID, 10)
					name := m.DisplayName
					if name == "" {
						name = m.Address
					}
					result = append(result, workspace.SearchItem{ID: id, Type: "member", Title: name, Link: "/workspace/directory?member=" + id})
					if len(result) >= int(q.Limit) {
						break
					}
				}
				return result, nil
			default:
				return workspace.SearchDatabase(ctx, h.PlatformPool, sess.TenantID, sess.MailboxID, id, q)
			}
		}})
	}
	return out
}

func (h *WorkspacePlatformHandler) searchMail(ctx context.Context, sess webmail.Session, password string, q workspace.SearchQuery) ([]workspace.SearchItem, error) {
	if h.Native == nil || !h.Native.Enabled {
		return nil, errors.New("mail unavailable")
	}
	var client webmail.Client
	var err error
	if password != "" && h.Native.Dialer != nil {
		client, err = h.Native.Dialer.Dial(ctx, sess.Address, password)
	} else if d := h.Native.resolveMasterDialer(sess.Address); d != nil {
		client, err = d.DialForPrincipal(ctx, principal.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID, SubType: principal.SubTypeMailbox, AuthType: principal.AuthTypeSession}, sess.Address)
	} else {
		return nil, errors.New("mail unavailable")
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()
	list, ok := client.(webmail.FolderLister)
	if !ok {
		return nil, errors.New("mail search unavailable")
	}
	messages, _, err := webmail.SearchAllSorted(ctx, list, q.Query, nil, int(q.Limit), true, "date", true)
	if err != nil {
		return nil, err
	}
	results := []workspace.SearchItem{}
	for _, m := range messages {
		id := fmt.Sprintf("%s/%d/%d", m.FolderEnc, m.UIDValidity, m.UID)
		link := "/workspace/mail/read?" + url.Values{"folder": {m.FolderEnc}, "uid": {strconv.FormatUint(uint64(m.UID), 10)}, "uid_validity": {strconv.FormatUint(uint64(m.UIDValidity), 10)}}.Encode()
		results = append(results, workspace.SearchItem{ID: id, Type: "message", Title: m.Subject, Link: link})
	}
	return results, nil
}

// collectionsSearchSource 把声明式集合的 searchable 字段接入统一搜索（EX-12）。
//
// 可见性由数据库 RLS 决定（owner / app / scoped 与应用启用范围），allowApp 额外要求成员对该应用
// 授予了 collections:read 委托 scope；搜索词只进入绑定参数，不会发给任何插件进程，也不写日志。
func (h *WorkspacePlatformHandler) collectionsSearchSource(sess webmail.Session, access workspace.MemberAppAccess) (workspace.SearchSource, bool) {
	svc := h.Collections
	if svc == nil {
		if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
			return workspace.SearchSource{}, false
		}
		svc = collectionsvc.NewService(h.PlatformPool.Pool)
	}
	return workspace.SearchSource{
		ID:        "collections",
		Authorize: func(context.Context) (bool, error) { return true, nil },
		Run: func(ctx context.Context, q workspace.SearchQuery) ([]workspace.SearchItem, error) {
			allow := func(ctx context.Context, appID string) bool {
				on, err := access.IsEnabled(ctx, plugin.AppPlugin, appID, sess.TenantID, sess.MailboxID)
				if err != nil || !on {
					return false
				}
				granted, err := access.HasDelegatedScopes(ctx, sess.TenantID, sess.MailboxID, appID, []string{"collections:read"})
				return err == nil && granted
			}
			hits, err := svc.SearchAll(ctx, sess.TenantID, sess.MailboxID, q.Query, int(q.Limit), allow)
			if err != nil {
				return nil, errors.New("collections search unavailable")
			}
			items := make([]workspace.SearchItem, 0, len(hits))
			for _, hit := range hits {
				items = append(items, workspace.SearchItem{
					ID:    hit.AppID + "/" + hit.Collection + "/" + hit.ID,
					Type:  "record",
					Title: hit.Title,
					Link:  "/workspace/apps/" + url.PathEscape(hit.AppID) + "?collection=" + url.QueryEscape(hit.Collection) + "&record=" + url.QueryEscape(hit.ID),
				})
			}
			return items, nil
		},
	}, true
}
