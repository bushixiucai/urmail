package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// mail.message.row.badge 的批量徽标通道（EX-09 / §5.7「列表徽标性能」）。
//
// 铁律：禁止逐行调用 Provider。宿主对「当前页」只发一次批量请求（最多 badgeMaxUIDs 封），
// 本处理器再叠加三道约束：
//  1. 缓存：同一 (邮箱, 应用, 操作, 文件夹, UIDVALIDITY, UID 集合) 在 badgeCacheTTL 内直接命中，不再调用 Provider；
//  2. 预算：同一 (邮箱, 应用, 操作) 每分钟最多 badgeCallsPerMinute 次真实 Provider 调用，超出返回 429 且不调用；
//  3. 时限与体量：Provider 调用 badgeCallTimeout 超时，响应最多 64KiB / badgeMaxUIDs 条，字段白名单化。
//
// 「由集合索引预计算」的徽标同样走本通道：Provider 的 badges 操作直接读取集合索引即可，宿主不关心实现。

const (
	badgeMaxUIDs         = 100
	badgeMaxLabelKeyLen  = 96
	badgeMaxResponseSize = 64 << 10
	badgeCacheTTL        = 60 * time.Second
	badgeCacheMaxEntries = 512
	badgeCallsPerMinute  = 20
	badgeCallTimeout     = 1500 * time.Millisecond
	badgeBodyLimit       = 8 << 10
	badgeActionPoint     = "mail.message.row.badge"
)

var badgeTones = []string{"neutral", "info", "success", "warning", "danger"}

type uiBadge struct {
	LabelKey string `json:"label_key"`
	Tone     string `json:"tone"`
}

type badgeCacheEntry struct {
	badges  map[string]uiBadge
	expires time.Time
}

type badgeBudgetWindow struct {
	start time.Time
	calls int
}

// badgeGuard 保存徽标缓存与调用预算（进程内；多实例时各自独立，预算只会更宽松于全局值的 1/N，仍有上限）。
type badgeGuard struct {
	mu     sync.Mutex
	cache  map[string]badgeCacheEntry
	budget map[string]*badgeBudgetWindow
	now    func() time.Time
}

func (g *badgeGuard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *badgeGuard) lookup(key string) (map[string]uiBadge, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.cache[key]
	if !ok || !g.clock().Before(e.expires) {
		delete(g.cache, key)
		return nil, false
	}
	return e.badges, true
}

func (g *badgeGuard) store(key string, badges map[string]uiBadge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.cache == nil {
		g.cache = map[string]badgeCacheEntry{}
	}
	if len(g.cache) >= badgeCacheMaxEntries {
		for k, e := range g.cache {
			if !now.Before(e.expires) {
				delete(g.cache, k)
			}
		}
		for k := range g.cache {
			if len(g.cache) < badgeCacheMaxEntries {
				break
			}
			delete(g.cache, k)
		}
	}
	g.cache[key] = badgeCacheEntry{badges: badges, expires: now.Add(badgeCacheTTL)}
}

// spend 消耗一次 Provider 调用预算；预算耗尽返回 false。
func (g *badgeGuard) spend(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.budget == nil {
		g.budget = map[string]*badgeBudgetWindow{}
	}
	w := g.budget[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		if len(g.budget) >= badgeCacheMaxEntries {
			for k, v := range g.budget {
				if now.Sub(v.start) >= time.Minute {
					delete(g.budget, k)
				}
			}
		}
		w = &badgeBudgetWindow{start: now}
		g.budget[key] = w
	}
	if w.calls >= badgeCallsPerMinute {
		return false
	}
	w.calls++
	return true
}

type badgeRequest struct {
	Folder      string   `json:"folder"`
	UIDValidity uint32   `json:"uid_validity,omitempty"`
	UIDs        []uint32 `json:"uids"`
}

func badgeCacheKey(tenantID, mailboxID int64, pluginID, actionID string, req badgeRequest) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strconv.FormatInt(tenantID, 10) + "\x00" + strconv.FormatInt(mailboxID, 10) + "\x00" + pluginID + "\x00" + actionID + "\x00" + req.Folder + "\x00" + strconv.FormatUint(uint64(req.UIDValidity), 10)))
	for _, uid := range req.UIDs {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.FormatUint(uint64(uid), 10)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sanitizeBadges(raw json.RawMessage, allowed map[uint32]bool) (map[string]uiBadge, bool) {
	if len(raw) == 0 || len(raw) > badgeMaxResponseSize {
		return nil, false
	}
	var data struct {
		Badges map[string]uiBadge `json:"badges"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, false
	}
	out := make(map[string]uiBadge, len(data.Badges))
	for k, b := range data.Badges {
		uid, err := strconv.ParseUint(k, 10, 32)
		if err != nil || !allowed[uint32(uid)] || strconv.FormatUint(uid, 10) != k {
			continue // 只接受本次请求里出现过的 UID，且键必须是规范十进制（拒绝 "01" "+1" 之类别名）
		}
		if b.LabelKey == "" || len(b.LabelKey) > badgeMaxLabelKeyLen || !utf8.ValidString(b.LabelKey) {
			continue
		}
		if !slices.Contains(badgeTones, b.Tone) {
			b.Tone = "neutral"
		}
		out[k] = b
	}
	return out, true
}

// listUIBadges 处理 POST /workspace/ui-actions/:plugin_id/:action/badges：
// 对当前页（≤100 封）一次批量取徽标。仍沿用 ui.action 的启用范围与委托授权复核。
func (h *WorkspacePlatformHandler) listUIBadges(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	if h.externalRecovery(c) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	ctx := platformRequestContext(c)
	actions, err := h.memberUIActions(ctx, sess, c.Param("plugin_id"))
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	index := slices.IndexFunc(actions, func(a memberUIAction) bool {
		return a.ID == c.Param("action") && a.Point == badgeActionPoint && a.Page == ""
	})
	if index < 0 {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	if h.Provider == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, badgeBodyLimit)
	var req badgeRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Folder == "" || len(req.Folder) > maxUIActionContextField ||
		!utf8.ValidString(req.Folder) || len(req.UIDs) == 0 || len(req.UIDs) > badgeMaxUIDs {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	sort.Slice(req.UIDs, func(i, j int) bool { return req.UIDs[i] < req.UIDs[j] })
	req.UIDs = slices.Compact(req.UIDs)
	allowed := make(map[uint32]bool, len(req.UIDs))
	for _, uid := range req.UIDs {
		if uid == 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		allowed[uid] = true
	}

	a := actions[index]
	c.Header("Cache-Control", "private, no-store")
	cacheKey := badgeCacheKey(sess.TenantID, sess.MailboxID, a.PluginID, a.ID, req)
	if cached, hit := h.badges.lookup(cacheKey); hit {
		c.JSON(http.StatusOK, gin.H{"badges": cached, "cached": true})
		return
	}
	if !h.badges.spend(strconv.FormatInt(sess.MailboxID, 10) + "\x00" + a.PluginID + "\x00" + a.ID) {
		c.Header("Retry-After", "60")
		authError(c, http.StatusTooManyRequests, "BADGE_BUDGET_EXCEEDED")
		return
	}
	payload, err := json.Marshal(req)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, badgeCallTimeout)
	defer cancel()
	res, err := h.Provider.Call(callCtx, a.PluginID, plugingo.ProviderRequest{ID: a.ID, Contract: plugingo.ProviderUIAction, Operation: "badges", MailboxID: sess.MailboxID, Payload: payload})
	if err != nil || !res.OK {
		authError(c, http.StatusBadGateway, "PLUGIN_REQUEST_FAILED")
		return
	}
	badges, valid := sanitizeBadges(res.Data, allowed)
	if !valid {
		authError(c, http.StatusBadGateway, "PLUGIN_REQUEST_FAILED")
		return
	}
	h.badges.store(cacheKey, badges)
	c.JSON(http.StatusOK, gin.H{"badges": badges, "cached": false})
}
