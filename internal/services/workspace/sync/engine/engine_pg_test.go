package engine

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func TestPullCreateUpdateDelete(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cursor davfixture.CursorKind
	}{{"sync_token", davfixture.SyncToken}, {"ctag", davfixture.CTag}, {"none", davfixture.None}} {
		t.Run(tc.name, func(t *testing.T) {
			v := newEnv(t, envOpts{fixture: []davfixture.Option{davfixture.WithCursor(tc.cursor)}})
			v.seedRemote("a.ics", v.ics("uid-a", "Alpha"))
			v.seedRemote("b.ics", v.ics("uid-b", "Beta"))
			res := v.runOK()
			if res.Counts["created"] != 2 {
				t.Fatalf("created=%d counts=%v", res.Counts["created"], res.Counts)
			}
			live := v.liveSummaries()
			if live["Alpha"] != 1 || live["Beta"] != 1 {
				t.Fatalf("local after create: %v", live)
			}
			// 远端更新 → 应用到本地。
			v.remoteEdit("a.ics", "Alpha2")
			v.settle(2)
			live = v.liveSummaries()
			if live["Alpha2"] != 1 || live["Alpha"] != 0 {
				t.Fatalf("local after remote edit: %v", live)
			}
			// 远端删除：sync_token 立即采信；ctag / none 需要两次完整观测。
			v.remoteDelete("b.ics")
			if _, err := v.run(); err != nil {
				t.Fatal(err)
			}
			if tc.cursor != davfixture.SyncToken && v.liveSummaries()["Beta"] != 1 {
				t.Fatal("list-based sources must not delete on the first missing observation")
			}
			v.settle(3)
			if v.liveSummaries()["Beta"] != 0 {
				t.Fatalf("remote delete must reach local, live=%v", v.liveSummaries())
			}
			row, _ := v.findLocal("Beta")
			var trashedBy string
			if err := v.pool.QueryRow(v.ctx, `SELECT trashed_by FROM public.mailbox_events WHERE id=$1`, row.ID).Scan(&trashedBy); err != nil || trashedBy != "source" {
				t.Fatalf("deleted row goes to trash with trashed_by=source: %q %v", trashedBy, err)
			}
			if got := v.outboxCount(""); got != 0 {
				t.Fatalf("applying remote changes must not enqueue outbox rows (loop prevention), got %d", got)
			}
		})
	}
}
