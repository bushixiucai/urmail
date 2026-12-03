package conversationpg

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/testdb"
)

type explainReads struct {
	pgx.Tx
	t     *testing.T
	label string
}

func (x explainReads) Query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	rows, e := x.Tx.Query(ctx, "EXPLAIN (ANALYZE,BUFFERS,COSTS OFF) "+q, args...)
	if e != nil {
		return nil, e
	}
	var plan []string
	for rows.Next() {
		var line string
		if e = rows.Scan(&line); e != nil {
			rows.Close()
			return nil, e
		}
		plan = append(plan, line)
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return nil, e
	}
	x.t.Logf("%s\n%s", x.label, strings.Join(plan, "\n"))
	return x.Tx.Query(ctx, q, args...)
}

func TestConversationReadProjectionPostgres(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := platform.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO brands(slug,name) VALUES('list','list'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'list','list','active'); INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'list.example.test','active','x',now()); INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'reader','reader@list.example.test','x')`)
	count := 231
	scale := os.Getenv("URMAIL_CONVERSATION_SCALE_TEST") == "1"
	if scale {
		count = 37923
	}
	singles := count / 3
	quartets := count / 10
	if scale {
		singles = 16000
		quartets = 4000
	}
	exec(`INSERT INTO mailbox_conversation_folders(tenant_id,mailbox_id,folder,uid_validity,guid,uid_next,message_count,highest_modseq,revision,indexed_at,enabled) VALUES(1,1,'INBOX',91,'g',$1,$2,7,1,now(),true),(1,1,'Sent',92,'s',2,1,3,1,now(),false)`, count+1, count)
	exec(`INSERT INTO mailbox_conversation_messages(tenant_id,mailbox_id,folder,uid_validity,uid,conversation_id,sender_date,arrival_date,subject,sender,size_bytes,flags,message_id,reply_ids)
 SELECT 1,1,'INBOX',91,i,md5(c::text)||md5(c::text),
 CASE WHEN c%17=0 OR i%5=0 THEN NULL ELSE '2026-01-01'::timestamptz+i*interval '1 second' END,
 '2026-01-01'::timestamptz+i*interval '1 second','test','a@example.test',i,
 CASE WHEN i%2=0 THEN ARRAY['\Seen'] ELSE ARRAY[]::text[] END,'',ARRAY[]::text[]
 FROM generate_series(1,$1::int) t(i) CROSS JOIN LATERAL (SELECT CASE WHEN i<=$2 THEN i WHEN i<=$2+$3*4 THEN $2+1+((i-$2-1)%$3) ELSE $2+$3+1 END c) a`, count, singles, quartets)
	exec(`INSERT INTO mailbox_conversation_messages(tenant_id,mailbox_id,folder,uid_validity,uid,conversation_id,sender_date,arrival_date,subject,sender,size_bytes,flags,message_id,reply_ids) SELECT 1,1,'Sent',92,1,conversation_id,sender_date,arrival_date,subject,sender,size_bytes,flags,message_id,reply_ids FROM mailbox_conversation_messages WHERE folder='INBOX' AND uid=$1`, count)
	exec(`INSERT INTO mailbox_conversation_rows(tenant_id,mailbox_id,folder,uid_validity,conversation_id,start_revision,member_count,unread_count,latest_uid,earliest_uid,latest_date,earliest_date,latest_arrival,earliest_arrival,representative_subject,representative_sender,representative_size)
 SELECT tenant_id,mailbox_id,folder,uid_validity,conversation_id,1,count(*),count(*)FILTER(WHERE NOT ('\Seen'=ANY(flags))),
 (array_agg(uid ORDER BY sender_date DESC NULLS LAST, uid DESC))[1],min(uid),max(sender_date),min(sender_date),max(arrival_date),min(arrival_date),'test','a@example.test',max(size_bytes)
 FROM mailbox_conversation_messages GROUP BY 1,2,3,4,5`)
	exec(`UPDATE mailbox_conversation_folders f SET row_count=(SELECT count(*) FROM mailbox_conversation_rows r WHERE r.folder=f.folder),visible_count=message_count`)
	exec("ANALYZE mailbox_conversation_rows;ANALYZE mailbox_conversation_messages")
	tx, e := app.MailboxTx(ctx, 1, 1)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	states, e := ReadScopes(ctx, tx, Owner{TenantID: 1, MailboxID: 1})
	if e != nil {
		t.Fatal(e)
	}
	s := states["INBOX"]
	wantGroups := singles + quartets + 1
	var deep string
	for _, desc := range []bool{true, false} {
		anchor := ""
		seen := map[string]bool{}
		total := 0
		for n := 0; ; n++ {
			queryTx := tx
			if scale && desc && (n == 0 || n == 300) {
				queryTx = explainReads{tx, t, fmt.Sprintf("date_page_%d", n+1)}
			}
			page, e := ReadPage(ctx, queryTx, s, "date", desc, 50, anchor, nil, s.Revision)
			if e != nil || page.Total != int64(wantGroups) || page.Messages != int64(count) {
				t.Fatalf("page %d: %+v %v", n, page, e)
			}
			for _, r := range page.Rows {
				if seen[r.ID] {
					t.Fatal("duplicate keyset row")
				}
				seen[r.ID] = true
				total += r.Count
			}
			if !page.More {
				break
			}
			if len(page.Rows) != 50 {
				t.Fatal("short nonterminal page")
			}
			anchor = page.Rows[49].ID
			if n == 0 && desc {
				deep = anchor
			}
		}
		if total != count || len(seen) != wantGroups {
			t.Fatalf("invalid traversal %d %d", total, len(seen))
		}
	}
	// A filtered component exposes precisely its matching physical members.
	page, e := ReadPage(ctx, tx, s, "date", true, 50, "", []int64{int64(count), int64(count - 1)}, s.Revision)
	if e != nil || len(page.Rows) != 1 || page.Rows[0].Count != 2 {
		t.Fatalf("filtered %+v %v", page, e)
	}
	group := page.Rows[0].ID
	selected, e := SelectedUIDs(ctx, tx, s, []string{group}, []int64{int64(count)}, 100)
	if e != nil || !slices.Equal(selected, []uint32{uint32(count)}) {
		t.Fatalf("selection %v %v", selected, e)
	}
	memberTx := tx
	if scale {
		memberTx = explainReads{tx, t, "large_conversation"}
	}
	anchor := uint32(singles + quartets*4 + 1)
	members, e := ReadMembers(ctx, memberTx, s, anchor, []Scope{s, states["Sent"]}, Position{}, "anchor", 20)
	if e != nil || len(members.Positions) != 20 || members.Positions[0].UID != anchor || members.Newer == 0 || members.Older != 0 || members.Total != count-singles-quartets*4+1 {
		t.Fatalf("member window %+v %v", members, e)
	}
	newer, e := ReadMembers(ctx, tx, s, anchor, []Scope{s, states["Sent"]}, members.Positions[19], "after", 20)
	if e != nil || newer.Older != 20 {
		t.Fatalf("newer %+v %v", newer, e)
	}
	older, e := ReadMembers(ctx, tx, s, anchor, []Scope{s, states["Sent"]}, newer.Positions[0], "before", 20)
	if e != nil || !slices.Equal(older.Positions, members.Positions) {
		t.Fatalf("older %+v %v", older, e)
	}
	if scale {
		t.Logf("physical=%d groups=%d ascending_and_descending_complete=true", count, wantGroups)
	}
	before, e := ReadPage(ctx, tx, s, "date", true, 50, deep, nil, 1)
	if e != nil || len(before.Rows) == 0 {
		t.Fatalf("snapshot reference %v", e)
	}
	moved := before.Rows[len(before.Rows)-1]
	exec("UPDATE mailbox_conversation_folders SET revision=2 WHERE folder='INBOX'")
	exec("UPDATE mailbox_conversation_rows SET latest_date=now(),unread_count=0 WHERE folder='INBOX' AND conversation_id=$1", moved.ID)
	s.Revision = 2
	oldTx := tx
	if scale {
		oldTx = explainReads{tx, t, "retained_page"}
	}
	retained, e := ReadPage(ctx, oldTx, s, "date", true, 50, deep, nil, 1)
	if e != nil || len(retained.Rows) != len(before.Rows) {
		t.Fatalf("retained range %v %v", retained, e)
	}
	for i, r := range retained.Rows {
		if r.ID != before.Rows[i].ID || r.ID == moved.ID && r.Unread != 0 {
			t.Fatalf("incorrect retained order/flags at %d", i)
		}
	}
	fresh, e := ReadPage(ctx, tx, s, "date", true, 50, "", nil, 2)
	if e != nil || fresh.Rows[0].ID != moved.ID {
		t.Fatalf("new order: %+v %v", fresh, e)
	}
	for _, sort := range []string{"arrival", "size", "from", "subject"} {
		first, e := ReadPage(ctx, tx, s, sort, true, 1, "", nil, s.Revision)
		if e != nil || len(first.Rows) != 1 || !first.More {
			t.Fatalf("first %s %+v %v", sort, first, e)
		}
		next, e := ReadPage(ctx, tx, s, sort, true, 1, first.Rows[0].ID, nil, s.Revision)
		if e != nil || len(next.Rows) != 1 || next.Rows[0].ID == first.Rows[0].ID {
			t.Fatalf("next %s %+v %v", sort, next, e)
		}
		found, e := ReadPage(ctx, tx, s, sort, false, 1, "", []int64{1, 2}, s.Revision)
		if e != nil || len(found.Rows) != 1 || found.Total != 2 {
			t.Fatalf("filtered %s %+v %v", sort, found, e)
		}
	}
	// Index keys are bounded, but an exceptionally long subject still sorts
	// on its entire value. The final character reverses the ordinary ID order.
	ids := []string{fresh.Rows[0].ID, fresh.Rows[1].ID}
	slices.Sort(ids)
	exec("UPDATE mailbox_conversation_folders SET revision=3 WHERE folder='INBOX'")
	exec("UPDATE mailbox_conversation_rows SET representative_subject=repeat('z',3000)||CASE WHEN conversation_id=$1 THEN 'z' ELSE 'a' END WHERE folder='INBOX' AND conversation_id=ANY($2::text[])", ids[0], ids)
	s.Revision = 3
	long, e := ReadPage(ctx, tx, s, "subject", true, 1, "", nil, s.Revision)
	if e != nil || len(long.Rows) != 1 || long.Rows[0].ID != ids[0] {
		t.Fatalf("long sort %+v %v", long, e)
	}
	nextLong, e := ReadPage(ctx, tx, s, "subject", true, 1, ids[0], nil, s.Revision)
	if e != nil || len(nextLong.Rows) != 1 || nextLong.Rows[0].ID != ids[1] {
		t.Fatalf("long continuation %+v %v", nextLong, e)
	}
}
