package eas

// Sync command implementation (Task EAS-003). The backend owns the request
// parse, per-collection sync key state, windowing and ceilings. Conflict
// policy: the server always wins. A client Change is applied only when the
// item is still in the device's synced set (i.e. the client had the base
// state); anything else - an unknown ServerId, an item deleted elsewhere, a
// stale base - answers with the documented item status and the server state
// is re-emitted on the next sync. Tombstones never resurrect: an item removed
// from the stored set only reappears through a new change-log entry, a live
// IMAP UID, or a fresh full sync (key 0).

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/store"
)

// Server-side ceilings. The client window is clamped to MaxItems and every
// response is additionally bounded in items per request and approximate WBXML
// bytes per request.
const (
	// DefaultMaxItems is the per-collection item cap.
	DefaultMaxItems = 100
	// MaxItemsPerRequest caps emitted commands across all collections.
	MaxItemsPerRequest = 300
	// DefaultMaxResponseBytes is the approximate response byte ceiling.
	DefaultMaxResponseBytes = 512 << 10
	// MaxPreviewRunes bounds the body preview (truncation, not a second body
	// store: mail bodies stay in Maildir/IMAP).
	MaxPreviewRunes = 255
	// MaxPreviewFetches bounds the per-request full-message fetches used for
	// previews and To/Cc on email Adds.
	MaxPreviewFetches = 10
	// changeLogBatch bounds one change-log scan.
	changeLogBatch = 500
)

// Dedicated guard connections are process-bounded as well as request-timed.
var syncGuardSlots = make(chan struct{}, 8)

// SyncRequest carries everything HandleSync needs beyond the parsed node.
type SyncRequest struct {
	Session  Session
	DeviceID string
	Node     *Node
	// Mail is the per-request email source; nil means email collections
	// answer with the documented server-error status.
	Mail MailSource
}

// SyncBackend is the EAS-003 Sync handler.
type SyncBackend struct {
	// Store is the extracted storage seam (contract v4 §2). Construct with
	// NewSyncBackend (PG adapter over the original package functions — zero
	// behavior change) or NewSyncBackendSQLite (slice mirror).
	Store SyncStorage
	// PG marks the original PG runtime: it enables the PG-only faces the
	// contract keeps out of the slice mirror (the dedicated guard connection
	// with its advisory lock and the PlatformRestoreSyncEpoch read). The
	// slice runtime serializes through SQLite's single writer instead; the
	// observable outcomes are identical (contract §4 BUSY/replay rows).
	PG bool
	// pgPool is the PG pool for the PG-only faces (guard connection and
	// PlatformRestoreSyncEpoch). nil on the slice runtime.
	pgPool *db.Pool
	// Mail builds the per-request IMAP source.
	Mail MailSourceFactory
	// AllowedFolders resolves the session-exposed email folder id set for
	// the §3 ownership check. nil keeps the legacy behavior (no check) on
	// the PG runtime; the slice runtime always wires it.
	AllowedFolders func(ctx context.Context, sess Session) (map[string]bool, error)
	// MaxItems clamps the client window per collection. Zero uses DefaultMaxItems.
	MaxItems int
	// MaxResponseBytes bounds the emitted response. Zero uses the default.
	MaxResponseBytes int
	// claimErr carries a storage error (e.g. SQLITE_BUSY after bounded
	// retries) out of applyEmailCommands so the caller answers server-error
	// instead of InvalidKey — §4's fail-closed distinction. Read by
	// syncEmailCollection right after the claim; reset per call.
	claimErr error
}

// wantsMail tells the transport this backend consumes the per-request email
// source. Kept unexported: it is transport wiring, not API.
func (b *SyncBackend) wantsMail() bool { return true }

// NewSyncBackend returns a backend with defaults applied (PG runtime).
func NewSyncBackend(pool *db.Pool) *SyncBackend {
	return &SyncBackend{Store: NewPGSyncStorage(pool), PG: true, pgPool: pool, MaxItems: DefaultMaxItems, MaxResponseBytes: DefaultMaxResponseBytes}
}

// NewSyncBackendSQLite returns the slice-runtime backend over the SQLite
// storage mirror (contract v4 §1/§2).
func NewSyncBackendSQLite(store SyncStorage) *SyncBackend {
	return &SyncBackend{Store: store, MaxItems: DefaultMaxItems, MaxResponseBytes: DefaultMaxResponseBytes}
}

// collectionResult is one collection's outcome.
type collectionResult struct {
	syncKey       string
	status        string
	commands      []*Node
	responses     []*Node
	moreAvailable bool
}

// HandleSync implements SyncHandler.
func (b *SyncBackend) HandleSync(ctx context.Context, req *SyncRequest) (*Node, error) {
	resp := Element(pageAirSync, tokSync)
	if req == nil || req.Node == nil || req.Node.Token != tokSync || req.Node.Page != pageAirSync {
		resp.Add(Text(pageAirSync, tokStatus, syncStatusProtocolError))
		return resp, nil
	}
	// Every collection below reads and writes this mailbox's tenant rows; bind
	// the authenticated tenant once at this trusted EAS entry.
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopeTenant, TenantID: req.Session.TenantID})
	cols := req.Node.Child(tokCollections)
	if cols == nil || len(cols.Children) == 0 {
		resp.Add(Text(pageAirSync, tokStatus, syncStatusProtocolError))
		return resp, nil
	}
	if b.Store == nil {
		return resp.Add(Text(pageAirSync, tokStatus, syncStatusServerError)), nil
	}
	// A guard must not occupy the business pool: all collection helpers use
	// their own scoped transactions, including installations with MaxConns=1.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case syncGuardSlots <- struct{}{}:
		defer func() { <-syncGuardSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// PG runtime: the dedicated guard connection holds the per-mailbox EAS
	// advisory lock across the whole machine run. Slice runtime: SQLite's
	// single writer serializes the same critical section (each storage op is
	// its own transaction; the claim CAS + guarded P3 commit give the same
	// consume-or-replay outcomes, contract §4) — declared mirror difference.
	if b.PG {
		guardConn, err := pgx.ConnectConfig(ctx, b.pgPool.Config().ConnConfig.Copy())
		if err != nil {
			return nil, err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = guardConn.Close(cleanup)
		}()
		guard, err := guardConn.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = guard.Rollback(cleanup)
		}()
		if err = db.Queries(guard).LockMailboxEASSync(ctx, store.LockMailboxEASSyncParams{TenantID: strconv.FormatInt(req.Session.TenantID, 10), MailboxID: strconv.FormatInt(req.Session.MailboxID, 10), DeviceID: req.DeviceID}); err != nil {
			return nil, err
		}
	}

	maxItems := b.MaxItems
	if maxItems <= 0 {
		maxItems = DefaultMaxItems
	}
	maxBytes := b.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	budget := &syncBudget{itemsLeft: MaxItemsPerRequest, bytesLeft: maxBytes}
	collectionsNode := Element(pageAirSync, tokCollections)
	for _, col := range cols.Children {
		if col.Token != tokCollection {
			resp.Children = nil
			resp.Add(Text(pageAirSync, tokStatus, syncStatusProtocolError))
			return resp, nil
		}
		if budget.itemsLeft <= 0 || budget.bytesLeft <= 0 {
			break // request ceilings hit: remaining collections wait for the next sync
		}
		parsed := parseCollection(col)
		result := b.handleCollection(ctx, req, parsed, maxItems, budget)
		collectionsNode.Add(renderCollection(parsed.collectionID, result))
	}
	if len(collectionsNode.Children) == 0 {
		// Every collection was starved by the request ceilings.
		resp.Add(Text(pageAirSync, tokStatus, syncStatusProtocolError))
		return resp, nil
	}
	resp.Add(collectionsNode)
	return resp, nil
}

// syncBudget tracks the per-request item and byte ceilings.
type syncBudget struct {
	itemsLeft int
	bytesLeft int
}

// itemsLeftOk reports whether another command may be emitted.
func (b *syncBudget) itemsLeftOk() bool { return b.itemsLeft > 0 && b.bytesLeft > 0 }

// chargeCommand accounts one emitted command element; returns false when the
// budget is spent and the caller must stop and report MoreAvailable.
func (b *syncBudget) chargeCommand(cmd *Node) bool {
	if b.itemsLeft <= 0 || b.bytesLeft <= 0 {
		return false
	}
	size := len(Encode(cmd))
	if size > b.bytesLeft {
		return false
	}
	b.itemsLeft--
	b.bytesLeft -= size
	return true
}

// parsedCollection is the decoded client collection element.
type parsedCollection struct {
	syncKey      string
	collectionID string
	windowSize   int
	// commands are the client-side operations in request order.
	commands []*Node
	// raw points at the request element for diagnostics.
	raw *Node
}

func parseCollection(col *Node) parsedCollection {
	p := parsedCollection{syncKey: "0", collectionID: col.ChildText(tokCollectionID), raw: col}
	if k := col.ChildText(tokSyncKey); k != "" {
		p.syncKey = k
	}
	if ws := col.ChildText(tokWindowSize); ws != "" {
		if n, err := strconv.Atoi(ws); err == nil && n > 0 {
			p.windowSize = n
		}
	}
	commandNodes := col.Children
	if commands := nodeOnPage(col, pageAirSync, tokCommands); commands != nil {
		commandNodes = commands.Children
	}
	for _, c := range commandNodes {
		switch c.Token {
		case tokAdd, tokChange, tokDelete, tokFetch:
			p.commands = append(p.commands, c)
		}
	}
	return p
}

// handleCollection dispatches one collection to its class handler. Unknown
// collection ids answer Status 8 (fail closed: a foreign collection never
// resolves inside this mailbox's RLS scope).
func (b *SyncBackend) handleCollection(ctx context.Context, req *SyncRequest, p parsedCollection, maxItems int, budget *syncBudget) collectionResult {
	// §3 ownership check (slice runtime): the email folder must belong to
	// the session-exposed set — checked BEFORE the generation claim so a
	// foreign folder costs zero side effects.
	if !b.PG && b.AllowedFolders != nil && strings.HasPrefix(p.collectionID, "e:") {
		ids, err := b.AllowedFolders(ctx, req.Session)
		if err != nil {
			return collectionResult{status: syncStatusServerError}
		}
		if !ids[strings.TrimPrefix(p.collectionID, "e:")] {
			return collectionResult{status: syncStatusInvalidKey}
		}
	}
	switch {
	case strings.HasPrefix(p.collectionID, "e:"):
		return b.syncEmailCollection(ctx, req, p, maxItems, budget)
	case strings.HasPrefix(p.collectionID, "ab:"):
		return b.syncContactsCollection(ctx, req, p, budget)
	case strings.HasPrefix(p.collectionID, "cal:"):
		return b.syncCalendarCollection(ctx, req, p, budget)
	default:
		return collectionResult{status: syncStatusObjectDeleted}
	}
}

// renderCollection serializes one result element. Element order follows the
// MS-ASCMD Sync collection schema: SyncKey, CollectionId, Status, Responses,
// Commands, MoreAvailable.
func renderCollection(collectionID string, r collectionResult) *Node {
	col := Element(pageAirSync, tokCollection)
	if r.status == syncStatusSuccess {
		col.Add(Text(pageAirSync, tokSyncKey, r.syncKey))
	}
	col.Add(Text(pageAirSync, tokCollectionID, collectionID))
	col.Add(Text(pageAirSync, tokStatus, r.status))
	if len(r.responses) > 0 {
		responses := Element(pageAirSync, tokResponses)
		responses.Children = r.responses
		col.Add(responses)
	}
	if len(r.commands) > 0 {
		commands := Element(pageAirSync, tokCommands)
		commands.Children = r.commands
		col.Add(commands)
	}
	if r.moreAvailable {
		col.Add(Element(pageAirSync, tokMoreAvailable))
	}
	return col
}

// isBusyError reports SQLITE_BUSY/locked storage errors for the bounded
// retry path (contract §4).
func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "database is locked") || strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "busy")
}

// addCommand builds a server-side Add/Change/Delete command element.
func addCommand(token byte, serverID string, appData *Node) *Node {
	cmd := Element(pageAirSync, token)
	cmd.Add(Text(pageAirSync, tokServerID, serverID))
	cmd.Add(appData)
	return cmd
}

// deleteCommand builds a server-side Delete command element.
func deleteCommand(serverID string) *Node {
	return Element(pageAirSync, tokDelete).Add(Text(pageAirSync, tokServerID, serverID))
}

// responseEntry builds a per-client-command response element.
func responseEntry(token byte, serverID, clientID, status string) *Node {
	entry := Element(pageAirSync, token)
	if serverID != "" {
		entry.Add(Text(pageAirSync, tokServerID, serverID))
	}
	if clientID != "" {
		entry.Add(Text(pageAirSync, tokClientID, clientID))
	}
	entry.Add(Text(pageAirSync, tokStatus, status))
	return entry
}

// tokCommands is page 0 0x16 (Commands element).
const tokCommands = byte(0x16)

// keyCheck validates the client key against stored state. It returns the
// working state, whether this is a full sync, and the status to answer with
// (success when valid, Status 9 after invalidating the stored state).
func (b *SyncBackend) keyCheck(ctx context.Context, req *SyncRequest, folderID, key string) (collectionState, map[string]itemRow, bool, string, error) {
	if b.Store == nil {
		return collectionState{}, nil, false, syncStatusServerError, nil
	}
	var state collectionState
	stateExists := false
	var items map[string]itemRow
	st, err := b.Store.LoadCollectionState(ctx, req.Session, req.DeviceID, folderID)
	switch {
	case err == nil:
		stateExists = true
		state = st
	case errors.Is(err, ErrNotFound):
		// Slice runtime: the PG PlatformRestoreSyncEpoch face is not ported.
		// With no stored state every non-full client key answers Status 9
		// regardless of the seed epoch, so epoch 0 is observably identical.
		if b.PG {
			epoch, epochErr := db.Queries(b.pgPool.Pool).PlatformRestoreSyncEpoch(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}))
			if epochErr != nil {
				return state, nil, false, syncStatusServerError, epochErr
			}
			state = collectionState{Epoch: epoch}
		} else {
			state = collectionState{}
		}
	default:
		return state, nil, false, syncStatusServerError, err
	}
	if items, err = b.Store.LoadItems(ctx, req.Session, req.DeviceID, folderID); err != nil {
		return state, nil, false, syncStatusServerError, err
	}
	epoch, seq, fullSync, ok := parseSyncKey(key)
	if !ok || (!fullSync && (!stateExists || epoch != state.Epoch || seq != state.ChangeSeq)) {
		// Reject stale or malformed keys without destroying the valid snapshot.
		// A subsequent explicit key 0 starts a new generation.
		return state, items, false, syncStatusInvalidKey, nil
	}
	if fullSync {
		var generation [8]byte
		if _, err = rand.Read(generation[:]); err != nil {
			return state, nil, false, syncStatusServerError, err
		}
		epoch := int64(binary.BigEndian.Uint64(generation[:]) & ((1 << 63) - 1))
		if epoch == 0 {
			epoch = 1
		}
		state = collectionState{Epoch: epoch}
		items = map[string]itemRow{}
	}
	return state, items, fullSync, syncStatusSuccess, nil
}

// syncKeyBelowFloor reports whether the stored cursor of an incremental sync predates the mailbox sync
// floor raised by the trash purge (M5 §14.3): the purged tombstones' change rows are gone, so the device
// can no longer be told what was deleted. The caller answers Status 9 and the device restarts from
// SyncKey 0. A full sync and cursor 0 (a truncated full sync still being paged) are always valid.
func syncKeyBelowFloor(ctx context.Context, req *SyncRequest, resourceType string, fullSync bool, state collectionState) (bool, error) {
	if fullSync || state.ChangeSeq <= 0 {
		return false, nil
	}
	return trash.CursorBelowFloor(ctx, trash.Owner{TenantID: req.Session.TenantID, MailboxID: req.Session.MailboxID}, resourceType, state.ChangeSeq)
}

// replaceItemsAll rewrites the whole item set for a collection.
func replaceItemsAll(ctx context.Context, pool *db.Pool, sess Session, deviceID, folderID string, items map[string]itemRow) error {
	tx, err := pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := replaceItemsTx(ctx, tx, sess, deviceID, folderID, items); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
