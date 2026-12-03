package conversationindex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

// Scope names a published generation. Readers check Revision again after IMAP
// hydration: a writer can publish a new projected order in the meantime.
type Scope = storepg.MailboxConversationFolders

// PageRow identifies one group and its live representative in the selected folder.
type PageRow struct {
	ID            string
	UID           uint32
	Count, Unread int
}

// Page carries visible group and physical message counts separately.
type Page struct {
	Rows            []PageRow
	Total, Messages int64
	More            bool
}

const physicalScope = "tenant_id=$1 AND mailbox_id=$2 AND folder=$3 AND uid_validity=$4"
const visibleScope = physicalScope + ` AND NOT ('\Deleted'=ANY(flags))`

const filteredGroups = `WITH grouped AS MATERIALIZED (
SELECT conversation_id, count(*) member_count,
 count(*) FILTER (WHERE NOT ('\Seen'=ANY(flags))) unread_count,
 (array_agg(uid ORDER BY sender_date DESC NULLS LAST,uid DESC))[1] latest_uid,
 coalesce(max(sender_date),'-infinity'::timestamptz) date_key_desc, coalesce(max(sender_date),'infinity'::timestamptz) date_key_asc, max(arrival_date) latest_arrival,
 lower((array_agg(subject ORDER BY sender_date DESC NULLS LAST,uid DESC))[1]) subject_key,
 lower((array_agg(sender ORDER BY sender_date DESC NULLS LAST,uid DESC))[1]) sender_key,
 (array_agg(size_bytes ORDER BY sender_date DESC NULLS LAST,uid DESC))[1] representative_size
FROM mailbox_conversation_messages WHERE ` + visibleScope + ` AND uid=ANY($5::bigint[]) GROUP BY conversation_id)`

func scopeArgs(s Scope) []any { return []any{s.TenantID, s.MailboxID, s.Folder, s.UidValidity} }

// ReadScopes returns published projection generations under mailbox RLS.
func ReadScopes(ctx context.Context, tx pgx.Tx, o Owner) (map[string]Scope, error) {
	states, err := storepg.New(tx).ConversationFolderStates(ctx, storepg.ConversationFolderStatesParams(o))
	out := make(map[string]Scope, len(states))
	for _, state := range states {
		out[state.Folder] = state
	}
	return out, err
}

func sortExpression(sort string, desc bool) (string, error) {
	switch sort {
	case "date":
		if desc {
			return "date_key_desc", nil
		}
		return "date_key_asc", nil
	case "", "arrival":
		return "latest_arrival", nil
	case "subject":
		return "subject_key", nil
	case "from":
		return "sender_key", nil
	case "size":
		return "representative_size", nil
	}
	return "", errors.New("unexpected conversation sort")
}

// ReadPage reads one extra group to detect continuations. The anchor lookup and
// range scan share a statement snapshot. All SQL identifiers and operators
// are fixed here; request values (including the opaque anchor) are bound.
func ReadPage(ctx context.Context, tx pgx.Tx, s Scope, sort string, desc bool, limit int, anchor string, matches []int64, revision int64) (Page, error) {
	page := Page{Total: s.RowCount, Messages: s.VisibleCount}
	key, err := sortExpression(sort, desc)
	if err != nil {
		return page, err
	}
	// Stored text index keys are byte-bounded. A sparse index detects the
	// exceptional scopes that need a full-value SQL sort for exact results.
	if matches == nil && (sort == "from" || sort == "subject") {
		const overflow = " AND (length(lower(representative_subject))>256 OR length(lower(representative_sender))>256)"
		overflowQuery := "SELECT EXISTS(SELECT 1 FROM mailbox_conversation_rows WHERE " + physicalScope + overflow + ")"
		if revision != s.Revision {
			overflowQuery += " OR EXISTS(SELECT 1 FROM mailbox_conversation_row_history WHERE " + physicalScope + overflow + " AND expires_at>now())"
		}
		var long bool
		if err = tx.QueryRow(ctx, overflowQuery, scopeArgs(s)...).Scan(&long); err != nil {
			return page, err
		}
		if long {
			if sort == "subject" {
				key = "lower(representative_subject)"
			} else {
				key = "lower(representative_sender)"
			}
		}
	}
	order, cmp := "ASC", ">"
	if desc {
		order, cmp = "DESC", "<"
	}
	args := scopeArgs(s)
	source, where, cte := "mailbox_conversation_rows", physicalScope, ""
	if matches != nil {
		if len(matches) == 0 {
			return Page{}, nil
		}
		args = append(args, matches)
		source, where, cte = "grouped", "TRUE", filteredGroups+" "
		err = tx.QueryRow(ctx, cte+"SELECT count(*),coalesce(sum(member_count),0)::bigint FROM grouped", args...).Scan(&page.Total, &page.Messages)
		if err != nil {
			return page, err
		}
	}
	predicate := where
	if anchor != "" {
		args = append(args, anchor)
		predicate += fmt.Sprintf(" AND (%s,conversation_id) %s (SELECT %s,conversation_id FROM %s WHERE %s AND conversation_id=$%d)", key, cmp, key, source, where, len(args))
	}
	args = append(args, limit+1)
	statement := fmt.Sprintf("%sSELECT conversation_id,latest_uid,member_count,unread_count FROM %s WHERE %s ORDER BY %s %s,conversation_id %s LIMIT $%d", cte, source, predicate, key, order, order, len(args))
	if anchor != "" && matches == nil {
		statement = seekPageSQL(key, order, cmp, revision != s.Revision)
		args = append(scopeArgs(s), anchor, limit+1)
		if revision != s.Revision {
			args = append(args, revision)
		}
	}
	rows, err := tx.Query(ctx, statement, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var row PageRow
		if err = rows.Scan(&row.ID, &row.UID, &row.Count, &row.Unread); err != nil {
			return page, err
		}
		if len(page.Rows) == limit {
			page.More = true
			break
		}
		page.Rows = append(page.Rows, row)
	}
	return page, rows.Err()
}

// PostgreSQL can leave a tuple comparison above an RLS barrier as a Filter,
// making a deep page scan all preceding keys. Two disjoint scalar index
// ranges (remaining ties, then strictly later keys) preserve true seek costs.
func seekPageSQL(key, order, cmp string, historical bool) string {
	type segment struct{ table, where string }
	segments := []segment{{"mailbox_conversation_rows", physicalScope}}
	if historical {
		segments[0].where += " AND start_revision<=$7"
		segments = append(segments, segment{"mailbox_conversation_row_history", physicalScope + " AND start_revision<=$7 AND end_revision>=$7 AND expires_at>now()"})
	}
	anchors := make([]string, 0, len(segments))
	ranges := make([]string, 0, 2*len(segments))
	for _, s := range segments {
		anchors = append(anchors, "SELECT "+key+" AS sort_key FROM "+s.table+" WHERE "+s.where+" AND conversation_id=$5")
		base := "SELECT conversation_id," + key + " AS sort_key FROM " + s.table + " WHERE " + s.where + " AND " + key
		tied := base + "=(SELECT sort_key FROM anchor) AND conversation_id " + cmp + " $5"
		later := base + " " + cmp + " (SELECT sort_key FROM anchor)"
		ordering := " ORDER BY sort_key " + order + ",conversation_id " + order + " LIMIT $6"
		ranges = append(ranges, "("+tied+ordering+")", "("+later+ordering+")")
	}
	return "WITH anchor AS MATERIALIZED (" + strings.Join(anchors, " UNION ALL ") +
		"), picked AS MATERIALIZED (SELECT * FROM (" + strings.Join(ranges, " UNION ALL ") +
		") AS ranges ORDER BY sort_key " + order + ",conversation_id " + order + " LIMIT $6) " +
		`SELECT p.conversation_id,r.latest_uid,r.member_count,r.unread_count FROM picked p JOIN mailbox_conversation_rows r
 ON r.tenant_id=$1 AND r.mailbox_id=$2 AND r.folder=$3 AND r.uid_validity=$4 AND r.conversation_id=p.conversation_id` +
		" ORDER BY p.sort_key " + order + ",p.conversation_id " + order
}

// ErrMissingSelection rejects previews containing an absent group or too many members.
var ErrMissingSelection = errors.New("conversation selection changed")

// SelectedUIDs freezes only the visible matching members of each requested group.
func SelectedUIDs(ctx context.Context, tx pgx.Tx, s Scope, ids []string, matches []int64, maxUIDs int) ([]uint32, error) {
	args := append(scopeArgs(s), ids, maxUIDs+1)
	statement := `SELECT conversation_id,uid FROM mailbox_conversation_messages WHERE ` + visibleScope + ` AND conversation_id=ANY($5::text[])`
	if matches != nil {
		args = append(args, matches)
		statement += " AND uid=ANY($7::bigint[])"
	}
	rows, err := tx.Query(ctx, statement+" ORDER BY uid LIMIT $6", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		var uid uint32
		if err = rows.Scan(&id, &uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
		seen[id] = true
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(seen) != len(ids) || len(out) > maxUIDs {
		return nil, ErrMissingSelection
	}
	return out, nil
}

// Position identifies a physical UID within one of the validated folder generations.
type Position struct {
	Folder string
	UID    uint32
}

// Members is a single chronological window across the permitted folder generations.
type Members struct {
	ID                          string
	Positions                   []Position
	Total, Unread, Older, Newer int
}

const memberScope = `m.tenant_id=$1 AND m.mailbox_id=$2 AND m.conversation_id=$3
 AND (m.folder,m.uid_validity) IN (SELECT * FROM unnest($4::text[], $5::bigint[]))`
const memberKey = "(m.member_date,m.folder,m.uid)"
const chronologicalKey = "m.member_date,m.folder,m.uid"
const visibleMembers = memberScope + ` AND NOT ('\Deleted'=ANY(m.flags))`

type timedPosition struct {
	Position
	date time.Time
}

// ReadMembers hydrates a bounded chronological range using the physical
// location as tie-breaker. The selected folder owns the actionable unread
// count; Sent/INBOX copies contribute only to the cross-folder total.
func ReadMembers(ctx context.Context, tx pgx.Tx, s Scope, anchor uint32, scopes []Scope, cursor Position, direction string, limit int) (Members, error) {
	var result Members
	err := tx.QueryRow(ctx, `SELECT conversation_id FROM mailbox_conversation_messages WHERE `+visibleScope+" AND uid=$5", append(scopeArgs(s), anchor)...).Scan(&result.ID)
	if err != nil {
		return result, err
	}
	folders := make([]string, 0, len(scopes))
	validities := make([]int64, 0, len(scopes))
	for _, state := range scopes {
		folders = append(folders, state.Folder)
		validities = append(validities, state.UidValidity)
	}
	args := []any{s.TenantID, s.MailboxID, result.ID, folders, validities}
	err = tx.QueryRow(ctx, `SELECT coalesce(sum(member_count),0)::bigint,coalesce(sum(unread_count) FILTER (WHERE folder=$6),0)::bigint FROM mailbox_conversation_rows m WHERE `+memberScope, append(args, s.Folder)...).Scan(&result.Total, &result.Unread)
	if err != nil {
		return result, err
	}
	if cursor.UID == 0 {
		cursor = Position{s.Folder, anchor}
	}
	point := timedPosition{Position: cursor}
	err = tx.QueryRow(ctx, `SELECT m.member_date FROM mailbox_conversation_messages m WHERE `+visibleMembers+" AND m.folder=$6 AND m.uid=$7", append(args, cursor.Folder, cursor.UID)...).Scan(&point.date)
	if err != nil {
		return result, err
	}
	base := `SELECT m.folder,m.uid,m.member_date FROM mailbox_conversation_messages m WHERE ` + visibleMembers + " AND " + memberKey
	rangeArgs := append(slices.Clone(args), point.date, cursor.Folder, cursor.UID)
	fetch := func(backward, inclusive bool, count int) ([]timedPosition, error) {
		cmp, order := ">", chronologicalKey
		if backward {
			cmp = "<"
			order = "m.member_date DESC,m.folder DESC,m.uid DESC"
		}
		if inclusive {
			cmp += "="
		}
		rows, e := tx.Query(ctx, base+" "+cmp+" ($6,$7,$8) ORDER BY "+order+" LIMIT $9", append(rangeArgs, count)...)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		var coords []timedPosition
		for rows.Next() {
			var p timedPosition
			if e = rows.Scan(&p.Folder, &p.UID, &p.date); e != nil {
				return nil, e
			}
			coords = append(coords, p)
		}
		if backward {
			slices.Reverse(coords)
		}
		return coords, rows.Err()
	}
	window, err := fetch(direction == "before", direction == "anchor", limit)
	if err != nil {
		return result, err
	}
	if direction == "anchor" && len(window) < limit {
		older, e := fetch(true, false, limit-len(window))
		if e != nil {
			return result, e
		}
		window = append(older, window...)
	}
	if len(window) == 0 {
		return result, pgx.ErrNoRows
	}
	first := window[0]
	err = tx.QueryRow(ctx, "SELECT count(*) FROM mailbox_conversation_messages m WHERE "+visibleMembers+" AND "+memberKey+" < ($6,$7,$8)", append(args, first.date, first.Folder, first.UID)...).Scan(&result.Older)
	result.Newer = result.Total - result.Older - len(window)
	for _, p := range window {
		result.Positions = append(result.Positions, p.Position)
	}
	return result, err
}

// ValidID checks the canonical digest representation used by the published graph.
func ValidID(id string) bool {
	return len(id) == 64 && strings.Trim(id, "0123456789abcdef") == ""
}
