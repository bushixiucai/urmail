package handlers

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// A preview freezes exact UID sets on the server, not a query to re-run after
// confirmation. Expiry or process replacement requires a new preview.
const (
	maxSelectionUIDs      = 1_000_000
	maxSelectionCacheUIDs = 4_000_000
	maxMailboxSelections  = 32
	maxCachedSelections   = 512
	selectionLifetime     = 15 * time.Minute
)

type selectionRef struct {
	Folder   string `json:"folder_enc"`
	Validity uint32 `json:"uid_validity"`
	UID      uint32 `json:"uid"`
}

type selectionScope struct {
	ConversationIDs []string       `json:"conversation_ids"`
	Validity        uint32         `json:"uid_validity"`
	Revision        int64          `json:"conversation_revision"`
	Folder          string         `json:"folder"`
	Query           string         `json:"q"`
	Subfolders      bool           `json:"include_subfolders"`
	EmptyTrash      bool           `json:"empty_trash"`
	Refs            []selectionRef `json:"refs"`
	Probe           *selectionRef  `json:"probe"`
}

type selectionGroup struct {
	folder   string
	validity uint32
	uids     []uint32
}

type selectionOperation struct {
	Action string `json:"action"`
	To     string `json:"to"`
	Folder string `json:"folder"`
}

type selectionItem struct {
	selectionRef
	Status         string `json:"status"`
	DestinationUID uint32 `json:"destination_uid,omitempty"`
}

type selectionPage struct {
	Token       string          `json:"token"`
	Applied     int             `json:"applied"`
	Failed      int             `json:"failed"`
	Uncertain   int             `json:"uncertain"`
	Remaining   int             `json:"remaining"`
	Code        string          `json:"code,omitempty"`
	Results     []selectionItem `json:"results"`
	Destination string          `json:"destination_enc,omitempty"`
	Validity    uint32          `json:"destination_uid_validity,omitempty"`
}

type selectionSnapshot struct {
	emptyTrash        bool
	owner             webmail.Session
	folder            string
	groups            []selectionGroup
	count, trashCount int
	allocated         int
	expires           time.Time
	busy              bool
	operation         selectionOperation
	previous          string
	replay            selectionPage
}

type mailboxSelections struct {
	*MailboxNativeHandler
	flagsOnly bool
	mu        sync.Mutex
	entries   map[string]*selectionSnapshot
}

// RegisterMailboxSelectionRoutes binds the bounded selection cache to this router.
func RegisterMailboxSelectionRoutes(group *gin.RouterGroup, native *MailboxNativeHandler, flagsOnly bool) {
	h := &mailboxSelections{MailboxNativeHandler: native, flagsOnly: flagsOnly, entries: make(map[string]*selectionSnapshot)}
	group.POST("/selections", h.prepare)
	group.POST("/selections/:token/apply", h.apply)
}

func (h *mailboxSelections) store(snapshot *selectionSnapshot) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	owned, count, uids := 0, 0, 0
	oldestOwned := ""
	for key, cached := range h.entries {
		if !cached.busy && !now.Before(cached.expires) {
			delete(h.entries, key)
			continue
		}
		if key == cached.previous {
			continue
		}
		count++
		uids += cached.allocated
		if cached.owner.MailboxID == snapshot.owner.MailboxID && cached.owner.TenantID == snapshot.owner.TenantID {
			owned++
			if !cached.busy && (oldestOwned == "" || h.entries[oldestOwned].expires.After(cached.expires)) {
				oldestOwned = key
			}
		}
	}
	if owned >= maxMailboxSelections && oldestOwned != "" {
		oldest := h.entries[oldestOwned]
		delete(h.entries, oldest.previous)
		delete(h.entries, oldestOwned)
		count--
		owned--
		uids -= oldest.allocated
	}
	if owned >= maxMailboxSelections || count >= maxCachedSelections || uids+snapshot.count > maxSelectionCacheUIDs {
		return "", false
	}
	token := uuid.NewString()
	snapshot.allocated = snapshot.count
	snapshot.expires = now.Add(selectionLifetime)
	h.entries[token] = snapshot
	return token, true
}

// IMAP reserves every case spelling of INBOX for the same mailbox.
func decodeSelectionFolder(encoded string) (string, error) {
	name, err := webmail.DecodeFolderName(encoded)
	if strings.EqualFold(name, "INBOX") {
		return "INBOX", nil
	}
	return name, err
}

func selectableFolder(folders []webmail.Folder, name string) bool {
	folder, exists := folderInList(folders, name)
	return exists && webmail.ValidManagedFolder(name) && !slices.ContainsFunc(folder.Flags, func(flag string) bool { return strings.EqualFold(flag, `\Noselect`) })
}

func (h *mailboxSelections) prepare(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var req selectionScope
	if !bindMailboxMessage(c, &req) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	conversations := req.ConversationIDs != nil
	if conversations && !validConversationSelection(req) {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	explicit := req.Refs != nil
	if explicit && (len(req.Refs) == 0 || req.Folder != "" || req.Query != "" || req.Subfolders) || !explicit && req.Folder == "" && req.Query == "" {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	if _, err := webmail.BuildSearchCriteria(req.Query); err != nil {
		authError(c, 400, "INVALID_SEARCH_QUERY")
		return
	}
	client, owner, ok := h.dialIMAP(c)
	if !ok {
		return
	}
	defer func() { _ = client.Close() }()
	reader, ok := client.(webmail.SelectionReader)
	if !ok {
		authError(c, 503, "WEBMAIL_DISABLED")
		return
	}
	folders, err := client.ListFolders(c.Request.Context())
	if err != nil {
		authError(c, 502, "IMAP_UNAVAILABLE")
		return
	}
	snapshot := &selectionSnapshot{owner: owner, emptyTrash: req.EmptyTrash}
	trash := webmail.ResolveTrashFolder(folders)
	if req.EmptyTrash {
		target, err := decodeSelectionFolder(req.Folder)
		if err != nil || target != trash || explicit || req.Query != "" || req.Subfolders || h.flagsOnly {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
	}
	switch {
	case conversations:
		group, ok := h.conversationSelection(c, client, owner, folders, req)
		if !ok {
			return
		}
		snapshot.groups = []selectionGroup{group}
	case explicit:
		indices := map[string]int{}
		seen := map[selectionRef]bool{}
		for _, ref := range req.Refs {
			ref.Folder, err = decodeSelectionFolder(ref.Folder)
			if err != nil || !selectableFolder(folders, ref.Folder) || ref.UID == 0 || ref.Validity == 0 || seen[ref] {
				authError(c, 400, "INVALID_PARAMS")
				return
			}
			seen[ref] = true
			i, found := indices[ref.Folder]
			if !found {
				i = len(snapshot.groups)
				indices[ref.Folder] = i
				snapshot.groups = append(snapshot.groups, selectionGroup{folder: ref.Folder, validity: ref.Validity})
			}
			group := &snapshot.groups[i]
			if group.validity != ref.Validity {
				authError(c, 409, "DRAFT_CHANGED")
				return
			}
			group.uids = append(group.uids, ref.UID)
		}
	default:
		var names []string
		if req.Folder != "" {
			snapshot.folder, err = decodeSelectionFolder(req.Folder)
			if err != nil || !selectableFolder(folders, snapshot.folder) {
				authError(c, 400, "INVALID_PARAMS")
				return
			}
			names = []string{snapshot.folder}
		} else {
			names = webmail.SearchableFolders(folders, req.Subfolders)
		}
		matched := 0
		for _, name := range names {
			if !selectableFolder(folders, name) {
				authError(c, 400, "INVALID_PARAMS")
				return
			}
			validity, uids, searchErr := reader.MatchingUIDs(c.Request.Context(), name, req.Query, req.EmptyTrash)
			if errors.Is(searchErr, webmail.ErrInvalidSearchQuery) {
				authError(c, 400, "INVALID_SEARCH_QUERY")
				return
			}
			if searchErr != nil || validity == 0 {
				authError(c, 502, "IMAP_UNAVAILABLE")
				return
			}
			matched += len(uids)
			if matched > maxSelectionUIDs {
				authError(c, 413, "MAILBOX_MESSAGE_TOO_LARGE")
				return
			}
			if len(uids) > 0 {
				snapshot.groups = append(snapshot.groups, selectionGroup{name, validity, uids})
			}
		}
	}
	probeFolder := ""
	if req.Probe != nil {
		probeFolder, _ = decodeSelectionFolder(req.Probe.Folder)
	}
	contains := false
	for _, group := range snapshot.groups {
		snapshot.count += len(group.uids)
		if group.folder == trash {
			snapshot.trashCount += len(group.uids)
		}
		if req.Probe != nil && group.folder == probeFolder && req.Probe.Validity == group.validity && slices.Contains(group.uids, req.Probe.UID) {
			contains = true
		}
	}
	if snapshot.count > maxSelectionUIDs {
		authError(c, 413, "MAILBOX_MESSAGE_TOO_LARGE")
		return
	}
	token, stored := h.store(snapshot)
	if !stored {
		authError(c, 429, "RATE_LIMITED")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"token": token, "count": snapshot.count, "trash_count": snapshot.trashCount, "contains_probe": contains, "conversation_scope": conversations})
}

// take serializes writes to one preview and replays the preceding HTTP result
// after a lost response. The independently generated continuation identifies
// exactly the remaining work, including a failed chunk the user can retry.
func (h *mailboxSelections) take(c *gin.Context, operation selectionOperation) (*selectionSnapshot, bool) {
	owner, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, 401, "MAILBOX_AUTHORIZATION_DENIED")
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	token := c.Param("token")
	s := h.entries[token]
	if s == nil || s.owner.TenantID != owner.TenantID || s.owner.MailboxID != owner.MailboxID || s.owner.TokenHash != owner.TokenHash || !time.Now().Before(s.expires) {
		authError(c, 410, "MAILBOX_SELECTION_EXPIRED")
		return nil, false
	}
	if s.operation.Action != "" && operation != s.operation || s.busy {
		authError(c, 409, "FOLDER_CONFLICT")
		return nil, false
	}
	if token == s.previous {
		c.JSON(200, s.replay)
		return nil, false
	}
	if s.emptyTrash && (operation.Action != "expunge" || operation.Folder != s.folder) || operation.Folder != "" && operation.Folder != s.folder || operation.Action == "expunge" && s.trashCount != s.count || operation.Action == "trash" && s.trashCount != 0 {
		authError(c, 400, "INVALID_PARAMS")
		return nil, false
	}
	s.busy = true
	s.operation = operation
	return s, true
}

func (h *mailboxSelections) apply(c *gin.Context) {
	var op selectionOperation
	if !bindMailboxMessage(c, &op) {
		return
	}
	switch op.Action {
	case "read", "unread", "star", "unstar", "trash", "expunge":
		if op.To != "" {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
	case "move":
		var err error
		op.To, err = decodeSelectionFolder(op.To)
		if err != nil || !webmail.ValidManagedFolder(op.To) {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
	default:
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	// The SQLite slice supports flags and search, but does not yet expose
	// general message transfers or permanent deletion.
	if h.flagsOnly && (op.Action == "move" || op.Action == "trash" || op.Action == "expunge") {
		authError(c, 503, "FEATURE_UNAVAILABLE")
		return
	}
	if op.Folder != "" {
		f, err := decodeSelectionFolder(op.Folder)
		if err != nil {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		op.Folder = f
	}
	snapshot, ok := h.take(c, op)
	if !ok {
		return
	}
	defer func() { h.mu.Lock(); snapshot.busy = false; h.mu.Unlock() }()
	page := selectionPage{Results: []selectionItem{}}
	folderAction := op.Folder != "" && (op.Action == "read" || op.Action == "expunge")
	var retry []uint32
	if len(snapshot.groups) > 0 {
		group := snapshot.groups[0]
		if folderAction {
			group.uids = webmail.FolderSelectionBatch(group.uids)
		} else {
			group.uids = group.uids[:min(len(group.uids), webmail.MaxPageSize)]
		}
		client, owner, ready := h.dialIMAP(c)
		if !ready {
			return
		}
		defer func() { _ = client.Close() }()
		if !h.applyGroup(c, client, owner, group, op, &page) {
			return
		}
		for _, item := range page.Results {
			switch item.Status {
			case "success":
				page.Applied++
			case "failed":
				page.Failed++
				retry = append(retry, item.UID)
			default:
				page.Uncertain++
			}
			if !folderAction {
				h.RenderCache.InvalidateMessage(owner.MailboxID, group.folder, item.UID, group.validity)
			}
		}
		if folderAction {
			h.RenderCache.InvalidateMailbox(owner.MailboxID)
		}
	}
	h.mu.Lock()
	if len(snapshot.groups) > 0 {
		group := &snapshot.groups[0]
		n := len(page.Results)
		group.uids = group.uids[n:]
		rejected := selectionGroup{folder: group.folder, validity: group.validity, uids: retry}
		if len(group.uids) == 0 {
			snapshot.groups = snapshot.groups[1:]
		}
		if len(retry) > 0 {
			snapshot.groups = append(snapshot.groups, rejected)
		}
		snapshot.count -= n - len(retry)
		if snapshot.count == 0 {
			snapshot.allocated = 0
			snapshot.groups = nil
		}
		if op.Action == "expunge" {
			snapshot.trashCount = snapshot.count
		}
	}
	page.Remaining = snapshot.count
	if folderAction {
		page.Results = []selectionItem{}
	}
	// Never resend uncertain IMAP writes; only untouched or certainly failed
	// source UIDs are included in a continuation.
	delete(h.entries, snapshot.previous)
	snapshot.previous = c.Param("token")
	snapshot.expires = time.Now().Add(selectionLifetime)
	page.Token = uuid.NewString()
	h.entries[page.Token] = snapshot
	snapshot.replay = page
	h.mu.Unlock()
	c.Header("Cache-Control", "no-store")
	c.JSON(200, page)
}

// applyGroup always addresses a single validated UIDVALIDITY and at most one
// page of immutable UIDs. Never retry an unacknowledged mutation implicitly.
func (h *mailboxSelections) applyGroup(c *gin.Context, client webmail.Client, owner webmail.Session, group selectionGroup, op selectionOperation, page *selectionPage) bool {
	ctx := c.Request.Context()
	reader, ok := client.(webmail.SelectionReader)
	if !ok {
		authError(c, 503, "WEBMAIL_DISABLED")
		return false
	}
	if !mailboxExpectedValidity(c, client, group.folder, group.validity, true) {
		return false
	}
	folders, err := client.ListFolders(ctx)
	if err != nil {
		authError(c, 502, "IMAP_UNAVAILABLE")
		return false
	}
	if !selectableFolder(folders, group.folder) {
		authError(c, 409, "FOLDER_CONFLICT")
		return false
	}
	trash := webmail.ResolveTrashFolder(folders)
	destination := op.To
	if op.Action == "expunge" && group.folder != trash || op.Action == "trash" && group.folder == trash {
		authError(c, 409, "FOLDER_CONFLICT")
		return false
	}
	if op.Action == "move" && !selectableFolder(folders, destination) {
		authError(c, 400, "INVALID_PARAMS")
		return false
	}
	manager, canTransfer := client.(webmail.FolderManager)
	if op.Action == "trash" || op.Action == "move" {
		if !canTransfer {
			authError(c, 503, "WEBMAIL_DISABLED")
			return false
		}
		if op.Action == "trash" {
			destination = trash
			if destination == "" {
				destination = webmail.TrashFolderName
				if err = manager.CreateFolder(ctx, destination); err != nil {
					authError(c, 502, "IMAP_UNAVAILABLE")
					return false
				}
			}
		}
	}
	existing, err := reader.ExistingUIDs(ctx, group.folder, group.uids)
	if err != nil {
		authError(c, 502, "IMAP_UNAVAILABLE")
		return false
	}
	present := make(map[uint32]bool, len(existing))
	for _, uid := range existing {
		present[uid] = true
	}
	targets := make([]uint32, 0, len(group.uids))
	result := make(map[uint32]webmail.TransferItem, len(group.uids))
	for _, uid := range group.uids {
		if present[uid] {
			targets = append(targets, uid)
		} else {
			result[uid] = webmail.TransferItem{Status: "failed", Code: "MESSAGE_NOT_FOUND"}
		}
	}
	if len(targets) > 0 {
		switch op.Action {
		case "move", "trash", "expunge":
			if destination == group.folder {
				// Moving to the current folder already satisfies this item.
				for _, uid := range targets {
					result[uid] = webmail.TransferItem{Status: "success"}
				}
				break
			}
			release, guarded := h.guardDraftMutation(c, client, owner, group.folder, group.validity, targets, op.Action != "move", folders)
			if !guarded {
				return false
			}
			defer release()
			if op.Action == "expunge" {
				err = client.DeleteMessages(ctx, group.folder, targets, true)
				if err == nil && h.Pool != nil && h.Pool.Pool != nil {
					svc := aitask.New(h.Pool, nil, nil)
					aiOwner := aitask.Owner{TenantID: owner.TenantID, MailboxID: owner.MailboxID}
					for _, uid := range targets {
						if purgeErr := svc.PurgeMessage(ctx, aiOwner, aitask.NativeMessage(group.folder, uid, group.validity)); purgeErr != nil {
							authError(c, http.StatusServiceUnavailable, "AI_CLEANUP_PENDING")
							return false
						}
					}
				}
			} else {
				var receipt webmail.TransferResult
				receipt, err = manager.TransferMessages(ctx, group.folder, targets, destination, true)
				page.Destination = webmail.EncodeFolderName(destination)
				page.Validity = receipt.UIDValidity
				for _, item := range receipt.Results {
					result[item.UID] = item
				}
				// Only acknowledged mappings prove delivery; an OK without COPYUID
				// leaves the destination of a vanished source uncertain.
				for _, uid := range targets {
					if _, found := result[uid]; !found {
						result[uid] = webmail.TransferItem{Status: "unknown", Code: "TRANSFER_UNCERTAIN"}
					}
				}
			}
		case "read", "unread", "star", "unstar":
			flag := `\Seen`
			if op.Action == "star" || op.Action == "unstar" {
				flag = `\Flagged`
			}
			var add, remove []string
			if op.Action == "read" || op.Action == "star" {
				add = []string{flag}
			} else {
				remove = []string{flag}
			}
			preSync := h.prepareFlagDeltaSync(c, client, owner, group.folder)
			err = client.SetFlags(ctx, group.folder, targets, add, remove)
			if err == nil && preSync != nil {
				preSync.commit(ctx, h.Pool, owner, targets)
			}
		}
	}
	for _, uid := range group.uids {
		item, found := result[uid]
		if !found {
			item.Status = "success"
			if err != nil {
				item.Status = "unknown"
				item.Code = "TRANSFER_UNCERTAIN"
			}
		}
		if page.Code == "" && item.Code != "" {
			page.Code = item.Code
		}
		page.Results = append(page.Results, selectionItem{selectionRef: selectionRef{webmail.EncodeFolderName(group.folder), group.validity, uid}, Status: item.Status, DestinationUID: item.DestinationUID})
	}
	return true
}
