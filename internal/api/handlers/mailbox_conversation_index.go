package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	ci "github.com/bushixiucai/urmail/internal/store/conversationpg"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type conversationView struct {
	filters *ConversationFilters
	pool    *db.Pool
	owner   ci.Owner
	source  webmail.ConversationSource
	scopes  map[string]ci.Scope
	ctx     context.Context
}

func (h *MailboxNativeHandler) conversationView(c *gin.Context, client webmail.Client, session webmail.Session, folder string) (*conversationView, bool) {
	source, ok := client.(webmail.ConversationSource)
	if !ok || h.ConversationPool == nil || h.ConversationPool.IsSQLite() || h.ConversationPool.IsPlatform() {
		return nil, false
	}
	v := &conversationView{pool: h.ConversationPool, filters: h.ConversationFilters, owner: ci.Owner{TenantID: session.TenantID, MailboxID: session.MailboxID}, source: source, ctx: c.Request.Context()}
	scopes, err := v.states()
	if err != nil {
		return v, false
	}
	if !scopes[folder].Enabled {
		return nil, false
	}
	v.scopes = scopes
	return v, true
}

func (v *conversationView) read(fn func(pgx.Tx) error) error {
	tx, err := v.pool.MailboxTx(v.ctx, v.owner.TenantID, v.owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(v.ctx) }()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(v.ctx)
}
func (v *conversationView) states() (map[string]ci.Scope, error) {
	var scopes map[string]ci.Scope
	err := v.read(func(tx pgx.Tx) error {
		var err error
		scopes, err = ci.ReadScopes(v.ctx, tx, v.owner)
		return err
	})
	return scopes, err
}

// Folder generations originate in PostgreSQL bigint but the IMAP wire ID is uint32.
func conversationValidity(s ci.Scope) uint32 {
	if s.UidValidity < 1 || s.UidValidity > math.MaxUint32 {
		return 0
	}
	return uint32(s.UidValidity)
}

func projectionStamp(scope ci.Scope) webmail.ConversationStamp {
	return webmail.ConversationStamp{Validity: scope.UidValidity, Next: scope.UidNext, Count: scope.MessageCount, Modseq: scope.HighestModseq}
}
func (v *conversationView) live(scope ci.Scope) bool {
	stamp, err := v.source.ConversationStamp(v.ctx, scope.Folder)
	return err == nil && stamp == projectionStamp(scope)
}

func (v *conversationView) unchanged(scopes []ci.Scope) bool {
	states, err := v.states()
	if err != nil {
		return false
	}
	for _, s := range scopes {
		now, ok := states[s.Folder]
		if !ok || now.Revision != s.Revision || now.UidValidity != s.UidValidity || now.Enabled != s.Enabled || !v.live(s) {
			return false
		}
	}
	return true
}

func (v *conversationView) matches(s ci.Scope, q string) ([]int64, error) {
	if q == "" {
		return nil, nil
	}
	key := conversationScopeID([]ci.Scope{s}, "filter", q)
	if matches, ok := v.filters.lookup(key); ok {
		return matches, nil
	}
	validity, uids, err := v.source.MatchingUIDs(v.ctx, s.Folder, q, false)
	if err != nil {
		return nil, err
	}
	if int64(validity) != s.UidValidity {
		return nil, webmail.ErrConversationChanged
	}
	matches := make([]int64, len(uids))
	for i, uid := range uids {
		matches[i] = int64(uid)
	}
	v.filters.put(key, matches)
	return matches, nil
}

// Cursors authenticate the sort and filter scope, projected generation and
// anchor. A rolling process restart with an ephemeral key simply resets pages.
var processConversationKey = func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}()

func (h *MailboxNativeHandler) cursorKey() []byte {
	if len(h.RenderKey) > 0 {
		return h.RenderKey
	}
	return processConversationKey
}

type conversationCursor struct {
	Revision int64       `json:"v,omitempty"`
	Expires  int64       `json:"e,omitempty"`
	Rows     int64       `json:"r,omitempty"`
	Messages int64       `json:"m,omitempty"`
	Scope    string      `json:"s"`
	ID       string      `json:"i,omitempty"`
	Position ci.Position `json:"p,omitzero"`
}

func conversationSignature(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}
func (h *MailboxNativeHandler) signCursor(c conversationCursor) string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(append(data, conversationSignature(h.cursorKey(), data)...))
}
func (h *MailboxNativeHandler) parseCursor(token, scope string) (conversationCursor, bool) {
	if len(token) > 4096 {
		return conversationCursor{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) <= sha256.Size {
		return conversationCursor{}, false
	}
	data, sig := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	var c conversationCursor
	if !hmac.Equal(sig, conversationSignature(h.cursorKey(), data)) || json.Unmarshal(data, &c) != nil || c.Scope != scope {
		return conversationCursor{}, false
	}
	return c, true
}

func conversationScopeID(scopes []ci.Scope, parts ...string) string {
	for _, s := range scopes {
		parts = append(parts, strconv.FormatInt(s.TenantID, 10), strconv.FormatInt(s.MailboxID, 10), s.Folder,
			strconv.FormatInt(s.UidValidity, 10), strconv.FormatInt(s.Revision, 10))
	}
	data, _ := json.Marshal(parts)
	digest := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func containsOriginalMatches(current, original []int64) bool {
	if len(original) > len(current) {
		return false
	}
	currentSet := make(map[int64]bool, len(current))
	for _, uid := range current {
		currentSet[uid] = true
	}
	for _, uid := range original {
		if !currentSet[uid] {
			return false
		}
	}
	return true
}

type indexedMessage struct {
	webmail.MessageSummary
	ConversationID string `json:"conversation_id"`
	Count          int    `json:"conversation_count"`
	Unread         int    `json:"conversation_unread"`
}

func (h *MailboxNativeHandler) indexedList(c *gin.Context, client webmail.Client, session webmail.Session, folder string, opts webmail.ListOpts) bool {
	token := c.Query("page_token")
	retry := func(hasCursor bool) bool {
		if !hasCursor {
			return false
		}
		c.Header("Retry-After", "2")
		authError(c, http.StatusConflict, "FOLDER_CONFLICT")
		return true
	}
	v, ok := h.conversationView(c, client, session, folder)
	if !ok {
		if v != nil {
			c.Header("Retry-After", "2")
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return true
		}
		return false
	}
	s := v.scopes[folder]
	scope := s
	scope.Revision = 0 // The signed cursor carries its independently checked snapshot version.
	scopeID := conversationScopeID([]ci.Scope{scope}, "list", opts.Query, opts.SortBy, strconv.FormatBool(opts.SortDesc))
	cursor, valid := h.parseCursor(token, scopeID)
	now := time.Now()
	valid = valid && cursor.Revision >= s.MinPageRevision && cursor.Revision <= s.Revision && now.Unix() < cursor.Expires
	observed, err := v.source.ConversationStamp(v.ctx, folder)
	if errors.Is(err, webmail.ErrConversationFolderUnavailable) {
		authError(c, 404, "MESSAGE_NOT_FOUND")
		return true
	}
	if err != nil {
		c.Header("Retry-After", "2")
		authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
		return true
	}
	if observed.Validity != s.UidValidity {
		// The old namespace is no longer addressable. Rebuild the current
		// individual page and explicitly purge stale UID-based browser state.
		c.Set("mailbox_conversation_reset", true)
		return false
	}
	if observed != projectionStamp(s) {
		return retry(true)
	}
	matches, err := v.matches(s, opts.Query)
	if err != nil {
		if errors.Is(err, webmail.ErrInvalidSearchQuery) {
			authError(c, http.StatusBadRequest, "INVALID_SEARCH_QUERY")
			return true
		}
		return retry(true)
	}
	if valid && cursor.Revision != s.Revision && opts.Query != "" {
		old := s
		old.Revision = cursor.Revision
		pinned, found := v.filters.lookup(conversationScopeID([]ci.Scope{old}, "filter", opts.Query))
		// If any original match is now invisible, refresh the filtered scope.
		// Pure arrivals leave its complete, previously matched UID set unchanged.
		valid = found && containsOriginalMatches(matches, pinned)
		if valid {
			matches = pinned
		}
	}
	reset := token != "" && !valid || opts.CursorUID != 0 || opts.Offset != 0
	if !valid {
		cursor = conversationCursor{Scope: scopeID, Revision: s.Revision, Expires: now.Add(2 * time.Minute).Unix()}
	}
	var page ci.Page
	limit := min(50, opts.Limit)
	err = v.read(func(tx pgx.Tx) error {
		var e error
		page, e = ci.ReadPage(v.ctx, tx, s, opts.SortBy, opts.SortDesc, limit, cursor.ID, matches, cursor.Revision)
		return e
	})
	if err != nil {
		return retry(true)
	}
	if valid && len(page.Rows) == 0 {
		// Continuations are minted only with at least one row beyond the boundary.
		// An empty result cannot be a verified continuation of the signed snapshot.
		return retry(true)
	}
	uids := make([]uint32, len(page.Rows))
	for i, row := range page.Rows {
		uids[i] = row.UID
	}
	sums, err := v.source.ConversationSummaries(v.ctx, s.Folder, conversationValidity(s), uids, opts.Preview)
	if err != nil || len(sums) != len(uids) || !v.unchanged([]ci.Scope{s}) {
		return retry(true)
	}
	rows := make([]indexedMessage, len(sums))
	for i, sum := range sums {
		if sum.UID != uids[i] || int64(sum.UIDValidity) != s.UidValidity {
			return retry(true)
		}
		r := page.Rows[i]
		rows[i] = indexedMessage{sum, r.ID, r.Count, r.Unread}
	}
	next := ""
	if valid {
		page.Total = cursor.Rows
		page.Messages = cursor.Messages
	}
	if page.More && len(rows) > 0 {
		cursor.ID = rows[len(rows)-1].ConversationID
		cursor.Rows = page.Total
		cursor.Messages = page.Messages
		next = h.signCursor(cursor)
	}
	c.Header("Cache-Control", "private, no-store")
	c.Set("mailbox_list_view", "indexed")
	c.JSON(200, gin.H{"messages": rows, "uid_validity": s.UidValidity, "total": page.Total, "total_messages": page.Messages,
		"limit": limit, "q": opts.Query, "sort": opts.SortBy, "server_sorted": true, "thread_scope": "folder", "conversation_mode": "indexed",
		"conversation_revision": s.Revision, "snapshot_revision": cursor.Revision, "next_page_token": next, "cursor_reset": reset, "next_cursor": 0})
	return true
}

func (h *MailboxNativeHandler) indexedMembers(c *gin.Context, client webmail.Client, owner webmail.Session, folder string, uid uint32, limit int) {
	conflict := func() { authError(c, http.StatusConflict, "FOLDER_CONFLICT") }
	validity, err := strconv.ParseUint(c.Query("uid_validity"), 10, 32)
	id := c.Query("conversation_id")
	before, after := c.Query("before"), c.Query("after")
	if !ci.ValidID(id) || err != nil || validity == 0 || before != "" && after != "" {
		authError(c, 400, "INVALID_THREAD_QUERY")
		return
	}
	v, ok := h.conversationView(c, client, owner, folder)
	if !ok {
		conflict()
		return
	}
	s := v.scopes[folder]
	if s.UidValidity != int64(validity) || !v.live(s) {
		conflict()
		return
	}
	folders, err := client.ListFolders(v.ctx)
	if err != nil {
		authError(c, 502, "IMAP_UNAVAILABLE")
		return
	}
	if !selectableFolder(folders, folder) {
		authError(c, 404, "MESSAGE_NOT_FOUND")
		return
	}
	scopes := []ci.Scope{s}
	memberScope := "indexed"
	listed := map[string]bool{folder: true}
	for _, aux := range []string{"INBOX", webmail.ResolveSentFolder(folders)} {
		if aux == "" || listed[aux] || !selectableFolder(folders, aux) {
			continue
		}
		listed[aux] = true
		state, exists := v.scopes[aux]
		if !exists || !v.live(state) {
			memberScope = "bounded"
			continue
		}
		scopes = append(scopes, state)
	}
	cursorScopes := slices.Clone(scopes)
	for i := range cursorScopes {
		cursorScopes[i].Revision = cursorScopes[i].MinPageRevision
	}
	membersScope := func(group string) string {
		return conversationScopeID(cursorScopes, "members", group, folder, strconv.FormatUint(uint64(uid), 10))
	}
	var pos ci.Position
	direction := "anchor"
	if before != "" || after != "" {
		direction = "before"
		token := before
		if after != "" {
			token = after
			direction = "after"
		}
		cursor, valid := h.parseCursor(token, membersScope(id))
		if !valid || cursor.Position.UID == 0 {
			conflict()
			return
		}
		pos = cursor.Position
	}
	var members ci.Members
	err = v.read(func(tx pgx.Tx) error {
		var e error
		members, e = ci.ReadMembers(v.ctx, tx, s, uid, scopes, pos, direction, limit)
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, 404, "MESSAGE_NOT_FOUND")
		return
	}
	if err != nil || pos.UID != 0 && id != members.ID {
		conflict()
		return
	}
	byPos := make(map[ci.Position]webmail.MessageSummary)
	for _, state := range scopes {
		var uids []uint32
		for _, p := range members.Positions {
			if p.Folder == state.Folder {
				uids = append(uids, p.UID)
			}
		}
		if len(uids) == 0 {
			continue
		}
		rows, e := v.source.ConversationSummaries(v.ctx, state.Folder, conversationValidity(state), uids, false)
		if e != nil || len(rows) != len(uids) {
			conflict()
			return
		}
		for _, row := range rows {
			if int64(row.UIDValidity) != state.UidValidity {
				conflict()
				return
			}
			row.Folder = state.Folder
			row.FolderEnc = webmail.EncodeFolderName(state.Folder)
			byPos[ci.Position{Folder: state.Folder, UID: row.UID}] = row
		}
	}
	if !v.unchanged(scopes) {
		conflict()
		return
	}
	rows := make([]webmail.MessageSummary, 0, len(members.Positions))
	for _, p := range members.Positions {
		r, ok := byPos[p]
		if !ok {
			conflict()
			return
		}
		rows = append(rows, r)
	}
	memberToken := func(p ci.Position) string {
		return h.signCursor(conversationCursor{Scope: membersScope(members.ID), Position: p})
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, gin.H{"messages": rows, "total": members.Total, "unread_count": members.Unread, "scope": memberScope, "thread_id": uid,
		"conversation_id": members.ID, "has_more_older": members.Older > 0, "has_more_newer": members.Newer > 0,
		"newer_count": members.Newer, "oldest": memberToken(members.Positions[0]), "newest": memberToken(members.Positions[len(rows)-1])})
}

func (h *mailboxSelections) conversationSelection(c *gin.Context, client webmail.Client, session webmail.Session, folders []webmail.Folder, req selectionScope) (selectionGroup, bool) {
	folder, err := decodeSelectionFolder(req.Folder)
	if err != nil || !selectableFolder(folders, folder) {
		authError(c, 400, "INVALID_PARAMS")
		return selectionGroup{}, false
	}
	v, ok := h.conversationView(c, client, session, folder)
	if !ok {
		authError(c, 409, "FOLDER_CONFLICT")
		return selectionGroup{}, false
	}
	s := v.scopes[folder]
	if int64(req.Validity) != s.UidValidity || req.Revision != s.Revision || !v.live(s) {
		authError(c, 409, "FOLDER_CONFLICT")
		return selectionGroup{}, false
	}
	matches, err := v.matches(s, req.Query)
	if err != nil {
		authError(c, 409, "FOLDER_CONFLICT")
		return selectionGroup{}, false
	}
	var uids []uint32
	err = v.read(func(tx pgx.Tx) error {
		var e error
		uids, e = ci.SelectedUIDs(v.ctx, tx, s, req.ConversationIDs, matches, maxSelectionUIDs)
		return e
	})
	if err != nil || !v.unchanged([]ci.Scope{s}) {
		authError(c, 409, "FOLDER_CONFLICT")
		return selectionGroup{}, false
	}
	return selectionGroup{folder, conversationValidity(s), uids}, true
}

func validConversationSelection(req selectionScope) bool {
	if req.Refs != nil || req.Folder == "" || req.Validity == 0 || req.Revision <= 0 || req.Subfolders || req.EmptyTrash || len(req.ConversationIDs) == 0 || len(req.ConversationIDs) > maxSelectionUIDs {
		return false
	}
	ids := slices.Clone(req.ConversationIDs)
	slices.Sort(ids)
	for i, id := range ids {
		if !ci.ValidID(id) || i > 0 && id == ids[i-1] {
			return false
		}
	}
	return true
}
