package eas

import (
	"strconv"
	"testing"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// TestSyncKeyBelowTrashFloorForcesFullResyncPG：回收站清理之后，落后于 floor 的 SyncKey 得到 Status 9（全量重同步），
// 而不是悄悄丢掉被清理条目的删除；重同步后拿到的 SyncKey 不会因落在被清理的空洞里再次失效（无限循环）。
func TestSyncKeyBelowTrashFloorForcesFullResyncPG(t *testing.T) {
	f := newPGFixture(t)
	sess := webmail.Session{TenantID: f.tenant, MailboxID: f.mailboxA}
	r, _ := newEASRouter(t, f, sess)
	restore := trash.UseFloorSource(trash.NewPoolFloors(f.platform))
	t.Cleanup(restore)
	ctx := t.Context()
	q := store.New(f.platform.Pool)
	principal := appcollab.Principal{TenantID: f.tenant, MailboxID: f.mailboxA}
	svc := appcollab.Service{Q: q}
	ids := make([]int64, 0, 3)
	for _, name := range []string{"Ada", "Bob", "Cy"} {
		row, err := svc.CreateContact(ctx, principal, f.book, collab.Contact{DisplayName: name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	collection := "ab:" + strconv.FormatInt(f.book, 10)
	syncWith := func(key string) *Node {
		t.Helper()
		return firstCollection(t, syncCollection(t, r, Element(pageAirSync, tokCollection, Text(pageAirSync, tokCollectionID, collection), Text(pageAirSync, tokSyncKey, key))))
	}

	first := syncWith("0")
	if first.ChildText(tokStatus) != syncStatusSuccess || len(commandChildren(t, first)) != 3 {
		t.Fatalf("initial full sync: %+v", first)
	}
	deviceKey := first.ChildText(tokSyncKey)

	// 设备离线期间 Ada 被删除，30 天后（这里直接置过期）被清理。
	if _, err := q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{TenantID: f.tenant, MailboxID: f.mailboxA, ID: ids[0], Version: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.platform.Exec(ctx, `UPDATE mailbox_contacts SET purge_after = now() - interval '1 hour' WHERE id=$1`, ids[0]); err != nil {
		t.Fatal(err)
	}
	if res, err := trash.NewPurger(f.platform).Tick(ctx); err != nil || res.Contacts != 1 {
		t.Fatalf("purge = %+v err=%v", res, err)
	}

	stale := syncWith(deviceKey)
	if stale.ChildText(tokStatus) != syncStatusInvalidKey {
		t.Fatalf("stale SyncKey after purge answered %q, want Status %s: %+v", stale.ChildText(tokStatus), syncStatusInvalidKey, stale)
	}
	// 设备按协议从 0 重来：只剩 Bob / Cy。
	again := syncWith("0")
	if again.ChildText(tokStatus) != syncStatusSuccess || len(commandChildren(t, again)) != 2 {
		t.Fatalf("full resync: %+v", again)
	}
	freshKey := again.ChildText(tokSyncKey)
	next := syncWith(freshKey)
	if next.ChildText(tokStatus) != syncStatusSuccess || len(commandChildren(t, next)) != 0 {
		t.Fatalf("incremental sync with the fresh key = %+v, want an empty success (no resync loop)", next)
	}
	// 之后的变化照常增量送达。
	if _, err := svc.CreateContact(ctx, principal, f.book, collab.Contact{DisplayName: "Dee"}); err != nil {
		t.Fatal(err)
	}
	delivered := syncWith(next.ChildText(tokSyncKey))
	if delivered.ChildText(tokStatus) != syncStatusSuccess || len(commandChildren(t, delivered)) != 1 {
		t.Fatalf("incremental delivery after resync: %+v", delivered)
	}
}
