package caldav

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// TestSyncCollectionAfterTrashPurgeForcesFullResync：回收站清理后，落后于 floor 的旧 sync-token 得到
// valid-sync-token（客户端全量重同步），而不是悄悄丢掉被清理条目的删除通知；重同步拿到的新令牌不会再被判失效（无限重同步循环）。
func TestSyncCollectionAfterTrashPurgeForcesFullResync(t *testing.T) {
	f := newPGFixture(t)
	restore := trash.UseFloorSource(trash.TxFloors{Tx: f.tx})
	t.Cleanup(restore)
	ctx := t.Context()

	for _, name := range []string{"e1", "e2", "e3"} {
		if w := dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/"+name+".ics", singleICS, nil); w.Code != http.StatusCreated {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
	w := dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(""), nil)
	staleDevice := between(w.Body.String(), `<D:sync-token>`, `</D:sync-token>`) // 看过三个事件、还没听说 e1 被删除的设备
	if staleDevice == "" {
		t.Fatal("no initial token")
	}
	if w = dav(t, f, f.sessionA, http.MethodDelete, "/caldav/calendar/e1.ics", "", nil); w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(staleDevice), nil)
	if !strings.Contains(w.Body.String(), `404 Not Found`) {
		t.Fatal("before the purge the delete must be delivered", w.Body.String())
	}
	upToDate := between(w.Body.String(), `<D:sync-token>`, `</D:sync-token>`) // 已经收到 e1 删除通知的设备

	// 回收站清理 e1：墓碑与其 change 行被永久删除，floor 前进到被清理的最大 change id。
	var id int64
	if err := f.tx.QueryRow(ctx, `UPDATE mailbox_events SET purge_after = now() - interval '1 hour'
		WHERE mailbox_id=$1 AND uid=$2 AND deleted_at IS NOT NULL RETURNING id`, f.mailboxA, "e1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if n, err := trash.PurgeInTx(ctx, f.tx, trash.Owner{TenantID: f.tenant, MailboxID: f.mailboxA}, trash.KindEvent, []int64{id}); err != nil || n != 1 {
		t.Fatalf("purge = %d %v", n, err)
	}

	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(staleDevice), nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `valid-sync-token`) {
		t.Fatalf("stale token after purge = %d %s, want 403 valid-sync-token", w.Code, w.Body.String())
	}
	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(upToDate), nil)
	if w.Code != http.StatusMultiStatus {
		t.Fatalf("a device that already saw the delete must stay valid: %d %s", w.Code, w.Body.String())
	}
	// 另一个邮箱不受影响：它自己的令牌依旧有效。
	if w = dav(t, f, f.sessionB, `REPORT`, "/caldav/calendar/", syncBody(""), nil); w.Code != http.StatusMultiStatus {
		t.Fatalf("mailbox B: %d", w.Code)
	}

	// 全量重同步：只剩 e2 / e3，令牌可继续增量使用（不会因为落在被清理的空洞里再次失效）。
	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(""), nil)
	body := w.Body.String()
	if w.Code != http.StatusMultiStatus || strings.Contains(body, "e1.ics") || !strings.Contains(body, "e2.ics") || !strings.Contains(body, "e3.ics") {
		t.Fatalf("full resync = %d %s", w.Code, body)
	}
	fresh := between(body, `<D:sync-token>`, `</D:sync-token>`)
	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(fresh), nil)
	if w.Code != http.StatusMultiStatus || strings.Contains(w.Body.String(), "<D:response>") {
		t.Fatalf("incremental sync with the fresh token = %d %s, want an empty 207 (no resync loop)", w.Code, w.Body.String())
	}
	// 新的变化仍能增量送达。
	if w = dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/e4.ics", singleICS, nil); w.Code != http.StatusCreated {
		t.Fatal(w.Code)
	}
	w = dav(t, f, f.sessionA, `REPORT`, "/caldav/calendar/", syncBody(fresh), nil)
	if !strings.Contains(w.Body.String(), "e4.ics") || strings.Contains(w.Body.String(), "e2.ics") {
		t.Fatalf("incremental delivery after resync: %s", w.Body.String())
	}
}
