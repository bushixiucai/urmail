package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type trashHTTPEnv struct {
	t        *testing.T
	pool     *db.Pool
	router   *gin.Engine
	tenant   int64
	boxA     int64
	boxB     int64
	calA     int64
	calB     int64
	bookA    int64
	backfill *trash.Backfill
}

func newTrashHTTPEnv(t *testing.T) *trashHTTPEnv {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	e := &trashHTTPEnv{t: t, pool: platform}
	var brand, domain int64
	scan := func(dest any, sql string, args ...any) {
		t.Helper()
		if err := platform.QueryRow(ctx, sql, args...).Scan(dest); err != nil {
			t.Fatalf("%.70s: %v", sql, err)
		}
	}
	scan(&brand, `INSERT INTO brands(slug,name) VALUES('th','TH') RETURNING id`)
	scan(&e.tenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'TH','th','active') RETURNING id`, brand)
	scan(&domain, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'th.test','active','p',now()) RETURNING id`, e.tenant)
	scan(&e.boxA, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'a','a@th.test','x','active') RETURNING id`, e.tenant, domain)
	scan(&e.boxB, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'b','b@th.test','x','active') RETURNING id`, e.tenant, domain)
	scan(&e.calA, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Work') RETURNING id`, e.tenant, e.boxA)
	scan(&e.calB, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Work') RETURNING id`, e.tenant, e.boxB)
	scan(&e.bookA, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'Friends') RETURNING id`, e.tenant, e.boxA)

	e.backfill = trash.NewBackfill(platform, 4000)
	member := &WorkspaceTrashHandler{PlatformPool: platform}
	admin := &TrashBackfillAdminHandler{
		PlatformPool: platform,
		Backfill:     e.backfill,
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "good" {
				return "", errors.New("bad token")
			}
			return "password", nil
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		// 模拟 RequireMailboxAuth：X-Test-Mailbox 选择会话邮箱（缺省即未登录）；X-Test-Role 选择管理员类型。
		switch c.GetHeader("X-Test-Mailbox") {
		case "a":
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: e.tenant, MailboxID: e.boxA})
		case "b":
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: e.tenant, MailboxID: e.boxB})
		}
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 1, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "plain":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 2, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	RegisterTrashRoutes(r, member)
	admin.RegisterConsoleRoutes(r.Group("/console"))
	e.router = r
	return e
}

func (e *trashHTTPEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), sql, args...); err != nil {
		e.t.Fatalf("%.70s: %v", sql, err)
	}
}

func (e *trashHTTPEnv) count(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.pool.QueryRow(e.t.Context(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%.70s: %v", sql, err)
	}
	return n
}

func (e *trashHTTPEnv) trashedEvent(box, cal int64, uid string) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(e.t.Context(), `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,status)
		VALUES($1,$2,$3,$4,$5,now(),now()+interval '1 hour','tentative') RETURNING id`, e.tenant, box, cal, uid, "S "+uid).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id)
	return id
}

func (e *trashHTTPEnv) do(mailbox, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, nil)
	if mailbox != "" {
		req.Header.Set("X-Test-Mailbox", mailbox)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func trashErrCode(w *httptest.ResponseRecorder) string {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error.Code
}

func TestWorkspaceTrashHTTPListRestorePurgeAndPermissions(t *testing.T) {
	e := newTrashHTTPEnv(t)
	mine := e.trashedEvent(e.boxA, e.calA, "mine")
	theirs := e.trashedEvent(e.boxB, e.calB, "theirs")

	// 没有邮箱会话：一律 401，不泄露任何内容。
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/workspace/trash?kind=event"},
		{http.MethodPost, "/workspace/trash/event/" + strconv.FormatInt(mine, 10) + "/restore"},
		{http.MethodDelete, "/workspace/trash/event/" + strconv.FormatInt(mine, 10)},
		{http.MethodDelete, "/workspace/trash?kind=event"},
	} {
		if w := e.do("", c.method, c.path, nil); w.Code != http.StatusUnauthorized || trashErrCode(w) != "MAILBOX_AUTHORIZATION_DENIED" {
			t.Fatalf("%s %s without a session = %d %s", c.method, c.path, w.Code, w.Body)
		}
	}

	w := e.do("a", http.MethodGet, "/workspace/trash?kind=event", nil)
	var page struct {
		Items []struct {
			ID             int64  `json:"id"`
			Kind           string `json:"kind"`
			Title          string `json:"title"`
			CollectionName string `json:"collection_name"`
			DaysLeft       int    `json:"days_left"`
			TrashedBy      string `json:"trashed_by"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK || len(page.Items) != 1 {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	if it := page.Items[0]; it.ID != mine || it.Kind != "event" || it.Title != "S mine" || it.CollectionName != "Work" || it.DaysLeft < 29 || it.TrashedBy != "member" {
		t.Fatalf("item = %+v", it)
	}
	if bytes.Contains(w.Body.Bytes(), []byte("theirs")) {
		t.Fatal("another mailbox's trash leaked")
	}
	for _, bad := range []string{"/workspace/trash", "/workspace/trash?kind=note", "/workspace/trash?kind=event&limit=0", "/workspace/trash?kind=event&cursor=%21%21"} {
		if w = e.do("a", http.MethodGet, bad, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d", bad, w.Code)
		}
	}

	// 跨邮箱：恢复 / 永久删除 / 清空都碰不到别人的条目（404，且条目原封不动）。
	other := strconv.FormatInt(theirs, 10)
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/"+other+"/restore", nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-mailbox restore = %d %s", w.Code, w.Body)
	}
	if w = e.do("a", http.MethodDelete, "/workspace/trash/event/"+other, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-mailbox purge = %d", w.Code)
	}
	if w = e.do("a", http.MethodDelete, "/workspace/trash?kind=event", nil); w.Code != http.StatusNoContent {
		t.Fatalf("empty = %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NOT NULL`, theirs) != 1 {
		t.Fatal("B's tombstone must survive A's actions")
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, mine) != 0 {
		t.Fatal("A's empty must delete A's tombstone")
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action='sync.trash.purged' AND tenant_id=$1`, e.tenant) != 1 {
		t.Fatal("purge must be audited")
	}

	// 恢复：200 与冻结的响应字段；UID 冲突 409；作为副本恢复；过期 410。
	restoreMe := e.trashedEvent(e.boxA, e.calA, "restore-me")
	w = e.do("a", http.MethodPost, "/workspace/trash/event/"+strconv.FormatInt(restoreMe, 10)+"/restore", nil)
	var res struct {
		Restored          bool  `json:"restored"`
		ID                int64 `json:"id"`
		RecreatedUpstream bool  `json:"recreated_upstream"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK || !res.Restored || res.ID != restoreMe || res.RecreatedUpstream {
		t.Fatalf("restore = %d %s", w.Code, w.Body)
	}
	conflict := e.trashedEvent(e.boxA, e.calA, "dup")
	var live int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at) VALUES($1,$2,$3,'dup','live',now(),now()+interval '1 hour') RETURNING id`, e.tenant, e.boxA, e.calA).Scan(&live); err != nil {
		t.Fatal(err)
	}
	cid := strconv.FormatInt(conflict, 10)
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/"+cid+"/restore", nil); w.Code != http.StatusConflict || trashErrCode(w) != "TRASH_RESTORE_CONFLICT" {
		t.Fatalf("conflicting restore = %d %s", w.Code, w.Body)
	}
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/"+cid+"/restore?as_copy=1", nil); w.Code != http.StatusOK {
		t.Fatalf("copy restore = %d %s", w.Code, w.Body)
	}
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/"+cid+"/restore?as_copy=maybe", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad as_copy = %d", w.Code)
	}
	expired := e.trashedEvent(e.boxA, e.calA, "expired")
	e.exec(`UPDATE mailbox_events SET purge_after = now() - interval '1 hour' WHERE id=$1`, expired)
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/"+strconv.FormatInt(expired, 10)+"/restore", nil); w.Code != http.StatusGone || trashErrCode(w) != "TRASH_EXPIRED" {
		t.Fatalf("expired restore = %d %s", w.Code, w.Body)
	}
	if w = e.do("a", http.MethodPost, "/workspace/trash/event/abc/restore", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action='sync.trash.restored' AND tenant_id=$1`, e.tenant) != 2 {
		t.Fatal("both restores must be audited")
	}

	// 联系人与单条永久删除。
	var ct int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name) VALUES($1,$2,$3,'Ada') RETURNING id`, e.tenant, e.boxA, e.bookA).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE mailbox_contacts SET deleted_at=now(), version=version+1 WHERE id=$1`, ct)
	if w = e.do("a", http.MethodDelete, "/workspace/trash/contact/"+strconv.FormatInt(ct, 10), nil); w.Code != http.StatusNoContent {
		t.Fatalf("purge contact = %d %s", w.Code, w.Body)
	}
	if w = e.do("a", http.MethodDelete, "/workspace/trash/contact/"+strconv.FormatInt(ct, 10), nil); w.Code != http.StatusNotFound {
		t.Fatalf("second purge = %d", w.Code)
	}
}

func TestTrashBackfillAdminHTTP(t *testing.T) {
	e := newTrashHTTPEnv(t)
	stepUp := map[string]string{"X-Test-Role": "super", "X-UrMail-Step-Up": "good"}
	const status = "/console/workspace-sync/trash-backfill"

	// 状态：仅超管；未启动时是空聚合。
	if w := e.do("", http.MethodGet, status, nil); w.Code != http.StatusForbidden {
		t.Fatalf("anonymous status = %d", w.Code)
	}
	if w := e.do("", http.MethodGet, status, map[string]string{"X-Test-Role": "plain"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-super status = %d", w.Code)
	}
	if w := e.do("", http.MethodGet, status, map[string]string{"X-Test-Role": "super"}); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"started":false`)) {
		t.Fatalf("status before start = %d %s", w.Code, w.Body)
	}
	// 控制：非超管 / 缺 Step-Up / 令牌无效都拒绝；未启动时 409。
	if w := e.do("", http.MethodPost, status+"/pause", map[string]string{"X-Test-Role": "plain", "X-UrMail-Step-Up": "good"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-super pause = %d", w.Code)
	}
	if w := e.do("", http.MethodPost, status+"/pause", map[string]string{"X-Test-Role": "super"}); w.Code != http.StatusForbidden || trashErrCode(w) != "STEP_UP_REQUIRED" {
		t.Fatalf("pause without step-up = %d %s", w.Code, w.Body)
	}
	if w := e.do("", http.MethodPost, status+"/pause", map[string]string{"X-Test-Role": "super", "X-UrMail-Step-Up": "stale"}); w.Code != http.StatusForbidden || trashErrCode(w) != "STEP_UP_INVALID" {
		t.Fatalf("pause with a bad token = %d %s", w.Code, w.Body)
	}
	if w := e.do("", http.MethodPost, status+"/pause", stepUp); w.Code != http.StatusConflict {
		t.Fatalf("pause before the backfill started = %d %s", w.Code, w.Body)
	}

	// 造一条存量墓碑并让清理器启动。
	id := e.trashedEvent(e.boxA, e.calA, "legacy")
	e.exec(`UPDATE mailbox_events SET deleted_at = now() - interval '90 days', trashed_by='', purge_after=NULL WHERE id=$1`, id)
	if _, err := e.backfill.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := e.do("", http.MethodPost, status+"/pause", stepUp)
	var st struct {
		Stage       string `json:"stage"`
		PauseReason string `json:"pause_reason"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != http.StatusOK || st.Stage != "paused" || st.PauseReason != "OPERATOR" {
		t.Fatalf("pause = %d %s", w.Code, w.Body)
	}
	if w = e.do("", http.MethodPost, status+"/resume", stepUp); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"stage":"`)) || bytes.Contains(w.Body.Bytes(), []byte(`"stage":"paused"`)) {
		t.Fatalf("resume = %d %s", w.Code, w.Body)
	}
	if w = e.do("", http.MethodPost, status+"/resume", stepUp); w.Code != http.StatusConflict {
		t.Fatalf("resume while running = %d", w.Code)
	}
	if w = e.do("", http.MethodPost, status+"/frobnicate", stepUp); w.Code != http.StatusNotFound {
		t.Fatalf("unknown action = %d", w.Code)
	}
	if w = e.do("", http.MethodPost, status+"/abort", stepUp); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"stage":"aborted"`)) {
		t.Fatalf("abort = %d %s", w.Code, w.Body)
	}
	var by string
	if err := e.pool.QueryRow(t.Context(), `SELECT detail->>'by' FROM audit_logs WHERE action='trash.backfill.aborted'`).Scan(&by); err != nil || by != "admin:1" {
		t.Fatalf("abort audit actor = %q err=%v", by, err)
	}
	// 响应只含聚合，不含条目内容。
	w = e.do("", http.MethodGet, status, map[string]string{"X-Test-Role": "super"})
	if bytes.Contains(w.Body.Bytes(), []byte("legacy")) && bytes.Contains(w.Body.Bytes(), []byte("S legacy")) {
		t.Fatalf("status leaked item content: %s", w.Body)
	}
}
