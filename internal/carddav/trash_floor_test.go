package carddav

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// TestSyncAfterTrashPurgeForcesFullResync：回收站清理后，落后于 floor 的旧 sync-token 得到 valid-sync-token，
// 客户端全量重同步；重同步拿到的新令牌不会因为落在被清理的空洞里再次失效（无限重同步循环）。
func TestSyncAfterTrashPurgeForcesFullResync(t *testing.T) {
	f := newCarddavFixture(t)
	ctx := t.Context()
	restore := trash.UseFloorSource(trash.NewPoolFloors(f.pool))
	t.Cleanup(restore)
	base := "/api/v1/carddav/" + itoa(f.mailboxA) + "/"
	card := func(name string) string { return "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:" + name + "\r\nEND:VCARD\r\n" }
	report := func(token string) string {
		return `<D:sync-collection xmlns:D="DAV:"><D:sync-token>` + token + `</D:sync-token><D:sync-level>1</D:sync-level></D:sync-collection>`
	}
	resources := make([]string, 0, 3)
	for _, name := range []string{"c1", "c2", "c3"} {
		put := f.do(t, http.MethodPut, base+name+".vcf", card("Contact "+name), nil, true) //nolint:bodyclose // fixture cleanup owns response bodies.
		if put.StatusCode != http.StatusCreated {
			t.Fatal(name, put.StatusCode)
		}
		resources = append(resources, put.Header.Get("Location"))
	}
	staleDevice := tokenFrom(readAll(t, f.do(t, "REPORT", base, report(""), nil, true))) //nolint:bodyclose // fixture cleanup owns response bodies.
	if staleDevice == "" {
		t.Fatal("missing initial token")
	}
	if resp := f.do(t, http.MethodDelete, resources[0], "", nil, true); resp.StatusCode != http.StatusNoContent { //nolint:bodyclose // fixture cleanup owns response bodies.
		t.Fatal(resp.StatusCode)
	}
	raw := readAll(t, f.do(t, "REPORT", base, report(staleDevice), nil, true)) //nolint:bodyclose // fixture cleanup owns response bodies.
	if !strings.Contains(raw, "404 Not Found") {
		t.Fatal("before the purge the delete must be delivered", raw)
	}
	upToDate := tokenFrom(raw)

	if _, err := f.pool.Exec(ctx, `UPDATE mailbox_contacts SET purge_after = now() - interval '1 hour' WHERE mailbox_id=$1 AND deleted_at IS NOT NULL`, f.mailboxA); err != nil {
		t.Fatal(err)
	}
	res, err := trash.NewPurger(f.pool).Tick(ctx)
	if err != nil || res.Contacts != 1 {
		t.Fatalf("purge = %+v err=%v", res, err)
	}

	resp := f.do(t, "REPORT", base, report(staleDevice), nil, true) //nolint:bodyclose // fixture cleanup owns response bodies.
	if raw = readAll(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(raw, "valid-sync-token") {
		t.Fatalf("stale token after purge = %d %s, want 403 valid-sync-token", resp.StatusCode, raw)
	}
	resp = f.do(t, "REPORT", base, report(upToDate), nil, true) //nolint:bodyclose // fixture cleanup owns response bodies.
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("a device that already saw the delete must stay valid: %d", resp.StatusCode)
	}

	resp = f.do(t, "REPORT", base, report(""), nil, true) //nolint:bodyclose // fixture cleanup owns response bodies.
	raw = readAll(t, resp)
	if resp.StatusCode != http.StatusMultiStatus || strings.Contains(raw, "Contact c1") || !strings.Contains(raw, "Contact c2") || !strings.Contains(raw, "Contact c3") {
		t.Fatalf("full resync = %d %s", resp.StatusCode, raw)
	}
	fresh := tokenFrom(raw)
	resp = f.do(t, "REPORT", base, report(fresh), nil, true) //nolint:bodyclose // fixture cleanup owns response bodies.
	raw = readAll(t, resp)
	if resp.StatusCode != http.StatusMultiStatus || strings.Contains(raw, "<D:response>") {
		t.Fatalf("incremental sync with the fresh token = %d %s, want an empty 207 (no resync loop)", resp.StatusCode, raw)
	}
	if put := f.do(t, http.MethodPut, base+"c4.vcf", card("Contact c4"), nil, true); put.StatusCode != http.StatusCreated { //nolint:bodyclose // fixture cleanup owns response bodies.
		t.Fatal(put.StatusCode)
	}
	raw = readAll(t, f.do(t, "REPORT", base, report(fresh), nil, true)) //nolint:bodyclose // fixture cleanup owns response bodies.
	if !strings.Contains(raw, "Contact c4") && !strings.Contains(raw, "c4.vcf") {
		t.Fatalf("incremental delivery after resync: %s", raw)
	}
}
