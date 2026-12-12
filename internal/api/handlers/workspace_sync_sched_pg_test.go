package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	domaincollab "github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// schedHTTP 是 M5 T2b 的 HTTP 层 PG 夹具：真实邮箱 + 一条可写日历链路 + 与生产一致的路由与处理器。
type schedHTTP struct {
	t      *testing.T
	f      nativeAIHTTPFixture
	r      *gin.Engine
	svc    *sched.Service
	cal    int64
	link   int64
	tenant int64
	box    int64
	addr   string
	// legacySends 统计既有 iMIP 管道实际发出的邀请（可写链路覆盖的日历上必须保持为 0）。
	legacySends int
}

func newSchedHTTP(t *testing.T, upstream string) *schedHTTP {
	t.Helper()
	loginAttempts = newLoginLimiter()
	f := newNativeAIHTTPFixture(t)
	s := &schedHTTP{t: t, f: f, tenant: f.principal.TenantID, box: f.principal.MailboxID, addr: f.principal.Address}
	scan := func(dest any, sql string, args ...any) {
		t.Helper()
		if err := f.pool.QueryRow(t.Context(), sql, args...).Scan(dest); err != nil {
			t.Fatalf("%.70s: %v", sql, err)
		}
	}
	scan(&s.cal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Linked') RETURNING id`, s.tenant, s.box)
	caps, _ := json.Marshal(map[string]any{"scheduling": map[string]any{"upstream": upstream}})
	scan(&s.link, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state,capabilities)
		VALUES($1,$2,'calendar','link','https://dav.example/cal','enc',$3,'both','active',$4::jsonb) RETURNING id`, s.tenant, s.box, s.cal, string(caps))
	s.svc = &sched.Service{Pool: f.pool, Salt: []byte("http-test-salt")}
	h := MailboxCalendarHandler{Native: f.native, Pool: f.pool, Service: appcollab.Service{Q: store.New(f.pool)}, Sched: s.svc, Vault: f.native.Vault,
		InviteSender: func(context.Context, domaincollab.Invitation) error { s.legacySends++; return nil }}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		// 模拟 RequireMailboxAuth：X-Test-Session 同时充当会话令牌哈希（缺省即未登录）。
		if sess := c.GetHeader("X-Test-Session"); sess != "" {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: s.tenant, MailboxID: s.box, Address: s.addr, TokenHash: sess})
		}
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 1, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "plain":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 2, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	mb := r.Group("/api/v1/mailbox")
	mb.POST("/calendars/events", h.CreateEvent)
	mb.PUT("/calendars/events/:id", h.UpdateEvent)
	mb.DELETE("/calendars/events/:id", h.DeleteEvent)
	mb.POST("/calendars/events/:id/rsvp", h.RSVPEvent)
	mb.POST("/calendars/events/:id/invitations", h.SendInvitations)
	mb.POST("/calendars/import", h.ImportEvent)
	RegisterCalendarSyncRoutes(mb, r.Group("/api/v1"), h)
	(&SyncSchedAdminHandler{PlatformPool: f.pool, Sched: s.svc, StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
		if tok != "good" {
			return "", errors.New("bad token")
		}
		return "password", nil
	}}).RegisterConsoleRoutes(r.Group("/console"))
	s.r = r
	return s
}

func (s *schedHTTP) do(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequestWithContext(s.t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Session", "session-one")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.r.ServeHTTP(rec, req)
	return rec
}

func (s *schedHTTP) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.f.pool.Exec(s.t.Context(), sql, args...); err != nil {
		s.t.Fatalf("%.70s: %v", sql, err)
	}
}

func (s *schedHTTP) count(sql string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.f.pool.QueryRow(s.t.Context(), sql, args...).Scan(&n); err != nil {
		s.t.Fatalf("%.70s: %v", sql, err)
	}
	return n
}

// skipDwell 让所有未消费令牌立即越过最短停留（真实路径等待 1 秒；测试里直接改库）。
func (s *schedHTTP) skipDwell() {
	s.exec(`UPDATE workspace.sync_confirmations SET earliest_consume_at = now() - interval '1 second' WHERE consumed_at IS NULL`)
}

func errCodeOf(rec *httptest.ResponseRecorder) string {
	var out struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Error.Code
}

func detailsOf(rec *httptest.ResponseRecorder) map[string]any {
	var out struct {
		Error struct {
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Error.Details
}

type previewOut struct {
	Plan struct {
		Required       bool     `json:"required"`
		Class          string   `json:"class"`
		Mode           string   `json:"mode"`
		RecipientCount int      `json:"recipient_count"`
		RequiredAck    []string `json:"required_ack"`
		Scope          string   `json:"scope"`
		Sender         struct {
			Kind string `json:"kind"`
		} `json:"sender"`
	} `json:"plan"`
	Plans []struct {
		Scope          string   `json:"scope"`
		Op             string   `json:"op"`
		RecipientCount int      `json:"recipient_count"`
		RequiredAck    []string `json:"required_ack"`
	} `json:"plans"`
	TotalRecipients int `json:"total_recipients"`
	Confirm         *struct {
		Token string `json:"token"`
	} `json:"confirm"`
}

func (s *schedHTTP) preview(path, body string) (previewOut, *httptest.ResponseRecorder) {
	s.t.Helper()
	rec := s.do(http.MethodPost, path, body, nil)
	var out previewOut
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			s.t.Fatalf("preview decode: %v %s", err, rec.Body)
		}
	}
	return out, rec
}

// ackJSON 按计划要求拼出 sync_ack（typed_count 取总人数；password 非空时一并提交口令）。
func ackJSON(out previewOut, password string) string {
	flags := []string{}
	for _, f := range out.Plan.RequiredAck {
		if f == sched.AckReauth && password == "" {
			continue
		}
		flags = append(flags, f)
	}
	total := out.TotalRecipients
	if total == 0 {
		total = out.Plan.RecipientCount
	}
	a := map[string]any{"flags": flags, "typed_count": total}
	if password != "" {
		a["reauth_password"] = password
	}
	b, _ := json.Marshal(a)
	return string(b)
}

func withAck(body, ack string) string {
	var m map[string]json.RawMessage
	_ = json.Unmarshal([]byte(body), &m)
	m["sync_ack"] = json.RawMessage(ack)
	b, _ := json.Marshal(m)
	return string(b)
}

func eventJSON(cal int64, summary string, attendees ...string) string {
	att, _ := json.Marshal(attendees)
	return fmt.Sprintf(`{"calendar_id":%d,"summary":%q,"starts_at":"2027-02-01T09:00:00Z","ends_at":"2027-02-01T10:00:00Z","timezone":"UTC","attendees":%s}`, cal, summary, att)
}

const (
	evBase  = "/api/v1/mailbox/calendars/events"
	evToken = "X-Urmail-Sync-Confirm"
)

// createGoverned 走完整的「预览 → 落地」创建一个组织者事件，返回事件 ID 与版本。
func (s *schedHTTP) createGoverned(summary string, attendees ...string) (id, version int64) {
	s.t.Helper()
	body := eventJSON(s.cal, summary, attendees...)
	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, body))
	if rec.Code != 200 || !pv.Plan.Required || pv.Confirm == nil {
		s.t.Fatalf("create preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	rec = s.do(http.MethodPost, evBase, withAck(body, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 201 {
		s.t.Fatalf("create land %d %s", rec.Code, rec.Body)
	}
	var out struct {
		ID      int64 `json:"id"`
		Version int64 `json:"version"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.ID, out.Version
}

// 完整的 创建 → 更新 → 删除 流：令牌在预览签发、只在落地消费；未带令牌时 428；通知计划写入账本。
func TestSyncSchedHTTPCreateUpdateDeleteFlow(t *testing.T) {
	s := newSchedHTTP(t, "none")
	body := eventJSON(s.cal, "Planning", "bob@ext.test")

	// 没有令牌：428，且什么都没有写入。
	if rec := s.do(http.MethodPost, evBase, body, nil); rec.Code != 428 || errCodeOf(rec) != "SYNC_CONFIRM_REQUIRED" {
		t.Fatalf("create without token %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1`, s.box); n != 0 {
		t.Fatalf("event written without a token: %d", n)
	}

	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, body))
	if rec.Code != 200 || !pv.Plan.Required || pv.Plan.Class != "organizer" || pv.Plan.RecipientCount != 1 || pv.Confirm == nil {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	// effective_mode=none ⇒ 须确认「不会通知任何人」；外部冷收件人 ⇒ external + retyped_count。
	have := strings.Join(pv.Plan.RequiredAck, ",")
	for _, want := range []string{"no_notification", "external", "retyped_count"} {
		if !strings.Contains(have, want) {
			t.Fatalf("required_ack %v missing %s", pv.Plan.RequiredAck, want)
		}
	}
	// 太早（最短停留未满）：425，令牌不被烧掉。
	land := func(tok, ack string) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, evBase, withAck(body, ack), map[string]string{evToken: tok})
	}
	if rec = land(pv.Confirm.Token, ackJSON(pv, "")); rec.Code != 425 || errCodeOf(rec) != "SYNC_CONFIRM_TOO_EARLY" {
		t.Fatalf("too early %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	// 缺确认项：422 并带 details.required_ack。
	if rec = land(pv.Confirm.Token, `{"flags":[],"typed_count":0}`); rec.Code != 422 || errCodeOf(rec) != "SYNC_CONFIRM_ACK_REQUIRED" || detailsOf(rec)["required_ack"] == nil {
		t.Fatalf("missing ack %d %s", rec.Code, rec.Body)
	}
	rec = land(pv.Confirm.Token, ackJSON(pv, ""))
	if rec.Code != 201 {
		t.Fatalf("land %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID           int64 `json:"id"`
		Version      int64 `json:"version"`
		Notification struct {
			Status         string `json:"status"`
			Mode           string `json:"mode"`
			RecipientCount int    `json:"recipient_count"`
		} `json:"notification"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID == 0 || created.Notification.Mode != "none" || created.Notification.Status != "none" {
		t.Fatalf("created %s", rec.Body)
	}
	// 重放：令牌一次性。
	if rec = land(pv.Confirm.Token, ackJSON(pv, "")); rec.Code == 201 {
		t.Fatalf("replay created a second event: %s", rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1`, s.box); n != 1 {
		t.Fatalf("events after replay: %d", n)
	}
	// 账本只存收件人哈希，不含明文地址。
	if n := s.count(`SELECT count(*) FROM workspace.sync_notify_ledger WHERE mailbox_id=$1 AND status='unknown'`, s.box); n != 1 {
		t.Fatalf("ledger rows: %d", n)
	}

	// 更新：预览（changes 覆盖在存量之上）→ 落地。
	upPath := fmt.Sprintf("%s/%d", evBase, created.ID)
	changes := `{"summary":"Planning v2"}`
	pv, rec = s.preview(upPath+"/sync-preview", fmt.Sprintf(`{"op":"update","version":%d,"changes":%s}`, created.Version, changes))
	if rec.Code != 200 || !pv.Plan.Required || pv.Confirm == nil {
		t.Fatalf("update preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	putBody := fmt.Sprintf(`{"version":%d,"summary":"Planning v2","starts_at":"2027-02-01T09:00:00Z","ends_at":"2027-02-01T10:00:00Z","timezone":"UTC","attendees":["bob@ext.test"]}`, created.Version)
	// 落地内容与预览不同 ⇒ SYNC_CONFIRM_STALE，令牌不被烧掉。
	tampered := strings.Replace(putBody, "Planning v2", "Planning v3", 1)
	if rec = s.do(http.MethodPut, upPath, withAck(tampered, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token}); rec.Code != 409 || errCodeOf(rec) != "SYNC_CONFIRM_STALE" {
		t.Fatalf("tampered payload %d %s", rec.Code, rec.Body)
	}
	// 另一个会话拿到令牌也用不了（令牌绑定会话）。
	if rec = s.do(http.MethodPut, upPath, withAck(putBody, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token, "X-Test-Session": "session-two"}); rec.Code != 409 || errCodeOf(rec) != "SYNC_CONFIRM_STALE" {
		t.Fatalf("other session %d %s", rec.Code, rec.Body)
	}
	if rec = s.do(http.MethodPut, upPath, withAck(putBody, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token}); rec.Code != 200 {
		t.Fatalf("update land %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"notification"`) {
		t.Fatalf("update response lacks notification: %s", rec.Body)
	}

	// 删除（scope all）：无令牌 428；带令牌 200。
	var ver int64
	if err := s.f.pool.QueryRow(t.Context(), `SELECT version FROM mailbox_events WHERE id=$1`, created.ID).Scan(&ver); err != nil {
		t.Fatal(err)
	}
	delPath := fmt.Sprintf("%s?version=%d", upPath, ver)
	if rec = s.do(http.MethodDelete, delPath, "", nil); rec.Code != 428 {
		t.Fatalf("delete without token %d %s", rec.Code, rec.Body)
	}
	pv, rec = s.preview(upPath+"/sync-preview", fmt.Sprintf(`{"op":"delete","version":%d}`, ver))
	if rec.Code != 200 || !pv.Plan.Required || pv.Confirm == nil {
		t.Fatalf("delete preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	if rec = s.do(http.MethodDelete, delPath, `{"sync_ack":`+ackJSON(pv, "")+`}`, map[string]string{evToken: pv.Confirm.Token}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete land %d %s", rec.Code, rec.Body)
	}
}

// 口令复核（O-2）：错误口令 403 且令牌不被烧掉；正确口令通过。
func TestSyncSchedHTTPReauthPassword(t *testing.T) {
	s := newSchedHTTP(t, "none")
	body := eventJSON(s.cal, "Reauth", "bob@ext.test")
	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, body))
	if rec.Code != 200 || pv.Confirm == nil {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	hdr := map[string]string{evToken: pv.Confirm.Token}
	if rec = s.do(http.MethodPost, evBase, withAck(body, ackJSON(pv, "wrong-password")), hdr); rec.Code != 403 {
		t.Fatalf("wrong password %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE consumed_at IS NOT NULL`); n != 0 {
		t.Fatalf("a failed reauth burned the token (%d consumed)", n)
	}
	if rec = s.do(http.MethodPost, evBase, withAck(body, ackJSON(pv, "fixture-password")), hdr); rec.Code != 201 {
		t.Fatalf("right password %d %s", rec.Code, rec.Body)
	}
}

// 普通日历（没有可写链路）：行为不变——无令牌、无 notification 块。
func TestSyncSchedHTTPPlainCalendarUnchanged(t *testing.T) {
	s := newSchedHTTP(t, "none")
	var plain int64
	if err := s.f.pool.QueryRow(t.Context(), `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Plain') RETURNING id`, s.tenant, s.box).Scan(&plain); err != nil {
		t.Fatal(err)
	}
	rec := s.do(http.MethodPost, evBase, eventJSON(plain, "Plain", "bob@ext.test"), nil)
	if rec.Code != 201 || strings.Contains(rec.Body.String(), `"notification"`) {
		t.Fatalf("plain create %d %s", rec.Code, rec.Body)
	}
	pv, prec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, plain, eventJSON(plain, "Plain2", "bob@ext.test")))
	if prec.Code != 200 || pv.Plan.Required || pv.Confirm != nil {
		t.Fatalf("plain preview must not require confirmation: %d %s", prec.Code, prec.Body)
	}
	// 个人事件（无参会人）在链路日历里同样不需要令牌。
	if rec = s.do(http.MethodPost, evBase, eventJSON(s.cal, "Solo"), nil); rec.Code != 201 {
		t.Fatalf("personal event in linked calendar %d %s", rec.Code, rec.Body)
	}
}

// 参会人类事件：内容编辑被锁（ATTENDEE）；RSVP 走预览 + 令牌；本地备注只存本地。
func TestSyncSchedHTTPAttendeeClass(t *testing.T) {
	s := newSchedHTTP(t, "none")
	id := s.seedAttendeeEvent("att@x.test", "boss@ext.test", []string{s.addr, "carol@ext.test"})
	path := fmt.Sprintf("%s/%d", evBase, id)
	put := `{"version":1,"summary":"changed","starts_at":"2027-01-04T09:00:00Z","ends_at":"2027-01-04T10:00:00Z","timezone":"UTC","attendees":["` + s.addr + `","carol@ext.test"]}`
	rec := s.do(http.MethodPut, path, put, nil)
	if rec.Code != 403 || errCodeOf(rec) != "SYNC_ITEM_LOCKED" || detailsOf(rec)["lock_reason"] != "ATTENDEE" {
		t.Fatalf("attendee edit %d %s", rec.Code, rec.Body)
	}
	pv, prec := s.preview(path+"/sync-preview", `{"op":"rsvp","partstat":"accepted"}`)
	if prec.Code != 200 || !pv.Plan.Required || pv.Plan.Class != "attendee" || pv.Plan.RecipientCount != 1 || pv.Confirm == nil {
		t.Fatalf("rsvp preview %d %s", prec.Code, prec.Body)
	}
	// 无令牌 RSVP 被挡。
	if rec = s.do(http.MethodPost, path+"/rsvp", `{"partstat":"accepted"}`, nil); rec.Code != 428 {
		t.Fatalf("rsvp without token %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	rec = s.do(http.MethodPost, path+"/rsvp", withAck(`{"partstat":"accepted"}`, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"notification"`) {
		t.Fatalf("rsvp land %d %s", rec.Code, rec.Body)
	}

	// 本地备注：只存本地；超长 400；别人的 / 不存在的事件 404。
	notePath := path + "/local-note"
	if rec = s.do(http.MethodPut, notePath, `{"note":"remember the docs"}`, nil); rec.Code != 200 {
		t.Fatalf("note put %d %s", rec.Code, rec.Body)
	}
	if rec = s.do(http.MethodPut, notePath, `{"note":"`+strings.Repeat("x", 2001)+`"}`, nil); rec.Code != 400 {
		t.Fatalf("long note %d", rec.Code)
	}
	if n := s.count(`SELECT count(*) FROM workspace.event_local_notes WHERE mailbox_id=$1 AND note='remember the docs'`, s.box); n != 1 {
		t.Fatalf("note rows %d", n)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%remember the docs%'`); n != 0 {
		t.Fatalf("local note content leaked into audit: %d", n)
	}
	if rec = s.do(http.MethodPut, fmt.Sprintf("%s/%d/local-note", evBase, id+999), `{"note":"x"}`, nil); rec.Code != 404 {
		t.Fatalf("note on missing event %d", rec.Code)
	}
	if rec = s.do(http.MethodDelete, notePath, "", nil); rec.Code != 204 {
		t.Fatalf("note delete %d", rec.Code)
	}
	if n := s.count(`SELECT count(*) FROM workspace.event_local_notes`); n != 0 {
		t.Fatalf("note rows after delete %d", n)
	}
}

// 既有 iMIP 入口在受链路覆盖的日历上收敛：手动发邀请 409 SYNC_SCHEDULING_MANAGED；带 notify 的删除不会绕开确认流程。
func TestSyncSchedHTTPLegacyEntriesConverge(t *testing.T) {
	s := newSchedHTTP(t, "none")
	id, ver := s.createGoverned("Legacy", "bob@ext.test")
	if rec := s.do(http.MethodPost, fmt.Sprintf("%s/%d/invitations", evBase, id), `{"confirm":true}`, nil); rec.Code != 409 || errCodeOf(rec) != "SYNC_SCHEDULING_MANAGED" {
		t.Fatalf("invitations %d %s", rec.Code, rec.Body)
	}
	rec := s.do(http.MethodDelete, fmt.Sprintf("%s/%d?version=%d&notify=attendees", evBase, id, ver), "", nil)
	if rec.Code != 428 {
		t.Fatalf("legacy delete+notify without a token %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NULL`, id); n != 1 {
		t.Fatal("event deleted without a confirmation token")
	}
	if s.legacySends != 0 {
		t.Fatalf("the legacy iMIP pipeline sent %d invitations on a governed calendar", s.legacySends)
	}
}

// 导入进可写链路覆盖的日历：ORGANIZER / ATTENDEE 被剥离并计数；导入的永远是个人事件。
func TestSyncSchedHTTPImportStripsScheduling(t *testing.T) {
	s := newSchedHTTP(t, "none")
	// 让链路日历成为默认日历（resolveTargetCalendar 取最小 ID）。
	s.exec(`DELETE FROM mailbox_calendars WHERE mailbox_id=$1 AND id <> $2 AND NOT EXISTS (SELECT 1 FROM mailbox_events e WHERE e.calendar_id = mailbox_calendars.id)`, s.box, s.cal)
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:imp-1@ext.test\r\nDTSTAMP:20270101T000000Z\r\nDTSTART:20270201T090000Z\r\nDTEND:20270201T100000Z\r\nSUMMARY:Imported\r\nORGANIZER:mailto:boss@ext.test\r\nATTENDEE:mailto:" + s.addr + "\r\nATTENDEE:mailto:dave@ext.test\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	rec := s.do(http.MethodPost, "/api/v1/mailbox/calendars/import", ics, nil)
	if rec.Code != 201 {
		t.Fatalf("import %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Stripped  int    `json:"stripped_scheduling_fields"`
		Organizer string `json:"organizer"`
		Attendees []any  `json:"attendees"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Stripped != 3 || out.Organizer != "" || len(out.Attendees) != 0 {
		t.Fatalf("import response %s", rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1 AND organizer<>''`, s.box); n != 0 {
		t.Fatalf("organizer survived the import: %d", n)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_notify_ledger WHERE mailbox_id=$1`, s.box); n != 0 {
		t.Fatalf("an import planned notifications: %d", n)
	}
}

// 重复事件：this（只改一个实例，附带单实例覆盖）/ thisandfuture（拆分，两条通知）/ all。
func TestSyncSchedHTTPRecurringScopes(t *testing.T) {
	s := newSchedHTTP(t, "none")
	series := fmt.Sprintf(`{"calendar_id":%d,"summary":"Weekly","starts_at":"2027-03-01T09:00:00Z","ends_at":"2027-03-01T10:00:00Z","timezone":"UTC","rrule":"FREQ=WEEKLY;COUNT=6","attendees":["bob@ext.test"]}`, s.cal)
	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, series))
	if rec.Code != 200 || pv.Confirm == nil {
		t.Fatalf("series preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	rec = s.do(http.MethodPost, evBase, withAck(series, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	var created struct {
		ID      int64 `json:"id"`
		Version int64 `json:"version"`
	}
	if rec.Code != 201 {
		t.Fatalf("series create %d %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	path := fmt.Sprintf("%s/%d", evBase, created.ID)
	rid := "2027-03-08T09:00:00Z"

	// this：改一个实例。
	changes := `{"summary":"Moved once","starts_at":"2027-03-08T11:00:00Z","ends_at":"2027-03-08T12:00:00Z"}`
	pv, rec = s.preview(path+"/sync-preview", fmt.Sprintf(`{"op":"update","version":%d,"scope":"this","recurrence_id":%q,"changes":%s}`, created.Version, rid, changes))
	if rec.Code != 200 || pv.Plan.Scope != "this" || pv.Confirm == nil {
		t.Fatalf("this preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	put := fmt.Sprintf(`{"version":%d,"scope":"this","recurrence_id":%q,"summary":"Moved once","starts_at":"2027-03-08T11:00:00Z","ends_at":"2027-03-08T12:00:00Z","timezone":"UTC","attendees":["bob@ext.test"],"rrule":"FREQ=WEEKLY;COUNT=6"}`, created.Version, rid)
	rec = s.do(http.MethodPut, path, withAck(put, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 200 {
		t.Fatalf("this land %d %s", rec.Code, rec.Body)
	}
	var one struct {
		Version   int64 `json:"version"`
		Overrides []struct {
			Summary string `json:"summary"`
		} `json:"recurrence_overrides"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &one)
	if len(one.Overrides) != 1 || one.Overrides[0].Summary != "Moved once" {
		t.Fatalf("override missing: %s", rec.Body)
	}

	// thisandfuture：拆分成「截断原系列 + 新系列」，两条消息。
	changes = `{"summary":"Future","starts_at":"2027-03-15T09:00:00Z","ends_at":"2027-03-15T10:00:00Z"}`
	pv, rec = s.preview(path+"/sync-preview", fmt.Sprintf(`{"op":"update","version":%d,"scope":"thisandfuture","recurrence_id":"2027-03-15T09:00:00Z","changes":%s}`, one.Version, changes))
	if rec.Code != 200 || len(pv.Plans) != 2 || pv.Confirm == nil {
		t.Fatalf("thisandfuture preview %d %s", rec.Code, rec.Body)
	}
	hasRetype := false
	for _, f := range pv.Plans[0].RequiredAck {
		hasRetype = hasRetype || f == "retyped_count"
	}
	if !hasRetype {
		t.Fatalf("thisandfuture must require retyped_count: %v", pv.Plans[0].RequiredAck)
	}
	s.skipDwell()
	put = fmt.Sprintf(`{"version":%d,"scope":"thisandfuture","recurrence_id":"2027-03-15T09:00:00Z","summary":"Future","starts_at":"2027-03-15T09:00:00Z","ends_at":"2027-03-15T10:00:00Z","timezone":"UTC","attendees":["bob@ext.test"],"rrule":"FREQ=WEEKLY;COUNT=6"}`, one.Version)
	rec = s.do(http.MethodPut, path, withAck(put, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"new_event"`) {
		t.Fatalf("thisandfuture land %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1 AND deleted_at IS NULL`, s.box); n != 2 {
		t.Fatalf("series after split: %d", n)
	}
}

// 批量：令牌一枚、逐事件落地；超过上限（20）→ SYNC_BATCH_TOO_LARGE。
func TestSyncSchedHTTPBatch(t *testing.T) {
	s := newSchedHTTP(t, "none")
	items := make([]string, 0, 2)
	for i := range 2 {
		items = append(items, fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, eventJSON(s.cal, fmt.Sprintf("Batch %d", i), "bob@ext.test")))
	}
	req := `{"items":[` + strings.Join(items, ",") + `]}`
	pv, rec := s.preview(evBase+"/batch-sync-preview", req)
	if rec.Code != 200 || len(pv.Plans) != 2 || pv.Confirm == nil || pv.TotalRecipients != 1 {
		t.Fatalf("batch preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	// 无令牌：428。
	if rec = s.do(http.MethodPost, evBase+"/batch", req, nil); rec.Code != 428 {
		t.Fatalf("batch without a token %d %s", rec.Code, rec.Body)
	}
	body := withAck(req, ackJSON(pv, ""))
	if rec = s.do(http.MethodPost, evBase+"/batch", body, map[string]string{evToken: pv.Confirm.Token}); rec.Code != 200 {
		t.Fatalf("batch land %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1`, s.box); n != 2 {
		t.Fatalf("batch created %d", n)
	}
	many := make([]string, 0, 25)
	for i := range 25 {
		many = append(many, fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, eventJSON(s.cal, fmt.Sprintf("Many %d", i), "eve@ext.test")))
	}
	if _, rec = s.preview(evBase+"/batch-sync-preview", `{"items":[`+strings.Join(many, ",")+`]}`); rec.Code != 422 || errCodeOf(rec) != "SYNC_BATCH_TOO_LARGE" {
		t.Fatalf("oversized batch %d %s", rec.Code, rec.Body)
	}
}

// 确认疲劳 / 滥用：连续快速确认触发冷却（429 + Retry-After），且被拒的写入没有落库。
func TestSyncSchedHTTPConfirmFatigueCooldown(t *testing.T) {
	s := newSchedHTTP(t, "server")
	for i := range 5 {
		s.createGoverned(fmt.Sprintf("Rapid %d", i), fmt.Sprintf("p%d@sync.test", i))
	}
	body := eventJSON(s.cal, "Rapid six", "p9@sync.test")
	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, body))
	if rec.Code != 200 && rec.Code != 429 {
		t.Fatalf("preview %d %s", rec.Code, rec.Body)
	}
	if rec.Code == 200 {
		s.skipDwell()
		rec = s.do(http.MethodPost, evBase, withAck(body, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	}
	if rec.Code != 429 || errCodeOf(rec) != "SYNC_NOTIFY_RATE_LIMITED" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("sixth confirm %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM mailbox_events WHERE mailbox_id=$1`, s.box); n != 5 {
		t.Fatalf("events after cooldown: %d", n)
	}
}

// 令牌过期：410，且写入不发生。
func TestSyncSchedHTTPExpiredToken(t *testing.T) {
	s := newSchedHTTP(t, "none")
	body := eventJSON(s.cal, "Expiring", "bob@ext.test")
	pv, rec := s.preview(evBase+"/sync-preview", fmt.Sprintf(`{"op":"create","calendar_id":%d,"event":%s}`, s.cal, body))
	if rec.Code != 200 || pv.Confirm == nil {
		t.Fatalf("preview %d", rec.Code)
	}
	s.exec(`UPDATE workspace.sync_confirmations SET issued_at = now() - interval '20 minutes', earliest_consume_at = now() - interval '19 minutes', expires_at = now() - interval '1 minute' WHERE consumed_at IS NULL`)
	rec = s.do(http.MethodPost, evBase, withAck(body, ackJSON(pv, "")), map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 410 || errCodeOf(rec) != "SYNC_CONFIRM_EXPIRED" {
		t.Fatalf("expired %d %s", rec.Code, rec.Body)
	}
}

// 令牌不对外开放：未登录一律 401（预览 / 批量 / 重发 / 本地备注都挂在邮箱会话分组下），
// 其它协议入口（这里用原始 SQL 代表 CalDAV / EAS / 插件 / API Key 的写入）拿不到令牌，只会被数据库守卫拒绝。
func TestSyncSchedHTTPNoSessionNoToken(t *testing.T) {
	s := newSchedHTTP(t, "none")
	anon := map[string]string{"X-Test-Session": ""}
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, evBase + "/sync-preview"},
		{http.MethodPost, evBase + "/batch-sync-preview"},
		{http.MethodPost, evBase + "/batch"},
		{http.MethodPost, evBase + "/1/sync-preview"},
		{http.MethodPut, evBase + "/1/local-note"},
		{http.MethodDelete, evBase + "/1/local-note"},
		{http.MethodPost, "/api/v1/workspace/sync/notifications/1/resend"},
	} {
		if rec := s.do(c.method, c.path, `{}`, anon); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without a session = %d", c.method, c.path, rec.Code)
		}
	}
	id, _ := s.createGoverned("Guarded", "bob@ext.test")
	// 越过服务层的写入：既没有令牌 GUC 也不是引擎写者 ⇒ 守卫拒绝（CalDAV / EAS / 插件走的就是这条路）。
	if _, err := s.f.pool.Exec(t.Context(), `UPDATE mailbox_events SET attendees='["bob@ext.test","mallory@ext.test"]'::jsonb, version=version+1 WHERE id=$1`, id); err == nil {
		t.Fatal("raw attendee change accepted without a confirmation token")
	} else if !appcollab.IsSyncConfirmRequired(err) {
		t.Fatalf("raw write error: %v", err)
	}
}

// 管理员解除链路调度锁：超管 + Step-Up；疑似双发须显式确认。
func TestSyncSchedAdminUnlock(t *testing.T) {
	s := newSchedHTTP(t, "none")
	path := fmt.Sprintf("/console/workspace-sync/links/%d/unlock-scheduling", s.link)
	super := map[string]string{"X-Test-Role": "super", "X-UrMail-Step-Up": "good", "X-Test-Session": ""}
	s.exec(`UPDATE workspace.dav_sources SET sched_lock='DOUBLE_SEND_SUSPECTED' WHERE id=$1`, s.link)
	if rec := s.do(http.MethodPost, path, `{}`, map[string]string{"X-Test-Role": "plain", "X-UrMail-Step-Up": "good", "X-Test-Session": ""}); rec.Code != 403 {
		t.Fatalf("non-super %d", rec.Code)
	}
	if rec := s.do(http.MethodPost, path, `{}`, map[string]string{"X-Test-Role": "super", "X-Test-Session": ""}); rec.Code != 403 || errCodeOf(rec) != "STEP_UP_REQUIRED" {
		t.Fatalf("no step-up %d %s", rec.Code, rec.Body)
	}
	if rec := s.do(http.MethodPost, path, `{}`, super); rec.Code != 422 || errCodeOf(rec) != "SYNC_CONFIRM_ACK_REQUIRED" {
		t.Fatalf("double-send needs an ack %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.dav_sources WHERE id=$1 AND sched_lock<>''`, s.link); n != 1 {
		t.Fatal("link unlocked without acknowledgement")
	}
	rec := s.do(http.MethodPost, path, `{"acknowledge_double_send":true}`, super)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"unlocked":true`)) {
		t.Fatalf("unlock %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action='sync.scheduling.unlocked'`); n != 1 {
		t.Fatalf("unlock audit rows: %d", n)
	}
	if rec = s.do(http.MethodPost, fmt.Sprintf("/console/workspace-sync/links/%d/unlock-scheduling", s.link+999), `{}`, super); rec.Code != 404 {
		t.Fatalf("unknown link %d", rec.Code)
	}
}

// seedAttendeeEvent 以引擎写者身份写入一条参会人类事件（绕过调度守卫），返回事件 ID。
func (s *schedHTTP) seedAttendeeEvent(uid, organizer string, attendees []string) int64 {
	s.t.Helper()
	tx, err := s.f.pool.Begin(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(s.t.Context()) }()
	if _, err = tx.Exec(s.t.Context(), `SELECT set_config('urmail.dav_source_id',$1,true)`, fmt.Sprint(s.link)); err != nil {
		s.t.Fatal(err)
	}
	att, _ := json.Marshal(attendees)
	var id int64
	err = tx.QueryRow(s.t.Context(), `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees)
		VALUES($1,$2,$3,$4,'S',$5,$6,$7,$8::jsonb) RETURNING id`,
		s.tenant, s.box, s.cal, uid, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC), time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC), organizer, string(att)).Scan(&id)
	if err != nil {
		s.t.Fatal(err)
	}
	if err = tx.Commit(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	return id
}
