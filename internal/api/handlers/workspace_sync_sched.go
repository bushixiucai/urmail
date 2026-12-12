package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// M5 T2b：日程调度确认与单一发送方的 HTTP 层（设计 §15.2 / §17 / 附录 C.0.4·B）。
//
// 预览 / 批量 / 重发 / 本地备注端点只挂在「邮箱会话 + CSRF」分组：确认令牌绑定会话令牌哈希，
// 因此插件 / OAuth / API Key / CalDAV / EAS 在结构上拿不到令牌（它们触达他人的写入只会被数据库守卫拒绝）。
// 落地沿用原端点（PUT / DELETE / POST /calendars/events…），由 MailboxCalendarHandler.Sched 非空时接管
// 「被可写链路覆盖的日历」的写入；其余日历保持既有行为。

const (
	maxSyncAckFlags     = 8
	maxSyncBatchItems   = 100
	maxSyncAckBodyBytes = 16 << 10
)

// syncAckBody 是请求体里的 sync_ack（落地时的显式确认项）。
type syncAckBody struct {
	Flags          []string `json:"flags"`
	AckFlags       []string `json:"ack_flags"`
	TypedCount     int      `json:"typed_count"`
	ReauthPassword string   `json:"reauth_password"`
}

type syncPreviewRequest struct {
	Op           string          `json:"op"`
	Version      int64           `json:"version"`
	Scope        string          `json:"scope"`
	RecurrenceID string          `json:"recurrence_id"`
	Changes      json.RawMessage `json:"changes"`
	PartStat     string          `json:"partstat"`
	LedgerID     int64           `json:"ledger_id"`
	CalendarID   int64           `json:"calendar_id"`
	Event        json.RawMessage `json:"event"`
}

type syncBatchItem struct {
	ID int64 `json:"id"`
	syncPreviewRequest
}

type syncBatchRequest struct {
	Items   []syncBatchItem `json:"items"`
	SyncAck *syncAckBody    `json:"sync_ack"`
}

func (h MailboxCalendarHandler) schedEnabled() bool {
	return h.Sched != nil && h.Sched.Pool != nil
}

func schedSessionOf(c *gin.Context) (sched.Session, bool) {
	s, ok := middleware.GetMailboxSession(c)
	if !ok || s.TenantID <= 0 || s.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return sched.Session{}, false
	}
	return sched.Session{TenantID: s.TenantID, MailboxID: s.MailboxID, Address: s.Address, TokenHash: s.TokenHash}, true
}

// writeSchedError 把 sched 错误写成统一的 {"error":{code,message,details}}；不含地址、令牌与事件内容。
func writeSchedError(c *gin.Context, err error) {
	var se *sched.Error
	if !errors.As(err, &se) {
		se = sched.MapDBError(err)
	}
	if se == nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	status := se.Status
	if se.Code == "READ_ONLY_SOURCE" {
		status = http.StatusForbidden
	}
	if se.Code == "INTERNAL_ERROR" {
		// 内部错误可能携带驱动细节（含行内容），不外泄。
		status = http.StatusInternalServerError
		se = sched.NewError("INTERNAL_ERROR")
	}
	if se.RetryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(int(math.Ceil(se.RetryAfter.Seconds()))))
	}
	body := gin.H{"code": se.Code, "message": "error." + se.Code}
	if len(se.Details) > 0 {
		body["details"] = se.Details
	}
	c.JSON(status, gin.H{"error": body})
}

// schedReauth 核验邮箱密码（O-2：复用 MailboxImports.fresh 的口令核验与登录限流）；失败时已写响应。
func (h MailboxCalendarHandler) schedReauth(c *gin.Context, sess webmail.Session, password string) bool {
	if h.Native == nil {
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	return verifyMailboxReauth(c, h.Native.Auth, sess, password)
}

// schedAck 把请求体里的 sync_ack 转成服务端视图；带了口令就当场核验（reauth）。
func (h MailboxCalendarHandler) schedAck(c *gin.Context, body *syncAckBody) (sched.Ack, bool) {
	var ack sched.Ack
	if body == nil {
		return ack, true
	}
	flags := append(append([]string{}, body.Flags...), body.AckFlags...)
	if len(flags) > maxSyncAckFlags {
		flags = flags[:maxSyncAckFlags]
	}
	ack.Flags = flags
	ack.TypedCount = body.TypedCount
	if body.ReauthPassword != "" {
		sess, _ := middleware.GetMailboxSession(c)
		if !h.schedReauth(c, sess, body.ReauthPassword) {
			return ack, false
		}
		ack.ReauthOK = true
	}
	return ack, true
}

// schedExtra 为 client 模式准备后台发信所需的加密凭据（只存密文；只有 client 模式的计划才会保存）。
func (h MailboxCalendarHandler) schedExtra(c *gin.Context) sched.RecordExtra {
	secrets := h.calendarSecrets()
	if h.Vault == nil || secrets == nil {
		return sched.RecordExtra{}
	}
	password, ok := recoverSessionPassword(c, h.Vault, secrets)
	if !ok || password == "" {
		return sched.RecordExtra{}
	}
	sealed, err := secrets.EncryptString(password)
	if err != nil {
		return sched.RecordExtra{}
	}
	return sched.RecordExtra{SealedCredential: sealed}
}

func schedToken(c *gin.Context) string {
	return strings.TrimSpace(c.GetHeader(synctypes.HTTPHeaderSyncConfirm))
}

// schedLand 以请求头令牌 + sync_ack 落地一组确认单位；失败时已写响应。
func (h MailboxCalendarHandler) schedLand(c *gin.Context, sess sched.Session, body *syncAckBody, specs []sched.ItemSpec) (*sched.ApplyResult, bool) {
	ack, ok := h.schedAck(c, body)
	if !ok {
		return nil, false
	}
	res, err := h.Sched.Apply(platformCtx(c), sess, schedToken(c), ack, specs, h.schedExtra(c))
	if err != nil {
		writeSchedError(c, err)
		return nil, false
	}
	return res, true
}

func writeSchedPreview(c *gin.Context, res *sched.PreviewResult) {
	out := gin.H{"plans": res.Plans, "total_recipients": res.TotalRecipients}
	if len(res.Plans) > 0 {
		out["plan"] = res.Plans[0]
	}
	if res.Confirm != nil {
		out["confirm"] = res.Confirm
	}
	c.JSON(http.StatusOK, out)
}

// ---- 预览 ----

// SyncPreview 处理 POST /calendars/events/:id/sync-preview（更新 / 删除 / RSVP / 重发）。
func (h MailboxCalendarHandler) SyncPreview(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var body syncPreviewRequest
	if !bindMailboxMessage(c, &body) {
		return
	}
	spec, err := h.schedSpecFor(c, sess, id, body)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	res, err := h.Sched.Preview(platformCtx(c), sess, []sched.ItemSpec{spec})
	if err != nil {
		writeSchedError(c, err)
		return
	}
	writeSchedPreview(c, res)
}

// SyncPreviewCreate 处理 POST /calendars/events/sync-preview（新建）。
func (h MailboxCalendarHandler) SyncPreviewCreate(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	var body syncPreviewRequest
	if !bindMailboxMessage(c, &body) {
		return
	}
	body.Op = "create"
	spec, err := h.schedSpecFor(c, sess, 0, body)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	res, err := h.Sched.Preview(platformCtx(c), sess, []sched.ItemSpec{spec})
	if err != nil {
		writeSchedError(c, err)
		return
	}
	writeSchedPreview(c, res)
}

func (h MailboxCalendarHandler) schedBatchSpecs(c *gin.Context, sess sched.Session, items []syncBatchItem) ([]sched.ItemSpec, error) {
	if len(items) == 0 {
		return nil, sched.NewError("INVALID_PARAMS")
	}
	if len(items) > maxSyncBatchItems {
		return nil, sched.NewError(synctypes.CodeSyncBatchTooLarge)
	}
	specs := make([]sched.ItemSpec, 0, len(items))
	for _, it := range items {
		spec, err := h.schedSpecFor(c, sess, it.ID, it.syncPreviewRequest)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// SyncPreviewBatch 处理 POST /calendars/events/batch-sync-preview（令牌一枚，服务端展开成逐事件行）。
func (h MailboxCalendarHandler) SyncPreviewBatch(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	var body syncBatchRequest
	if !bindMailboxMessage(c, &body) {
		return
	}
	specs, err := h.schedBatchSpecs(c, sess, body.Items)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	res, err := h.Sched.Preview(platformCtx(c), sess, specs)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	writeSchedPreview(c, res)
}

// BatchApply 处理 POST /calendars/events/batch（落地；头 X-Urmail-Sync-Confirm + body.sync_ack）。
func (h MailboxCalendarHandler) BatchApply(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	var body syncBatchRequest
	if !bindMailboxMessage(c, &body) {
		return
	}
	specs, err := h.schedBatchSpecs(c, sess, body.Items)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	res, ok := h.schedLand(c, sess, body.SyncAck, specs)
	if !ok {
		return
	}
	results := make([]gin.H, 0, len(res.Units))
	for _, u := range res.Units {
		item := gin.H{"op": string(u.Op), "scope": u.Scope, "event_id": u.Row.ID, "uid": u.Row.Uid, "version": u.Row.Version}
		if u.Notification != nil {
			item["notification"] = u.Notification
		}
		results = append(results, item)
	}
	c.JSON(http.StatusOK, gin.H{"results": results})
}

// ResendNotification 处理 POST /workspace/sync/notifications/:ledger_id/resend（client 模式；须先 op=resend 预览取令牌）。
func (h MailboxCalendarHandler) ResendNotification(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	ledgerID, err := strconv.ParseInt(c.Param("ledger_id"), 10, 64)
	if err != nil || ledgerID <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var body struct {
		SyncAck *syncAckBody `json:"sync_ack"`
	}
	if c.Request.ContentLength != 0 && !bindMailboxMessage(c, &body) {
		return
	}
	spec, err := h.Sched.ResendSpec(platformCtx(c), sess, ledgerID)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	if _, ok = h.schedLand(c, sess, body.SyncAck, []sched.ItemSpec{spec}); !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---- 本地备注 ----

// SetLocalNote 处理 PUT /calendars/events/:id/local-note（参会人类事件的本地备注，永不回写）。
func (h MailboxCalendarHandler) SetLocalNote(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if !bindMailboxMessage(c, &body) {
		return
	}
	if utf8.RuneCountInString(body.Note) > sched.MaxLocalNoteRunes {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	found, err := h.Sched.SetLocalNote(platformCtx(c), sess, id, body.Note)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	if !found {
		authError(c, http.StatusNotFound, "EVENT_NOT_FOUND")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeleteLocalNote 处理 DELETE /calendars/events/:id/local-note。
func (h MailboxCalendarHandler) DeleteLocalNote(c *gin.Context) {
	sess, ok := schedSessionOf(c)
	if !ok {
		return
	}
	if !h.schedEnabled() {
		authError(c, http.StatusForbidden, synctypes.CodeSyncDisabled)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	found, err := h.Sched.DeleteLocalNote(platformCtx(c), sess, id)
	if err != nil {
		writeSchedError(c, err)
		return
	}
	if !found {
		authError(c, http.StatusNotFound, "EVENT_NOT_FOUND")
		return
	}
	c.Status(http.StatusNoContent)
}

// RegisterCalendarSyncRoutes 是 router.go 的单行注册入口：mailbox 为 /mailbox 分组，member 为成员分组（前缀 /）。
// 两个分组都必须已带邮箱会话 + CSRF 中间件；这里不做任何放宽。
func RegisterCalendarSyncRoutes(mailbox, member gin.IRouter, h MailboxCalendarHandler) {
	if mailbox != nil {
		mailbox.POST("/calendars/events/sync-preview", h.SyncPreviewCreate)
		mailbox.POST("/calendars/events/batch-sync-preview", h.SyncPreviewBatch)
		mailbox.POST("/calendars/events/batch", h.BatchApply)
		mailbox.POST("/calendars/events/:id/sync-preview", h.SyncPreview)
		mailbox.PUT("/calendars/events/:id/local-note", h.SetLocalNote)
		mailbox.DELETE("/calendars/events/:id/local-note", h.DeleteLocalNote)
	}
	if member != nil {
		member.POST("/workspace/sync/notifications/:ledger_id/resend", h.ResendNotification)
	}
}

// ---- 管理员：解除链路调度锁 ----

// SyncSchedAdminHandler 是控制台「解除链路调度锁」（C.0.4·D：POST /console/workspace-sync/links/{id}/unlock-scheduling，
// 超管 + Step-Up；疑似双发需显式确认）。
type SyncSchedAdminHandler struct {
	PlatformPool *db.Pool
	Sched        *sched.Service
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
}

// RegisterConsoleRoutes 注册控制台路由（r 为 /console 分组）。
func (h *SyncSchedAdminHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil || h == nil {
		return
	}
	r.POST("/workspace-sync/links/:id/unlock-scheduling", middleware.RequirePermission(rbac.PermPluginsWrite), h.Unlock)
}

// Unlock 解除链路的调度锁（NOTIFY_BREAKER / DOUBLE_SEND_SUSPECTED / ADMIN）。
func (h *SyncSchedAdminHandler) Unlock(c *gin.Context) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	if h.Sched == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var body struct {
		AcknowledgeDoubleSend bool `json:"acknowledge_double_send"`
	}
	if c.Request.ContentLength != 0 {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
		if err = c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}
	ctx := platformRequestContext(c)
	var tenantID int64
	var lock string
	err = h.PlatformPool.Pool.QueryRow(ctx, `SELECT tenant_id, sched_lock FROM workspace.dav_sources WHERE id = $1 AND kind = 'calendar' AND revoked_at IS NULL`, id).
		Scan(&tenantID, &lock)
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	if lock == sched.SchedLockDouble && !body.AcknowledgeDoubleSend {
		writeSchedError(c, &sched.Error{Code: synctypes.CodeSyncConfirmAckNeeded, Status: synctypes.APIErrorStatus[synctypes.CodeSyncConfirmAckNeeded],
			Details: map[string]any{"required_ack": []string{"acknowledge_double_send"}}})
		return
	}
	actor, _ := middleware.GetUserID(c)
	unlocked, err := h.Sched.UnlockScheduling(ctx, tenantID, id, actor)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"unlocked": unlocked})
}

// ---- 共用的小工具 ----

// schedEventResponse 在既有事件视图上追加 notification（C.0.4·B：落地响应追加 notification）。
type schedEventResponse struct {
	calendarEventView
	Notification  *sched.Notification  `json:"notification,omitempty"`
	Notifications []sched.Notification `json:"notifications,omitempty"`
	NewEvent      *calendarEventView   `json:"new_event,omitempty"`
}

func schedNotifications(res *sched.ApplyResult) (first *sched.Notification, all []sched.Notification) {
	for _, u := range res.Units {
		if u.Notification == nil {
			continue
		}
		n := *u.Notification
		if first == nil {
			first = &n
		}
		all = append(all, n)
	}
	if len(all) < 2 {
		all = nil
	}
	return first, all
}
