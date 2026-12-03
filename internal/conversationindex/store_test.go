package conversationindex

import (
	"fmt"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"

	"github.com/bushixiucai/urmail/internal/store/conversationpg"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestConversationSnapshotPostgres(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	var brand, tenant, domain, mailbox int64
	for _, seed := range []struct {
		sql  string
		out  *int64
		args func() []any
	}{
		{"INSERT INTO brands(slug,name) VALUES('ci','CI') RETURNING id", &brand, func() []any { return nil }},
		{"INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'CI','ci','active') RETURNING id", &tenant, func() []any { return []any{brand} }},
		{"INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'ci.example.test','active','t',now()) RETURNING id", &domain, func() []any { return []any{tenant} }},
		{"INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'alice','alice@ci.example.test','x') RETURNING id", &mailbox, func() []any { return []any{tenant, domain} }},
	} {
		if e := platform.QueryRow(ctx, seed.sql, seed.args()...).Scan(seed.out); e != nil {
			t.Fatal(e)
		}
	}
	owner := Owner{tenant, mailbox}
	s := Snapshot{Owner: owner, Address: "alice@ci.example.test"}
	inbox := Stamp{"0123456789abcdef0123456789abcdef", 11, 5, 4, 20}
	sent := Stamp{"0123456789abcdef0123456789abcdee", 22, 2, 1, 9}
	s.Folders = []Folder{
		{Name: "INBOX", Before: &inbox, After: &inbox, Flags: []FlagRow{{1, []string{`\Seen`}}, {2, []string{}}, {3, []string{}}, {4, []string{`\Deleted`}}}, Headers: []Header{
			{UID: 1, Subject: "Same alert", MessageID: "<origin@example.test>", Date: "Mon, 1 Dec 2025 10:00:00 +0000", Size: 100},
			{UID: 2, Subject: "Unread reply", InReplyTo: "<bridge@example.test>", Date: "Tue, 2 Dec 2025 10:00:00 +0000", Sender: "Alice <a@example.test>", Size: 200},
			{UID: 3, Subject: "Same alert", MessageID: "<independent@example.test>", Date: "invalid"},
			{UID: 4, Subject: "Flagged deleted", MessageID: "<removed@example.test>"},
		}},
		{Name: "Sent", Before: &sent, After: &sent, Flags: []FlagRow{{1, []string{}}}, Headers: []Header{{UID: 1, MessageID: "<bridge@example.test>", References: "<origin@example.test>"}}},
	}
	// A restart must discover the completed batch while leaving the mailbox unpublished.
	batch := StageBatch{Owner: owner, Address: s.Address, Folder: "INBOX", GUID: inbox.GUID, Validity: inbox.Validity, Headers: s.Folders[0].Headers[:2]}
	if e := Stage(ctx, platform, batch); e != nil {
		t.Fatal(e)
	}
	if e := Stage(ctx, platform, batch); e != nil {
		t.Fatal(e)
	}
	resume, e := GetPlan(ctx, platform, owner)
	if e != nil || len(resume.Folders) != 0 || len(resume.Staged) != 1 || resume.Staged[0].FirstUid != 1 || resume.Staged[0].LastUid != 2 {
		t.Fatalf("unpublished resume plan: %+v %v", resume, e)
	}
	var canRead bool
	if e = platform.QueryRow(ctx, "SELECT has_table_privilege('urmail_app','mailbox_conversation_header_stage','SELECT')").Scan(&canRead); e != nil || canRead {
		t.Fatalf("stage readable by app role: %t %v", canRead, e)
	}
	s.Folders[0].Headers = s.Folders[0].Headers[2:]
	if e := Sync(ctx, platform, s); e != nil {
		t.Fatal(e)
	}
	status, e := GetPlan(ctx, platform, owner)
	if e != nil || len(status.Staged) != 0 || len(status.Folders) != 2 || status.Folders[0].RowCount != 2 || status.Folders[0].VisibleCount != 3 || status.Folders[0].Enabled {
		t.Fatalf("initial status %+v %v", status, e)
	}
	if e = Enable(ctx, platform, owner, "INBOX", true); e != nil {
		t.Fatal(e)
	}
	tx, e := app.MailboxTx(ctx, tenant, mailbox)
	if e != nil {
		t.Fatal(e)
	}
	var latest, count, unread int
	var subj string
	e = tx.QueryRow(ctx, "SELECT latest_uid,member_count,unread_count,representative_subject FROM mailbox_conversation_rows WHERE folder='INBOX' AND member_count=2").Scan(&latest, &count, &unread, &subj)
	_ = tx.Rollback(ctx)
	if e != nil || latest != 2 || count != 2 || unread != 1 || subj != "Unread reply" {
		t.Fatalf("representative %d %d %d %q: %v", latest, count, unread, subj, e)
	}
	wrong, e := app.MailboxTx(ctx, tenant, mailbox+1)
	if e != nil {
		t.Fatal(e)
	}
	e = wrong.QueryRow(ctx, "SELECT count(*) FROM mailbox_conversation_messages").Scan(&count)
	_ = wrong.Rollback(ctx)
	if e != nil || count != 0 {
		t.Fatalf("cross-mailbox read %d: %v", count, e)
	}
	if e := Sync(ctx, platform, s); e == nil {
		t.Fatal("stale concurrent collector overwrote index")
	}
	old := inbox
	inbox.Next++
	inbox.Modseq++
	update := Folder{Name: "INBOX", Revision: 1, Before: &inbox, After: &inbox, Flags: []FlagRow{{2, []string{`\Seen`}}, {3, []string{}}, {4, []string{`\Deleted`}}, {5, []string{}}}, Headers: []Header{{UID: 5, References: "<origin@example.test>"}}}
	broken := update
	broken.Headers = nil
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{broken}}); e == nil {
		t.Fatal("missing headers accepted")
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || status.Folders[0].UidNext != old.Next || !status.Folders[0].Enabled {
		t.Fatalf("failed batch changed published state: %+v %v", status, e)
	}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{update}}); e != nil {
		t.Fatal(e)
	}
	if e := Enable(ctx, platform, owner, "INBOX", false); e != nil {
		t.Fatal(e)
	}
	// UID reuse in a new generation must never inherit the removed message's links.
	replaced := Stamp{inbox.GUID, 33, 2, 1, 1}
	f := Folder{Name: "INBOX", Revision: 3, Before: &replaced, After: &replaced, Flags: []FlagRow{{1, []string{}}}, Headers: []Header{{UID: 1, Subject: "unrelated", MessageID: "<durable@example.test>"}}}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{f}}); e != nil {
		t.Fatal(e)
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || status.Folders[0].UidValidity != 33 || status.Folders[0].RowCount != 1 || status.Folders[0].Enabled {
		t.Fatalf("reset %+v %v", status, e)
	}
	if e := Sync(ctx, platform, Snapshot{owner, "other@example.test", []Folder{f}}); e == nil {
		t.Fatal("wrong owner accepted")
	}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{{Name: "Sent", Revision: status.Folders[1].Revision}}}); e != nil {
		t.Fatal(e)
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || len(status.Folders) != 1 {
		t.Fatalf("vanished folder: %+v %v", status, e)
	}
	// Updating a conversation's representative retains only its previous order.
	// A flag-only revision keeps its interval; hiding a member invalidates old pages.
	previous := status.Folders[0]
	watermark := replaced
	watermark.Next = 3
	watermark.Count = 2
	watermark.Modseq++
	appendReply := Folder{Name: "INBOX", Revision: previous.Revision, Before: &watermark, After: &watermark,
		Flags:   []FlagRow{{1, []string{}}, {2, []string{}}},
		Headers: []Header{{UID: 2, Date: "Tue, 1 Dec 2026 10:00:00 +0000", Subject: "New reply", InReplyTo: "<durable@example.test>"}}}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{appendReply}}); e != nil {
		t.Fatal(e)
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || status.Folders[0].MinPageRevision != previous.MinPageRevision {
		t.Fatalf("append reset open pages: %+v %v", status, e)
	}
	var start, end int64
	e = platform.QueryRow(ctx, "SELECT start_revision,end_revision,representative_subject FROM mailbox_conversation_row_history WHERE folder='INBOX' AND uid_validity=33").Scan(&start, &end, &subj)
	if e != nil || start > previous.Revision || end != previous.Revision || subj != "unrelated" {
		t.Fatalf("previous order %d..%d %q: %v", start, end, subj, e)
	}
	watermark.Modseq++
	appendReply.Headers = nil
	appendReply.Revision = status.Folders[0].Revision
	appendReply.FlagDelta = true
	appendReply.Flags = []FlagRow{{1, []string{`\Seen`}}}
	badDelta := appendReply
	badDelta.Flags = []FlagRow{{999, []string{}}}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{badDelta}}); e == nil {
		t.Fatal("unknown delta UID accepted")
	}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{appendReply}}); e != nil {
		t.Fatal(e)
	}
	if e = platform.QueryRow(ctx, "SELECT unread_count FROM mailbox_conversation_rows WHERE folder='INBOX' AND uid_validity=33").Scan(&unread); e != nil || unread != 1 {
		t.Fatalf("flag delta unread=%d %v", unread, e)
	}
	e = platform.QueryRow(ctx, "SELECT count(*) FROM mailbox_conversation_row_history WHERE uid_validity=33").Scan(&count)
	if e != nil || count != 1 {
		t.Fatalf("ordinary flag change copied history %d: %v", count, e)
	}
	watermark.Modseq++
	appendReply.Revision++
	appendReply.Flags[0].Flags = []string{`\Deleted`}
	if e := Sync(ctx, platform, Snapshot{owner, s.Address, []Folder{appendReply}}); e != nil {
		t.Fatal(e)
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || status.Folders[0].MinPageRevision != status.Folders[0].Revision {
		t.Fatalf("hidden member kept cursor usable: %+v %v", status, e)
	}
	if _, e = platform.Exec(ctx, "UPDATE mailbox_conversation_row_history SET expires_at=now()-interval '1 second'"); e != nil {
		t.Fatal(e)
	}
	status, e = GetPlan(ctx, platform, owner)
	if e != nil || !status.PruneRequired {
		t.Fatalf("idle cleanup not signaled: %+v %v", status, e)
	}
	if e = Prune(ctx, platform, owner); e != nil {
		t.Fatal(e)
	}
	e = platform.QueryRow(ctx, "SELECT count(*) FROM mailbox_conversation_row_history").Scan(&count)
	if e != nil || count != 0 {
		t.Fatalf("expired history retained %d: %v", count, e)
	}

	checkRetainedTraversal(t, platform, app, owner, s.Address)
	checkAppendDelta(t, platform, owner, s.Address)
}

// Move a conversation that the reader has not reached above the first page,
// then verify every originally visible conversation is still visited exactly once.
func checkRetainedTraversal(t *testing.T, platform, app *db.Pool, owner Owner, address string) {
	t.Helper()
	ctx := t.Context()
	st := Stamp{"1123456789abcdef0123456789abcdef", 42, 13, 12, 1}
	f := Folder{Name: "Scroll", Before: &st, After: &st}
	for uid := int64(1); uid < st.Next; uid++ {
		f.Flags = append(f.Flags, FlagRow{uid, []string{}})
		f.Headers = append(f.Headers, Header{UID: uid, Date: fmt.Sprintf("%d Dec 2025 10:00:00 +0000", uid), MessageID: fmt.Sprintf("<scroll-%d@example.test>", uid)})
	}
	publish := func() {
		t.Helper()
		if err := Sync(ctx, platform, Snapshot{owner, address, []Folder{f}}); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	if err := Enable(ctx, platform, owner, "Scroll", true); err != nil {
		t.Fatal(err)
	}
	read := func(rev int64, anchor string, limit int) conversationpg.Page {
		t.Helper()
		tx, err := app.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		states, err := conversationpg.ReadScopes(ctx, tx, conversationpg.Owner(owner))
		if err != nil {
			t.Fatal(err)
		}
		scope := states["Scroll"]
		if rev < scope.MinPageRevision {
			t.Fatal("append invalidated safe snapshot")
		}
		page, err := conversationpg.ReadPage(ctx, tx, scope, "date", true, limit, anchor, nil, rev)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	original := read(1, "", 20)
	if len(original.Rows) != 12 {
		t.Fatalf("initial rows=%d", len(original.Rows))
	}
	first := read(1, "", 3)
	f.Revision = 1
	st.Next += 2
	st.Count += 2
	st.Modseq++
	f.Flags = append(f.Flags, FlagRow{13, []string{}}, FlagRow{14, []string{}})
	f.Headers = []Header{
		{UID: 13, Date: "25 Dec 2025 10:00:00 +0000", MessageID: "<scroll-reply@example.test>", References: "<scroll-1@example.test>"},
		{UID: 14, Date: "26 Dec 2025 10:00:00 +0000", MessageID: "<scroll-new@example.test>"},
	}
	publish()
	if current := read(2, "", 3); current.Rows[0].UID != 14 || current.Rows[1].UID != 13 {
		t.Fatalf("newest page %+v", current)
	}
	pages := first
	var visited []string
	for {
		for _, r := range pages.Rows {
			visited = append(visited, r.ID)
		}
		if !pages.More {
			break
		}
		if len(visited) > len(original.Rows) || len(pages.Rows) == 0 {
			t.Fatal("retained traversal failed to converge")
		}
		pages = read(1, visited[len(visited)-1], 3)
	}
	expected := make([]string, 0, len(original.Rows))
	for _, r := range original.Rows {
		expected = append(expected, r.ID)
	}
	if !slices.Equal(expected, visited) {
		t.Fatalf("retained ordering changed: got %v want %v", visited, expected)
	}
}

func checkAppendDelta(t *testing.T, platform *db.Pool, owner Owner, address string) {
	t.Helper()
	ctx := t.Context()
	st := Stamp{"2123456789abcdef0123456789abcdef", 77, 4, 3, 10}
	initial := Folder{
		Name:   "AppendDelta",
		Before: &st,
		After:  &st,
		Flags:  []FlagRow{{1, []string{}}, {2, []string{}}, {3, []string{`\Seen`}}},
		Headers: []Header{
			{UID: 1, Date: "1 Dec 2025 10:00:00 +0000", Subject: "Root", MessageID: "<ad-1@example.test>"},
			{UID: 2, Date: "2 Dec 2025 10:00:00 +0000", Subject: "Solo", MessageID: "<ad-2@example.test>"},
			{UID: 3, Date: "3 Dec 2025 10:00:00 +0000", Subject: "Third", MessageID: "<ad-3@example.test>"},
		},
	}
	if err := Sync(ctx, platform, Snapshot{owner, address, []Folder{initial}}); err != nil {
		t.Fatal(err)
	}
	// Reject append_delta when new count mismatches old.Count + len(newFlags).
	badStamp := Stamp{st.GUID, st.Validity, 5, 3, 11}
	bad := Folder{
		Name:        "AppendDelta",
		AppendDelta: true,
		Revision:    1,
		Before:      &badStamp,
		After:       &badStamp,
		Flags:       []FlagRow{{4, []string{}}},
		Headers:     []Header{{UID: 4, Date: "4 Dec 2025 10:00:00 +0000", MessageID: "<ad-4@example.test>"}},
	}
	if err := Sync(ctx, platform, Snapshot{owner, address, []Folder{bad}}); err == nil {
		t.Fatal("append_delta with unchanged message_count accepted")
	}

	// Valid pure append: UID 4 replies to UID 1, UID 5 is standalone, and UID 1 is marked \Seen concurrently.
	nextStamp := Stamp{st.GUID, st.Validity, 6, 5, 12}
	delta := Folder{
		Name:        "AppendDelta",
		AppendDelta: true,
		Revision:    1,
		Before:      &nextStamp,
		After:       &nextStamp,
		Flags:       []FlagRow{{1, []string{`\Seen`}}, {4, []string{}}, {5, []string{}}},
		Headers: []Header{
			{UID: 4, Date: "4 Dec 2025 10:00:00 +0000", Subject: "Re: Root", MessageID: "<ad-4@example.test>", InReplyTo: "<ad-1@example.test>"},
			{UID: 5, Date: "5 Dec 2025 10:00:00 +0000", Subject: "Fresh", MessageID: "<ad-5@example.test>"},
		},
	}
	if err := Sync(ctx, platform, Snapshot{owner, address, []Folder{delta}}); err != nil {
		t.Fatal(err)
	}
	var rows, visible, threadCount, threadUnread, freshUnread int
	if err := platform.QueryRow(ctx, `SELECT row_count, visible_count FROM mailbox_conversation_folders WHERE tenant_id=$1 AND mailbox_id=$2 AND folder='AppendDelta'`, owner.TenantID, owner.MailboxID).Scan(&rows, &visible); err != nil || rows != 4 || visible != 5 {
		t.Fatalf("append_delta folder counts rows=%d visible=%d err=%v", rows, visible, err)
	}
	if err := platform.QueryRow(ctx, `SELECT member_count, unread_count FROM mailbox_conversation_rows WHERE tenant_id=$1 AND mailbox_id=$2 AND folder='AppendDelta' AND latest_uid=4`, owner.TenantID, owner.MailboxID).Scan(&threadCount, &threadUnread); err != nil || threadCount != 2 || threadUnread != 1 {
		t.Fatalf("append_delta thread count=%d unread=%d err=%v", threadCount, threadUnread, err)
	}
	if err := platform.QueryRow(ctx, `SELECT unread_count FROM mailbox_conversation_rows WHERE tenant_id=$1 AND mailbox_id=$2 AND folder='AppendDelta' AND latest_uid=5`, owner.TenantID, owner.MailboxID).Scan(&freshUnread); err != nil || freshUnread != 1 {
		t.Fatalf("append_delta fresh unread=%d err=%v", freshUnread, err)
	}
}
