package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// M5 前后端对齐：event.sync 块与删除响应的撤销入口（A1 / A7）。

// 链路日历上的事件携带 sync 块（class / lock_reason / link_id / writable）；普通日历上没有。
func TestSyncSchedHTTPListEventsCarriesSyncBlock(t *testing.T) {
	s := newSchedHTTP(t, "none")
	s.r.GET(evBase, MailboxCalendarHandler{Native: s.f.native, Pool: s.f.pool, Service: appcollab.Service{Q: store.New(s.f.pool)}, Sched: s.svc, Vault: s.f.native.Vault}.ListEvents)

	organizerID, _ := s.createGoverned("Planning", "bob@ext.test")
	if rec := s.do(http.MethodPost, evBase, eventJSON(s.cal, "Solo"), nil); rec.Code != 201 {
		t.Fatalf("personal create %d %s", rec.Code, rec.Body)
	}
	var plain int64
	if err := s.f.pool.QueryRow(t.Context(), `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Plain') RETURNING id`, s.tenant, s.box).Scan(&plain); err != nil {
		t.Fatal(err)
	}
	if rec := s.do(http.MethodPost, evBase, eventJSON(plain, "OnPlain", "bob@ext.test"), nil); rec.Code != 201 {
		t.Fatalf("plain-calendar create %d %s", rec.Code, rec.Body)
	}

	rec := s.do(http.MethodGet, evBase+"?start=2027-01-01T00:00:00Z&end=2027-03-01T00:00:00Z", "", nil)
	if rec.Code != 200 {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Events []struct {
			ID         int64  `json:"id"`
			Summary    string `json:"summary"`
			CalendarID int64  `json:"calendar_id"`
			Sync       *struct {
				Class      string `json:"class"`
				LockReason string `json:"lock_reason"`
				LinkID     int64  `json:"link_id"`
				Writable   bool   `json:"writable"`
			} `json:"sync"`
		} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v %s", err, rec.Body)
	}
	seen := map[string]bool{}
	for _, it := range out.Events {
		seen[it.Summary] = true
		switch it.Summary {
		case "Planning":
			if it.ID != organizerID || it.Sync == nil || it.Sync.Class != "organizer" || it.Sync.LinkID != s.link || !it.Sync.Writable || it.Sync.LockReason != "" {
				t.Fatalf("organizer sync block = %+v (%s)", it.Sync, rec.Body)
			}
		case "Solo":
			if it.Sync == nil || it.Sync.Class != "personal" || !it.Sync.Writable {
				t.Fatalf("personal sync block = %+v", it.Sync)
			}
		case "OnPlain":
			if it.Sync != nil {
				t.Fatalf("event on a plain calendar must not carry a sync block: %+v", it.Sync)
			}
		}
	}
	for _, want := range []string{"Planning", "Solo", "OnPlain"} {
		if !seen[want] {
			t.Fatalf("event %q missing from %s", want, rec.Body)
		}
	}

	// 参会人类事件：class=attendee（RSVP 可写，内容编辑由 Apply 拒绝）；他人组织且本人不在场：FOREIGN 锁。
	attID := s.seedAttendeeEvent("att-uid-1", "boss@ext.test", []string{s.addr, "carol@ext.test"})
	foreignID := s.seedAttendeeEvent("foreign-uid-1", "boss@ext.test", []string{"carol@ext.test", "dave@ext.test"})
	rec = s.do(http.MethodGet, evBase+"?start=2027-01-01T00:00:00Z&end=2027-03-01T00:00:00Z", "", nil)
	if rec.Code != 200 {
		t.Fatalf("list2 %d %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	found := 0
	for _, it := range out.Events {
		switch it.ID {
		case attID:
			found++
			if it.Sync == nil || it.Sync.Class != "attendee" || it.Sync.LockReason != "" || !it.Sync.Writable {
				t.Fatalf("attendee sync block = %+v", it.Sync)
			}
		case foreignID:
			found++
			if it.Sync == nil || it.Sync.Class != "foreign" || it.Sync.LockReason != "FOREIGN" || it.Sync.Writable {
				t.Fatalf("foreign sync block = %+v", it.Sync)
			}
		}
	}
	if found != 2 {
		t.Fatalf("seeded events not all listed (%d/2): %s", found, rec.Body)
	}
}

// 删除响应带撤销入口：outbox_id 指向刚入队的「删除」出站项；undo_until 是 10 分钟窗口终点。
func TestSyncSchedHTTPDeleteReturnsUndoEntry(t *testing.T) {
	s := newSchedHTTP(t, "none")
	id, ver := s.createGoverned("Undoable", "bob@ext.test")
	upPath := fmt.Sprintf("%s/%d", evBase, id)
	delPath := fmt.Sprintf("%s?version=%d", upPath, ver)
	pv, rec := s.preview(upPath+"/sync-preview", fmt.Sprintf(`{"op":"delete","version":%d}`, ver))
	if rec.Code != 200 || pv.Confirm == nil {
		t.Fatalf("delete preview %d %s", rec.Code, rec.Body)
	}
	s.skipDwell()
	rec = s.do(http.MethodDelete, delPath, `{"sync_ack":`+ackJSON(pv, "")+`}`, map[string]string{evToken: pv.Confirm.Token})
	if rec.Code != 200 {
		t.Fatalf("delete land %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Deleted   bool    `json:"deleted"`
		OutboxID  int64   `json:"outbox_id"`
		UndoUntil *string `json:"undo_until"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.Deleted {
		t.Fatalf("delete body %v %s", err, rec.Body)
	}
	if out.OutboxID == 0 || out.UndoUntil == nil || *out.UndoUntil == "" {
		t.Fatalf("delete response lacks the undo entry: %s", rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_outbox WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND op_hint='delete' AND local_id=$4`, out.OutboxID, s.tenant, s.box, id); n != 1 {
		t.Fatalf("outbox_id %d does not point at this event's delete op (%d)", out.OutboxID, n)
	}
}

// ---- WorkspaceSyncHandler（成员问题列表 / 同意 / 管理员诊断与死信重放）----

type syncHandlerHTTP struct {
	*schedHTTP
	r *gin.Engine
}

func newSyncHandlerHTTP(t *testing.T) *syncHandlerHTTP {
	t.Helper()
	s := newSchedHTTP(t, "none")
	eng, err := engine.New(engine.Config{Pool: s.f.pool})
	if err != nil {
		t.Fatal(err)
	}
	h := &WorkspaceSyncHandler{Engine: eng, Auth: s.f.native.Auth, StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
		if tok != "good" {
			return "", errors.New("bad token")
		}
		return "password", nil
	}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if sess := c.GetHeader("X-Test-Session"); sess != "" {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: s.tenant, MailboxID: s.box, Address: s.addr, TokenHash: sess})
		}
		c.Set(middleware.ContextTenantID, s.tenant)
		c.Set(middleware.ContextUserID, int64(9))
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 9, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "plain":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 8, Permissions: []string{rbac.PermPluginsRead}, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	RegisterSyncRoutes(r.Group("/api/v1"), r.Group("/console"), h)
	return &syncHandlerHTTP{schedHTTP: s, r: r}
}

func (s *syncHandlerHTTP) call(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequestWithContext(s.t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.r.ServeHTTP(rec, req)
	return rec
}

func (s *syncHandlerHTTP) member() map[string]string {
	return map[string]string{"X-Test-Session": "session-one"}
}

// A4：同意哈希由服务端权威定义——随便一个 64 位十六进制不是同意。
func TestSyncHandlerPatchConsentIsPinned(t *testing.T) {
	s := newSyncHandlerHTTP(t)
	path := fmt.Sprintf("/api/v1/workspace/dav-sources/%d/sync", s.link)
	bogus := strings.Repeat("ab", 32)
	if rec := s.call(http.MethodPatch, path, `{"consent":{"version":"m5-v1","sha256":"`+bogus+`"}}`, s.member()); rec.Code != 403 || errCodeOf(rec) != "SYNC_NOT_CONSENTED" {
		t.Fatalf("bogus digest %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(http.MethodPatch, path, `{"consent":{"version":"v1","sha256":"`+bogus+`"}}`, s.member()); rec.Code != 403 || errCodeOf(rec) != "SYNC_NOT_CONSENTED" {
		t.Fatalf("unknown version %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(http.MethodPatch, path, `{"consent":{"version":"m5-v1","sha256":"short"}}`, s.member()); rec.Code != 400 {
		t.Fatalf("malformed digest %d %s", rec.Code, rec.Body)
	}
	digest, ok := synctypes.ConsentDigest(synctypes.ConsentVersionM5V1)
	if !ok {
		t.Fatal("m5-v1 digest missing")
	}
	// 摘要正确时通过同意闸门（后续是否成功取决于拓扑等，不是 403 同意错误）。
	if rec := s.call(http.MethodPatch, path, `{"consent":{"version":"m5-v1","sha256":"`+digest+`"}}`, s.member()); rec.Code == 403 && errCodeOf(rec) == "SYNC_NOT_CONSENTED" {
		t.Fatalf("a correct consent digest was rejected: %s", rec.Body)
	}
}

func (s *syncHandlerHTTP) seedHeld(n int) int64 {
	s.t.Helper()
	s.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,hold_reason)
		SELECT $1,$2,$3,'calendar',1000+g,'delete',1,'held','MASS_DELETE' FROM generate_series(1,$4) g`, s.tenant, s.box, s.link, n)
	var first int64
	if err := s.f.pool.QueryRow(s.t.Context(), `SELECT min(id) FROM workspace.sync_outbox WHERE source_id=$1`, s.link).Scan(&first); err != nil {
		s.t.Fatal(err)
	}
	return first
}

// A3：超过阈值（200）的批量删除确认必须带并核验口令；少量不要求，但带了就必须正确。
func TestSyncHandlerConfirmMassDeleteReauth(t *testing.T) {
	s := newSyncHandlerHTTP(t)
	first := s.seedHeld(engine.MassDeleteReauthThreshold + 1)
	path := fmt.Sprintf("/api/v1/workspace/sync/issues/o%d/confirm", first)
	mkHdr := s.member()
	if rec := s.call(http.MethodPost, path, `{}`, mkHdr); rec.Code != 403 {
		t.Fatalf("no password %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(http.MethodPost, path, `{"reauth_password":"nope"}`, mkHdr); rec.Code != 403 {
		t.Fatalf("wrong password %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1 AND status='held'`, s.link); n != engine.MassDeleteReauthThreshold+1 {
		t.Fatalf("a refused confirm released rows: %d held", n)
	}
	if rec := s.call(http.MethodPost, path, `{"reauth_password":"`+s.f.password+`"}`, mkHdr); rec.Code != 200 {
		t.Fatalf("right password %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1 AND status='held'`, s.link); n != 0 {
		t.Fatalf("confirm left %d rows held", n)
	}
}

func TestSyncHandlerConfirmSmallBatchNeedsNoPasswordButChecksOneIfGiven(t *testing.T) {
	s := newSyncHandlerHTTP(t)
	first := s.seedHeld(3)
	path := fmt.Sprintf("/api/v1/workspace/sync/issues/o%d/confirm", first)
	if rec := s.call(http.MethodPost, path, `{"reauth_password":"nope"}`, s.member()); rec.Code != 403 {
		t.Fatalf("a supplied wrong password must be rejected %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(http.MethodPost, path, `{}`, s.member()); rec.Code != 200 {
		t.Fatalf("small batch without password %d %s", rec.Code, rec.Body)
	}
	// 未登录：拒绝。
	if rec := s.call(http.MethodPost, path, `{}`, nil); rec.Code != 401 && rec.Code != 403 {
		t.Fatalf("no session %d", rec.Code)
	}
}

// A6：熔断 / 死信诊断只读（plugins:read），重放要超管 + Step-Up，且写审计。
func TestSyncHandlerAdminDiagnosticsAndReplay(t *testing.T) {
	s := newSyncHandlerHTTP(t)
	s.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,attempts,last_error_code)
		VALUES($1,$2,$3,'calendar',77,'upsert',1,'dead',9,'SYNC_UPSTREAM_5XX')`, s.tenant, s.box, s.link)
	var dead int64
	if err := s.f.pool.QueryRow(t.Context(), `SELECT id FROM workspace.sync_outbox WHERE local_id=77`).Scan(&dead); err != nil {
		t.Fatal(err)
	}
	diag := "/console/workspace-sync/diagnostics"
	if rec := s.call(http.MethodGet, diag, "", nil); rec.Code != 403 && rec.Code != 401 {
		t.Fatalf("anonymous diagnostics %d", rec.Code)
	}
	rec := s.call(http.MethodGet, diag, "", map[string]string{"X-Test-Role": "plain"})
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("diagnostics %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	var d struct {
		DeadLetters []struct {
			ID         int64  `json:"id"`
			Replayable bool   `json:"replayable"`
			ErrorCode  string `json:"error_code"`
		} `json:"dead_letters"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || len(d.DeadLetters) != 1 || d.DeadLetters[0].ID != dead || !d.DeadLetters[0].Replayable {
		t.Fatalf("dead letters %v %s", err, rec.Body)
	}
	if rec = s.call(http.MethodGet, diag+"?limit=0", "", map[string]string{"X-Test-Role": "plain"}); rec.Code != 400 {
		t.Fatalf("limit=0 %d", rec.Code)
	}

	replay := fmt.Sprintf("/console/workspace-sync/dead-letters/%d/replay", dead)
	if rec = s.call(http.MethodPost, replay, `{}`, map[string]string{"X-Test-Role": "plain", "X-UrMail-Step-Up": "good"}); rec.Code != 403 {
		t.Fatalf("non-super replay %d", rec.Code)
	}
	if rec = s.call(http.MethodPost, replay, `{}`, map[string]string{"X-Test-Role": "super"}); rec.Code != 403 || errCodeOf(rec) != "STEP_UP_REQUIRED" {
		t.Fatalf("replay without step-up %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_outbox WHERE id=$1 AND status='dead'`, dead); n != 1 {
		t.Fatal("a refused replay changed the row")
	}
	super := map[string]string{"X-Test-Role": "super", "X-UrMail-Step-Up": "good"}
	if rec = s.call(http.MethodPost, replay, `{}`, super); rec.Code != 200 {
		t.Fatalf("replay %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM workspace.sync_outbox WHERE id=$1 AND status='pending' AND attempts=0`, dead); n != 1 {
		t.Fatal("replay did not reset the row")
	}
	if n := s.count(`SELECT count(*) FROM audit_logs WHERE action='sync.dead_letter.replayed'`); n != 1 {
		t.Fatalf("replay audit rows: %d", n)
	}
	if rec = s.call(http.MethodPost, replay, `{}`, super); rec.Code != 409 {
		t.Fatalf("replaying a non-dead row %d", rec.Code)
	}
	if rec = s.call(http.MethodPost, "/console/workspace-sync/dead-letters/999999/replay", `{}`, super); rec.Code != 404 {
		t.Fatalf("unknown dead letter %d", rec.Code)
	}
}
