// Package conversationpg reads the mailbox-scoped PostgreSQL conversation projection.
package conversationpg

import (
	"context"
	"embed"
	"errors"
	"math"
	"strings"
	"text/template"

	"github.com/jackc/pgx/v5"

	storepg "github.com/bushixiucai/urmail/internal/store"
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

// Owner binds a request to the tenant and mailbox session.
type Owner = storepg.ConversationFolderStatesParams

//go:embed page.sql.tmpl
var pageSQL embed.FS
var pageTemplates = template.Must(template.ParseFS(pageSQL, "page.sql.tmpl"))

type segment struct {
	Table             string
	Retained, History bool
}
type sortPlan struct {
	Key, Order, Compare string
	Seek                bool
	Segments            []segment
}

func scopeArgs(s Scope) []any { return []any{s.TenantID, s.MailboxID, s.Folder, s.UidValidity} }

// ReadScopes returns published projection generations under mailbox RLS.
func ReadScopes(ctx context.Context, tx pgx.Tx, o Owner) (map[string]Scope, error) {
	states, err := storepg.NewCompat(tx).ConversationFolderStates(ctx, o)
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
		long, e := storepg.NewCompat(tx).ConversationReadLongSort(ctx, storepg.ConversationReadLongSortParams{
			TenantID: s.TenantID, MailboxID: s.MailboxID, Folder: s.Folder, UidValidity: s.UidValidity,
			History: revision != s.Revision,
		})
		if e != nil {
			return page, e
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
	plan := sortPlan{Key: key, Order: order, Compare: cmp, Seek: anchor != ""}
	mode := "head"
	switch {
	case matches != nil:
		if len(matches) == 0 {
			return Page{}, nil
		}
		counts, e := storepg.NewCompat(tx).ConversationReadFilteredCounts(ctx, storepg.ConversationReadFilteredCountsParams{
			TenantID: s.TenantID, MailboxID: s.MailboxID, Folder: s.Folder, UidValidity: s.UidValidity,
			Matches: matches,
		})
		if e != nil {
			return page, e
		}
		page.Total, page.Messages = counts.GroupCount, counts.MessageCount
		mode = "filtered"
		args = append(args, matches)
		if anchor != "" {
			args = append(args, anchor)
		}
		args = append(args, limit+1)
	case anchor != "":
		mode = "seek"
		plan.Segments = []segment{{Table: "mailbox_conversation_rows", Retained: revision != s.Revision}}
		args = append(args, anchor, limit+1)
		if revision != s.Revision {
			plan.Segments = append(plan.Segments, segment{Table: "mailbox_conversation_row_history", History: true})
			args = append(args, revision)
		}
	default:
		args = append(args, limit+1)
	}
	// PostgreSQL can leave row comparisons above an RLS barrier. The two
	// disjoint scalar ranges in the seek template both become index conditions.
	var statement strings.Builder
	if err = pageTemplates.ExecuteTemplate(&statement, mode, plan); err != nil {
		return page, err
	}
	rows, err := tx.Query(ctx, statement.String(), args...)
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

// ErrMissingSelection rejects previews containing an absent group or too many members.
var ErrMissingSelection = errors.New("conversation selection changed")

// SelectedUIDs freezes only the visible matching members of each requested group.
func SelectedUIDs(ctx context.Context, tx pgx.Tx, s Scope, ids []string, matches []int64, maxUIDs int) ([]uint32, error) {
	if maxUIDs < 0 || maxUIDs >= math.MaxInt32 {
		return nil, ErrMissingSelection
	}
	rows, err := storepg.NewCompat(tx).ConversationReadSelectedUIDs(ctx, storepg.ConversationReadSelectedUIDsParams{
		TenantID: s.TenantID, MailboxID: s.MailboxID, Folder: s.Folder, UidValidity: s.UidValidity, Groups: ids, Matches: matches, Filtered: matches != nil, RowLimit: int32(maxUIDs + 1),
	})
	if err != nil {
		return nil, err
	}
	out := make([]uint32, 0, len(rows))
	seen := make(map[string]bool, len(ids))
	for _, row := range rows {
		if row.Uid < 1 || row.Uid > math.MaxUint32 {
			return nil, ErrMissingSelection
		}
		out = append(out, uint32(row.Uid))
		seen[row.ConversationID] = true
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

// ReadMembers hydrates a bounded chronological range using the physical
// location as tie-breaker. The selected folder owns the actionable unread
// count; Sent/INBOX copies contribute only to the cross-folder total.
func ReadMembers(ctx context.Context, tx pgx.Tx, s Scope, anchor uint32, scopes []Scope, cursor Position, direction string, limit int) (Members, error) {
	var result Members
	q := storepg.NewCompat(tx)
	var err error
	if limit < 1 || limit > 50 {
		return result, errors.New("invalid member window size")
	}
	result.ID, err = q.ConversationReadAnchor(ctx, storepg.ConversationReadAnchorParams{
		TenantID: s.TenantID, MailboxID: s.MailboxID, Folder: s.Folder,
		UidValidity: s.UidValidity, Uid: int64(anchor),
	})
	if err != nil {
		return result, err
	}
	folders := make([]string, 0, len(scopes))
	validities := make([]int64, 0, len(scopes))
	for _, state := range scopes {
		folders = append(folders, state.Folder)
		validities = append(validities, state.UidValidity)
	}
	counts, err := q.ConversationReadMemberCounts(ctx, storepg.ConversationReadMemberCountsParams{
		Origin: s.Folder, TenantID: s.TenantID, MailboxID: s.MailboxID,
		ConversationID: result.ID, Folders: folders, Validities: validities,
	})
	if err != nil {
		return result, err
	}
	result.Total, result.Unread = int(counts.Total), int(counts.Unread)
	if cursor.UID == 0 {
		cursor = Position{s.Folder, anchor}
	}
	date, err := q.ConversationReadMemberDate(ctx, storepg.ConversationReadMemberDateParams{
		TenantID: s.TenantID, MailboxID: s.MailboxID, ConversationID: result.ID,
		Folders: folders, Validities: validities, PointFolder: cursor.Folder,
		PointUid: int64(cursor.UID),
	})
	if err != nil {
		return result, err
	}
	var mode string
	switch direction {
	case "before":
		mode = "Earlier"
	case "anchor":
		mode = "AtOrAfter"
	case "after":
		mode = "Later"
	default:
		return result, errors.New("invalid member direction")
	}
	params := storepg.ConversationReadWindowParams{
		TenantID: s.TenantID, MailboxID: s.MailboxID, ConversationID: result.ID,
		Folders: folders, Validities: validities, PointFolder: cursor.Folder,
		PointUid: int64(cursor.UID), PointDate: date, Direction: mode, RowLimit: int32(limit),
	}
	window, err := q.ConversationReadWindow(ctx, params)
	if err != nil {
		return result, err
	}
	if direction == "anchor" && len(window) < limit {
		params.Direction = "Earlier"
		params.RowLimit -= int32(len(window)) //nolint:gosec // The SELECT is limited to at most 50 rows.
		before, e := q.ConversationReadWindow(ctx, params)
		if e != nil {
			return result, e
		}
		window = append(before, window...)
	}
	if len(window) == 0 {
		return result, pgx.ErrNoRows
	}
	first := window[0]
	older, err := q.ConversationReadOlderCount(ctx, storepg.ConversationReadOlderCountParams{
		TenantID: s.TenantID, MailboxID: s.MailboxID, ConversationID: result.ID,
		Folders: folders, Validities: validities, PointDate: first.MemberDate,
		PointFolder: first.Folder, PointUid: first.Uid,
	})
	if err != nil {
		return result, err
	}
	result.Older = int(older)
	result.Newer = result.Total - result.Older - len(window)
	for _, row := range window {
		if row.Uid < 1 || row.Uid > math.MaxUint32 {
			return result, errors.New("invalid projected uid")
		}
		result.Positions = append(result.Positions, Position{row.Folder, uint32(row.Uid)})
	}
	return result, err
}

// ValidID checks the canonical digest representation used by the published graph.
func ValidID(id string) bool {
	return len(id) == 64 && strings.Trim(id, "0123456789abcdef") == ""
}
