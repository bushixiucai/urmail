package conversationindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// Owner identifies the tenant and mailbox together.
type Owner struct {
	TenantID  int64 `json:"tenant_id"`
	MailboxID int64 `json:"mailbox_id"`
}

// Plan binds the collector to a canonical address and last published folder revisions.
type Plan struct {
	Staged        []storepg.ConversationStagedRangesRow `json:"staged"`
	PruneRequired bool                                  `json:"prune_required"`
	Address       string                                `json:"address"`
	Folders       []storepg.MailboxConversationFolders  `json:"folders"`
}

// Stamp contains Dovecot identity and change watermarks observed around a scan.
type Stamp struct {
	GUID     string `json:"guid"`
	Validity int64  `json:"uid_validity"`
	Next     int64  `json:"uid_next"`
	Count    int64  `json:"message_count"`
	Modseq   int64  `json:"highest_modseq"`
}

// FlagRow represents one live UID, including messages with the deleted flag.
type FlagRow struct {
	UID   int64    `json:"uid"`
	Flags []string `json:"flags"`
}

// Header contains the immutable, body-free fields fetched only for new UIDs.
type Header struct {
	UID        int64  `json:"uid"`
	Date       string `json:"date"`
	Arrival    int64  `json:"arrival"`
	Subject    string `json:"subject"`
	Sender     string `json:"sender"`
	Size       int64  `json:"size"`
	MessageID  string `json:"message_id"`
	References string `json:"references"`
	InReplyTo  string `json:"in_reply_to"`
}

// Folder carries one complete flag inventory and its incremental header additions.
type Folder struct {
	Name        string    `json:"name"`
	FlagDelta   bool      `json:"flag_delta,omitempty"`
	AppendDelta bool      `json:"append_delta,omitempty"`
	Revision    int64     `json:"revision"`
	Before      *Stamp    `json:"before"`
	After       *Stamp    `json:"after"`
	Flags       []FlagRow `json:"flags"`
	Headers     []Header  `json:"headers"`
}

// Snapshot is a batch of folder changes captured for the same mailbox.
type Snapshot struct {
	Owner
	Address string   `json:"address"`
	Folders []Folder `json:"folders"`
}
type storedHeader struct {
	UID       int64      `json:"uid"`
	Date      *time.Time `json:"sender_date"`
	Arrival   time.Time  `json:"arrival_date"`
	Subject   string     `json:"subject"`
	Sender    string     `json:"sender"`
	Size      int64      `json:"size_bytes"`
	Flags     []string   `json:"flags"`
	MessageID string     `json:"message_id"`
	Replies   []string   `json:"reply_ids"`
}

var guidPattern = regexp.MustCompile(`^[[:xdigit:]]{32}$`)

func inMailbox(ctx context.Context, p *db.Pool, o Owner, fn func(*storepg.Queries) error) error {
	if p == nil || p.IsSQLite() {
		return errors.New("conversation index requires PostgreSQL")
	}
	tx, err := p.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := storepg.New(tx)
	if err = fn(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func readPlan(ctx context.Context, q *storepg.Queries, o Owner) (Plan, error) {
	name, err := q.ConversationMailboxAddress(ctx, storepg.ConversationMailboxAddressParams{TenantID: o.TenantID, ID: o.MailboxID})
	if err != nil {
		return Plan{}, err
	}
	states, err := q.ConversationFolderStates(ctx, storepg.ConversationFolderStatesParams(o))
	if err != nil {
		return Plan{}, err
	}
	staged, err := q.ConversationStagedRanges(ctx, storepg.ConversationStagedRangesParams(o))
	if err != nil {
		return Plan{}, err
	}
	prune, err := q.ConversationHasExpiredHistory(ctx, storepg.ConversationHasExpiredHistoryParams(o))
	return Plan{Address: name, Folders: states, Staged: staged, PruneRequired: prune.Bool}, err
}

// GetPlan returns the active address and the last committed folder checkpoints.
func GetPlan(ctx context.Context, p *db.Pool, o Owner) (plan Plan, err error) {
	err = inMailbox(ctx, p, o, func(q *storepg.Queries) error {
		var lookupErr error
		plan, lookupErr = readPlan(ctx, q, o)
		return lookupErr
	})
	return
}

// Prune removes expired ordering keys even when all folders have been idle.
func Prune(ctx context.Context, p *db.Pool, o Owner) error {
	return inMailbox(ctx, p, o, func(q *storepg.Queries) error {
		if err := q.ConversationExpireStage(ctx, storepg.ConversationExpireStageParams(o)); err != nil {
			return err
		}
		return q.ConversationExpireHistory(ctx, storepg.ConversationExpireHistoryParams(o))
	})
}

// Enable changes whether an already indexed folder may serve requests.
func Enable(ctx context.Context, p *db.Pool, o Owner, folder string, enabled bool) error {
	return inMailbox(ctx, p, o, func(q *storepg.Queries) error {
		if err := q.ConversationLockMailbox(ctx, o.MailboxID); err != nil {
			return err
		}
		if enabled {
			if _, err := q.ConversationMailboxAddress(ctx, storepg.ConversationMailboxAddressParams{TenantID: o.TenantID, ID: o.MailboxID}); err != nil {
				return err
			}
		}
		n, err := q.ConversationSetEnabled(ctx, storepg.ConversationSetEnabledParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: folder, Enabled: enabled})
		if err == nil && n != 1 {
			return pgx.ErrNoRows
		}
		return err
	})
}

// Sync atomically reconciles a verified snapshot and refreshes affected conversations.
func Sync(ctx context.Context, p *db.Pool, s Snapshot) error {
	return inMailbox(ctx, p, s.Owner, func(q *storepg.Queries) error {
		if err := q.ConversationLockMailbox(ctx, s.MailboxID); err != nil {
			return err
		}
		plan, err := readPlan(ctx, q, s.Owner)
		if err != nil {
			return err
		}
		if s.Address != plan.Address || len(s.Folders) == 0 {
			return errors.New("snapshot has no folders or belongs to another mailbox")
		}
		states := map[string]storepg.MailboxConversationFolders{}
		for _, v := range plan.Folders {
			states[v.Folder] = v
		}
		invalidate := false
		onlyFlags := true
		fullRebuild := false
		visibilityGroups := map[string]bool{}
		seen := map[string]bool{}
		for _, f := range s.Folders {
			if seen[f.Name] || f.Name == "" || len(f.Name) > 1024 || strings.ContainsAny(f.Name, "\x00\r\n") {
				return errors.New("invalid or duplicate folder")
			}
			if f.FlagDelta && f.AppendDelta {
				return errors.New("folder cannot set both flag_delta and append_delta")
			}
			seen[f.Name] = true
			var changed bool
			switch {
			case f.FlagDelta:
				changed, err = syncFlagDelta(ctx, q, s.Owner, states[f.Name], f, visibilityGroups)
			case f.AppendDelta:
				onlyFlags = false
				changed, err = syncAppendDelta(ctx, q, s.Owner, states[f.Name], f, visibilityGroups)
			default:
				onlyFlags = false
				fullRebuild = true
				changed, err = syncFolder(ctx, q, s.Owner, states[f.Name], f)
			}
			if err != nil {
				return fmt.Errorf("folder %q: %w", f.Name, err)
			}
			invalidate = invalidate || changed
		}
		touched := make([]string, 0, len(seen))
		for folder := range seen {
			touched = append(touched, folder)
		}
		if err = q.ConversationAdvanceOtherFolders(ctx, storepg.ConversationAdvanceOtherFoldersParams{TenantID: s.TenantID, MailboxID: s.MailboxID, Touched: touched}); err != nil {
			return err
		}
		if onlyFlags && !invalidate {
			return q.ConversationExpireHistory(ctx, storepg.ConversationExpireHistoryParams(s.Owner))
		}
		var changes []groupUpdate
		if !onlyFlags {
			rows, err := q.ConversationEdges(ctx, storepg.ConversationEdgesParams(s.Owner))
			if err != nil {
				return err
			}
			changes = assignGroups(rows)
		}
		for _, u := range changes {
			if u.changedExisting {
				invalidate = true
			}
			if !fullRebuild {
				visibilityGroups[u.GroupID] = true
				if u.oldGroup != "" {
					visibilityGroups[u.oldGroup] = true
				}
			}
		}
		if invalidate {
			if err = q.ConversationInvalidatePages(ctx, storepg.ConversationInvalidatePagesParams(s.Owner)); err != nil {
				return err
			}
		}
		for batch := range slices.Chunk(changes, 2048) {
			data, e := json.Marshal(batch)
			if e != nil {
				return e
			}
			if e = q.ConversationSetGroups(ctx, storepg.ConversationSetGroupsParams{TenantID: s.TenantID, MailboxID: s.MailboxID, Data: data}); e != nil {
				return e
			}
		}
		var groupFilter []string
		if !fullRebuild {
			groupFilter = slices.Collect(maps.Keys(visibilityGroups))
		}
		if fullRebuild || len(groupFilter) > 0 {
			if err = q.ConversationDropOldGroups(ctx, storepg.ConversationDropOldGroupsParams{TenantID: s.TenantID, MailboxID: s.MailboxID, Groups: groupFilter}); err != nil {
				return err
			}
			if err = q.ConversationBuildGroups(ctx, storepg.ConversationBuildGroupsParams{TenantID: s.TenantID, MailboxID: s.MailboxID, Groups: groupFilter}); err != nil {
				return err
			}
		}
		if err = q.ConversationCountFolders(ctx, storepg.ConversationCountFoldersParams(s.Owner)); err != nil {
			return err
		}
		return q.ConversationExpireHistory(ctx, storepg.ConversationExpireHistoryParams(s.Owner))
	})
}

func publishFolderHeaders(ctx context.Context, q *storepg.Queries, o Owner, folder, guid string, validity int64, headers []Header, flags map[int64][]string, need map[int64]bool) error {
	for batch := range slices.Chunk(headers, 1024) {
		additions := make([]storedHeader, 0, len(batch))
		for _, h := range batch {
			if !need[h.UID] || h.Size < 0 {
				return errors.New("unexpected or duplicate message header")
			}
			delete(need, h.UID)
			normalized, err := normalizeHeader(h)
			if err != nil {
				return err
			}
			normalized.Flags = flags[h.UID]
			additions = append(additions, normalized)
		}
		data, e := json.Marshal(additions)
		if e != nil {
			return e
		}
		if e = q.ConversationAddMessages(ctx, storepg.ConversationAddMessagesParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: folder, UidValidity: validity, Data: data}); e != nil {
			return e
		}
	}
	if len(need) != 0 {
		for wanted := range slices.Chunk(slices.Collect(maps.Keys(need)), 2048) {
			n, err := q.ConversationPublishStaged(ctx, storepg.ConversationPublishStagedParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: folder, Guid: guid, UidValidity: validity, Uids: wanted})
			if err != nil {
				return err
			}
			if n != int64(len(wanted)) {
				return errors.New("immutable headers missing from inventory")
			}
		}
	}
	return nil
}

func syncFolder(ctx context.Context, q *storepg.Queries, o Owner, old storepg.MailboxConversationFolders, f Folder) (bool, error) {
	if old.Revision != f.Revision {
		return false, errors.New("source revision changed; collect again")
	}
	reset := storepg.ConversationForgetFolderParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name}
	if f.Before == nil && f.After == nil && old.Revision > 0 && len(f.Flags)+len(f.Headers) == 0 {
		return true, q.ConversationForgetFolder(ctx, reset)
	}
	if f.Before == nil || f.After == nil || *f.Before != *f.After {
		return false, errors.New("mailbox changed during collection")
	}
	st := *f.Before
	if !guidPattern.MatchString(st.GUID) || st.Validity < 1 || st.Validity > math.MaxUint32 || st.Next < 1 || st.Next > math.MaxUint32 || st.Modseq < 1 || st.Count != int64(len(f.Flags)) || st.Count >= st.Next {
		return false, errors.New("incomplete Dovecot inventory")
	}
	same := old.Guid == st.GUID && old.UidValidity == st.Validity
	if same && (st.Next < old.UidNext || st.Modseq < old.HighestModseq) {
		return false, errors.New("mailbox watermark regressed")
	}
	if !same && old.Revision != 0 {
		if err := q.ConversationForgetFolder(ctx, reset); err != nil {
			return false, err
		}
	}
	err := q.ConversationStoreFolder(ctx, storepg.ConversationStoreFolderParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Guid: st.GUID, UidNext: st.Next, MessageCount: st.Count, HighestModseq: st.Modseq, Revision: old.Revision + 1, Enabled: old.Enabled})
	if err != nil {
		return false, err
	}
	live := make([]int64, 0, len(f.Flags))
	flags := map[int64][]string{}
	need := map[int64]bool{}
	for _, r := range f.Flags {
		if _, dupe := flags[r.UID]; dupe || r.UID < 1 || r.UID >= st.Next || r.Flags == nil {
			return false, errors.New("invalid flag inventory")
		}
		flags[r.UID] = r.Flags
		live = append(live, r.UID)
		if !same || r.UID >= old.UidNext {
			need[r.UID] = true
		}
	}
	removed, err := q.ConversationDeleteMissing(ctx, storepg.ConversationDeleteMissingParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, LiveUids: live})
	if err != nil {
		return false, err
	}
	invalidated := removed > 0 || (!same && old.Revision > 0)
	if same && !invalidated {
		deleted := []int64{}
		for _, r := range f.Flags {
			if slices.Contains(r.Flags, `\Deleted`) {
				deleted = append(deleted, r.UID)
			}
		}
		invalidated, err = q.ConversationVisibilityChanged(ctx, storepg.ConversationVisibilityChangedParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, Uids: live, Deleted: deleted})
		if err != nil {
			return false, err
		}
	}
	if err := publishFolderHeaders(ctx, q, o, f.Name, st.GUID, st.Validity, f.Headers, flags, need); err != nil {
		return false, err
	}
	for batch := range slices.Chunk(f.Flags, 2048) {
		data, e := json.Marshal(batch)
		if e != nil {
			return false, e
		}
		if e = q.ConversationSyncFlags(ctx, storepg.ConversationSyncFlagsParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, Data: data}); e != nil {
			return false, e
		}
	}
	count, err := q.ConversationCountMembers(ctx, storepg.ConversationCountMembersParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name})
	if err != nil {
		return false, err
	}
	if count != st.Count {
		return false, errors.New("UID inventory and stored headers disagree")
	}

	return invalidated, q.ConversationClearStaged(ctx, storepg.ConversationClearStagedParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name})
}

func normalizeHeader(h Header) (storedHeader, error) {
	if h.UID < 1 || h.UID > math.MaxUint32 || h.Size < 0 {
		return storedHeader{}, errors.New("invalid header UID or size")
	}
	sent, subject, sender := webmail.ConversationOrderFields(h.Date, h.Subject, h.Sender)
	mid := ""
	if ids := headerIDs(h.MessageID); len(ids) == 1 {
		mid = ids[0]
	}
	arrival := time.Unix(h.Arrival, 0).UTC()
	if arrival.Year() < 1 || arrival.Year() > 9999 {
		return storedHeader{}, errors.New("invalid arrival timestamp")
	}
	return storedHeader{h.UID, sent, arrival, strings.ReplaceAll(subject, "\x00", ""), strings.ReplaceAll(sender, "\x00", ""), h.Size, []string{}, mid, replyIDs(h.References, h.InReplyTo)}, nil
}

// StageBatch checkpoints immutable headers for exactly one mailbox generation.
// A staged row cannot influence a read until a complete snapshot is published.
type StageBatch struct {
	Owner
	Address  string   `json:"address"`
	Folder   string   `json:"folder"`
	GUID     string   `json:"guid"`
	Validity int64    `json:"uid_validity"`
	Headers  []Header `json:"headers"`
}

// Stage saves one checked header batch without publishing any list rows.
func Stage(ctx context.Context, p *db.Pool, b StageBatch) error {
	if b.Folder == "" || len(b.Folder) > 1024 || strings.ContainsAny(b.Folder, "\x00\r\n") || !guidPattern.MatchString(b.GUID) || b.Validity < 1 || b.Validity > math.MaxUint32 || len(b.Headers) == 0 || len(b.Headers) > 512 {
		return errors.New("invalid header checkpoint")
	}
	records := make([]storedHeader, 0, len(b.Headers))
	for _, h := range b.Headers {
		r, err := normalizeHeader(h)
		if err != nil {
			return err
		}
		records = append(records, r)
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return inMailbox(ctx, p, b.Owner, func(q *storepg.Queries) error {
		if err := q.ConversationLockMailbox(ctx, b.MailboxID); err != nil {
			return err
		}
		addr, err := q.ConversationMailboxAddress(ctx, storepg.ConversationMailboxAddressParams{TenantID: b.TenantID, ID: b.MailboxID})
		if err != nil {
			return err
		}
		if addr != b.Address {
			return errors.New("checkpoint belongs to another mailbox")
		}
		return q.ConversationStageHeaders(ctx, storepg.ConversationStageHeadersParams{TenantID: b.TenantID, MailboxID: b.MailboxID, Folder: b.Folder, Guid: b.GUID, UidValidity: b.Validity, Data: data})
	})
}

// New deliveries advance UIDNEXT. With that watermark, UIDVALIDITY, and the
// message count unchanged, Dovecot MODSEQ supplies an exact flags-only delta.
func syncFlagDelta(ctx context.Context, q *storepg.Queries, o Owner, old storepg.MailboxConversationFolders, f Folder, visibilityGroups map[string]bool) (bool, error) {
	if old.Revision == 0 || old.Revision != f.Revision || f.Before == nil || f.After == nil || *f.Before != *f.After || len(f.Headers) != 0 {
		return false, errors.New("invalid flag delta checkpoint")
	}
	st := *f.Before
	if old.Guid != st.GUID || old.UidValidity != st.Validity || old.UidNext != st.Next || old.MessageCount != st.Count || old.HighestModseq >= st.Modseq {
		return false, errors.New("flag delta crossed a membership or generation change")
	}
	groups := map[string]int64{}
	visibilityChanged := false
	byUID := map[int64][]string{}
	for _, r := range f.Flags {
		if _, ok := byUID[r.UID]; ok || r.UID < 1 || r.UID >= st.Next || r.Flags == nil {
			return false, errors.New("invalid flag delta UID")
		}
		byUID[r.UID] = r.Flags
	}
	for batch := range slices.Chunk(f.Flags, 2048) {
		uids := make([]int64, len(batch))
		for i, r := range batch {
			uids[i] = r.UID
		}
		previous, err := q.ConversationFlagStates(ctx, storepg.ConversationFlagStatesParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Uids: uids})
		if err != nil {
			return false, err
		}
		if len(previous) != len(batch) {
			return false, errors.New("flag delta contains unknown UID")
		}
		changed := make([]FlagRow, 0, len(previous))
		for _, r := range previous {
			flags := byUID[r.Uid]
			if slices.Equal(flags, r.Flags) {
				continue
			}
			changed = append(changed, FlagRow{r.Uid, flags})
			if slices.Contains(flags, `\Deleted`) != slices.Contains(r.Flags, `\Deleted`) {
				visibilityChanged = true
				visibilityGroups[r.ConversationID] = true
			}
			if !slices.Contains(flags, `\Deleted`) && slices.Contains(flags, `\Seen`) != slices.Contains(r.Flags, `\Seen`) {
				if slices.Contains(flags, `\Seen`) {
					groups[r.ConversationID]--
				} else {
					groups[r.ConversationID]++
				}
			}
		}
		if len(changed) == 0 {
			continue
		}
		data, err := json.Marshal(changed)
		if err != nil {
			return false, err
		}
		if err = q.ConversationSyncFlags(ctx, storepg.ConversationSyncFlagsParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, Data: data}); err != nil {
			return false, err
		}
	}
	if visibilityChanged {
		for id := range groups {
			visibilityGroups[id] = true
		}
	}
	if !visibilityChanged && len(groups) > 0 {
		type adjustment struct {
			ID    string `json:"conversation_id"`
			Delta int64  `json:"delta"`
		}
		changes := make([]adjustment, 0, len(groups))
		for id, delta := range groups {
			if delta != 0 {
				changes = append(changes, adjustment{id, delta})
			}
		}
		data, err := json.Marshal(changes)
		if err != nil {
			return false, err
		}
		n, err := q.ConversationAdjustUnreadCounts(ctx, storepg.ConversationAdjustUnreadCountsParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Data: data})
		if err != nil {
			return false, err
		}
		if n != int64(len(changes)) {
			return false, errors.New("flag delta lost conversation projection")
		}

	}
	return visibilityChanged, q.ConversationStoreFolder(ctx, storepg.ConversationStoreFolderParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Guid: st.GUID, UidNext: st.Next, MessageCount: st.Count, HighestModseq: st.Modseq, Revision: old.Revision + 1, Enabled: old.Enabled})
}

// syncAppendDelta processes pure new-message deliveries (and any concurrent
// MODSEQ flag updates on existing messages) without scanning or rebuilding
// the entire mailbox.
func syncAppendDelta(ctx context.Context, q *storepg.Queries, o Owner, old storepg.MailboxConversationFolders, f Folder, affectedGroups map[string]bool) (bool, error) {
	if old.Revision == 0 || old.Revision != f.Revision || f.Before == nil || f.After == nil || *f.Before != *f.After {
		return false, errors.New("invalid append delta checkpoint")
	}
	st := *f.Before
	if !guidPattern.MatchString(st.GUID) || st.Validity < 1 || st.Validity > math.MaxUint32 || st.Next < 1 || st.Next > math.MaxUint32 || st.Modseq < 1 || st.Count >= st.Next {
		return false, errors.New("incomplete Dovecot inventory")
	}
	if old.Guid != st.GUID || old.UidValidity != st.Validity || st.Next <= old.UidNext || st.Count <= old.MessageCount || st.Modseq <= old.HighestModseq {
		return false, errors.New("append delta requires monotonic pure-append advance")
	}
	seenUID := map[int64]bool{}
	existingFlags := make([]FlagRow, 0)
	newFlags := make([]FlagRow, 0)
	newFlagMap := map[int64][]string{}
	need := map[int64]bool{}
	for _, r := range f.Flags {
		if seenUID[r.UID] || r.UID < 1 || r.UID >= st.Next || r.Flags == nil {
			return false, errors.New("invalid append delta UID")
		}
		seenUID[r.UID] = true
		if r.UID < old.UidNext {
			existingFlags = append(existingFlags, r)
		} else {
			newFlags = append(newFlags, r)
			newFlagMap[r.UID] = r.Flags
			need[r.UID] = true
		}
	}
	if old.MessageCount+int64(len(newFlags)) != st.Count {
		return false, errors.New("append delta message count mismatch")
	}
	invalidated := false
	if len(existingFlags) > 0 {
		byUID := make(map[int64][]string, len(existingFlags))
		for _, r := range existingFlags {
			byUID[r.UID] = r.Flags
		}
		for batch := range slices.Chunk(existingFlags, 2048) {
			uids := make([]int64, len(batch))
			for i, r := range batch {
				uids[i] = r.UID
			}
			previous, err := q.ConversationFlagStates(ctx, storepg.ConversationFlagStatesParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Uids: uids})
			if err != nil {
				return false, err
			}
			if len(previous) != len(batch) {
				return false, errors.New("append delta contains unknown existing UID")
			}
			changed := make([]FlagRow, 0, len(previous))
			for _, r := range previous {
				flags := byUID[r.Uid]
				if slices.Equal(flags, r.Flags) {
					continue
				}
				changed = append(changed, FlagRow{r.Uid, flags})
				affectedGroups[r.ConversationID] = true
				if slices.Contains(flags, `\Deleted`) != slices.Contains(r.Flags, `\Deleted`) {
					invalidated = true
				}
			}
			if len(changed) == 0 {
				continue
			}
			data, err := json.Marshal(changed)
			if err != nil {
				return false, err
			}
			if err = q.ConversationSyncFlags(ctx, storepg.ConversationSyncFlagsParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, Data: data}); err != nil {
				return false, err
			}
		}
	}
	stagedLeftover := len(need) > len(f.Headers)
	if err := publishFolderHeaders(ctx, q, o, f.Name, st.GUID, st.Validity, f.Headers, newFlagMap, need); err != nil {
		return false, err
	}
	if stagedLeftover {
		for batch := range slices.Chunk(newFlags, 2048) {
			data, err := json.Marshal(batch)
			if err != nil {
				return false, err
			}
			if err = q.ConversationSyncFlags(ctx, storepg.ConversationSyncFlagsParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, Data: data}); err != nil {
				return false, err
			}
		}
	}
	count, err := q.ConversationCountMembers(ctx, storepg.ConversationCountMembersParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name})
	if err != nil {
		return false, err
	}
	if count != st.Count {
		return false, errors.New("UID inventory and stored headers disagree")
	}
	if err = q.ConversationClearStaged(ctx, storepg.ConversationClearStagedParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name}); err != nil {
		return false, err
	}
	return invalidated, q.ConversationStoreFolder(ctx, storepg.ConversationStoreFolderParams{TenantID: o.TenantID, MailboxID: o.MailboxID, Folder: f.Name, UidValidity: st.Validity, Guid: st.GUID, UidNext: st.Next, MessageCount: st.Count, HighestModseq: st.Modseq, Revision: old.Revision + 1, Enabled: old.Enabled})
}
