package handlers

import (
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/batchgate"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// MailboxContactsHandler serves contacts for the authenticated mailbox only.
type MailboxContactsHandler struct {
	Pool           *db.Pool
	Service        appcollab.Service
	GroupStore     appcollab.GroupMemberStore
	Groups         contactGroupStore
	EventPublisher WorkspaceEventPublisher
}

type contactGroupStore interface {
	PlatformInsertContactGroup(context.Context, store.PlatformInsertContactGroupParams) (store.MailboxContactGroups, error)
	PlatformDeleteContactGroup(context.Context, store.PlatformDeleteContactGroupParams) (bool, error)
	PlatformListContactGroups(context.Context, store.PlatformListContactGroupsParams) ([]store.MailboxContactGroups, error)
}

type contactPageLister interface {
	PlatformListContactsPage(context.Context, store.PlatformListContactsPageParams) ([]store.MailboxContacts, error)
}

type contactOrderedLister interface {
	PlatformListContactsOrdered(context.Context, store.PlatformListContactsOrderedParams) ([]store.MailboxContacts, error)
}

type contactRichSearcher interface {
	PlatformSearchContactsRich(context.Context, store.PlatformSearchContactsRichParams) ([]store.MailboxContacts, error)
}

type contactMembershipLister interface {
	PlatformListContactMemberships(context.Context, store.PlatformListContactMembershipsParams) ([]store.PlatformListContactMembershipsRow, error)
}

type contactGroupQuerier interface {
	PlatformGetContactGroup(context.Context, store.PlatformGetContactGroupParams) (store.MailboxContactGroups, error)
	PlatformListContactGroupMembers(context.Context, store.PlatformListContactGroupMembersParams) ([]store.MailboxContacts, error)
}

type contactGroupMemberRemover interface {
	PlatformRemoveContactGroupMember(context.Context, store.PlatformRemoveContactGroupMemberParams) (int64, error)
}

type contactGroupRenamer interface {
	PlatformRenameContactGroup(context.Context, store.PlatformRenameContactGroupParams) (store.MailboxContactGroups, error)
}

type recentRecipientStore interface {
	PlatformListRecentRecipients(context.Context, store.PlatformListRecentRecipientsParams) ([]store.MailboxRecentRecipients, error)
	PlatformDeleteRecentRecipient(context.Context, store.PlatformDeleteRecentRecipientParams) (int64, error)
}

type contactRequest struct {
	AddressbookID int64            `json:"addressbook_id"`
	Version       int64            `json:"version"`
	DisplayName   string           `json:"display_name"`
	GivenName     string           `json:"given_name"`
	FamilyName    string           `json:"family_name"`
	Emails        []collab.Email   `json:"emails"`
	Phones        []collab.Phone   `json:"phones"`
	Note          string           `json:"note"`
	Organization  string           `json:"organization"`
	Department    string           `json:"department"`
	JobTitle      string           `json:"job_title"`
	Addresses     []collab.Address `json:"addresses"`
	Birthday      string           `json:"birthday"`
	Photo         string           `json:"photo"`
	VcardExtra    map[string]any   `json:"vcard_extra"`
	GroupIDs      *[]int64         `json:"group_ids"`
}

type contactOverridesRequest struct {
	DisplayName  *string           `json:"display_name"`
	GivenName    *string           `json:"given_name"`
	FamilyName   *string           `json:"family_name"`
	Emails       *[]collab.Email   `json:"emails"`
	Phones       *[]collab.Phone   `json:"phones"`
	Note         *string           `json:"note"`
	Organization *string           `json:"organization"`
	Department   *string           `json:"department"`
	JobTitle     *string           `json:"job_title"`
	Addresses    *[]collab.Address `json:"addresses"`
	Birthday     *string           `json:"birthday"`
	Photo        *string           `json:"photo"`
	VcardExtra   *map[string]any   `json:"vcard_extra"`
}

type contactGroupView struct {
	ID            int64  `json:"id"`
	AddressbookID int64  `json:"addressbook_id"`
	Name          string `json:"name"`
	Count         int    `json:"count"`
}

type recentRecipientView struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	UseCount    int32  `json:"use_count"`
	LastUsedAt  string `json:"last_used_at"`
	CreatedAt   string `json:"created_at"`
}

type duplicateGroupView struct {
	Reason   collab.DuplicateReason `json:"reason"`
	Key      string                 `json:"key"`
	Contacts []mailboxContactView   `json:"contacts"`
}

type contactDeps struct {
	svc    appcollab.Service
	gs     appcollab.GroupMemberStore
	groups contactGroupStore
	tx     pgx.Tx
}

type contactHTTPError struct {
	status int
	code   string
}

func (e *contactHTTPError) Error() string { return e.code }

func (h MailboxContactsHandler) defaultDeps() contactDeps {
	return contactDeps{svc: h.Service, gs: h.GroupStore, groups: h.Groups}
}

func (h MailboxContactsHandler) withTx(ctx context.Context, p appcollab.Principal, fn func(context.Context, contactDeps) error) error {
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if h.Pool == nil {
		return fn(pctx, h.defaultDeps())
	}
	tx, err := h.Pool.MailboxTx(pctx, p.TenantID, p.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(pctx) }()
	q := db.Queries(tx)
	deps := contactDeps{svc: appcollab.Service{Q: q}, gs: q, groups: q, tx: tx}
	if err := fn(pctx, deps); err != nil {
		return err
	}
	return tx.Commit(pctx)
}

// batchConfirmed 报告请求是否已带批量闸确认（UI 对话框确认后附上）。
func batchConfirmed(c *gin.Context) bool {
	v := strings.TrimSpace(c.GetHeader("X-UrMail-Batch-Confirm"))
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

func writeBatchGateError(c *gin.Context, err error, linkName string) {
	code := batchgate.APICode(err)
	switch code {
	case synctypes.CodeSyncConfirmRequired:
		errBody := gin.H{"code": code, "message": "error." + code}
		if linkName != "" {
			errBody["params"] = gin.H{"source": linkName}
		}
		c.JSON(http.StatusPreconditionRequired, gin.H{"error": errBody})
	case synctypes.CodeSyncBatchTooLarge:
		authError(c, http.StatusUnprocessableEntity, code)
	default:
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
	}
}

func handleContactTxError(c *gin.Context, err error) {
	var httpErr *contactHTTPError
	if errors.As(err, &httpErr) {
		authError(c, httpErr.status, httpErr.code)
		return
	}
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
}

func (h MailboxContactsHandler) principal(c *gin.Context) (appcollab.Principal, bool) {
	bindPlatformScope(c)
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return appcollab.Principal{}, false
	}
	return appcollab.Principal{TenantID: session.TenantID, MailboxID: session.MailboxID}, true
}

func (d contactDeps) membershipLister() (contactMembershipLister, bool) {
	if l, ok := d.svc.Q.(contactMembershipLister); ok && l != nil {
		return l, true
	}
	if l, ok := d.groups.(contactMembershipLister); ok && l != nil {
		return l, true
	}
	return nil, false
}

func (d contactDeps) groupQuerier() (contactGroupQuerier, bool) {
	if gq, ok := d.svc.Q.(contactGroupQuerier); ok && gq != nil {
		return gq, true
	}
	if gq, ok := d.groups.(contactGroupQuerier); ok && gq != nil {
		return gq, true
	}
	return nil, false
}

func (d contactDeps) groupMemberAdder() (appcollab.GroupMemberStore, bool) {
	if d.gs != nil {
		return d.gs, true
	}
	if gs, ok := d.svc.Q.(appcollab.GroupMemberStore); ok && gs != nil {
		return gs, true
	}
	return nil, false
}

func (d contactDeps) groupMemberRemover() (contactGroupMemberRemover, bool) {
	if rm, ok := d.svc.Q.(contactGroupMemberRemover); ok && rm != nil {
		return rm, true
	}
	if rm, ok := d.groups.(contactGroupMemberRemover); ok && rm != nil {
		return rm, true
	}
	return nil, false
}

func (d contactDeps) loadMemberships(ctx context.Context, p appcollab.Principal) (byContact map[int64][]int64, byGroup map[int64]int, err error) {
	byContact = map[int64][]int64{}
	byGroup = map[int64]int{}
	lister, ok := d.membershipLister()
	if !ok {
		return byContact, byGroup, nil
	}
	rows, err := lister.PlatformListContactMemberships(ctx, store.PlatformListContactMembershipsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		return nil, nil, err
	}
	for _, m := range rows {
		byContact[m.ContactID] = append(byContact[m.ContactID], m.GroupID)
		byGroup[m.GroupID]++
	}
	for cid, gids := range byContact {
		sort.Slice(gids, func(i, j int) bool { return gids[i] < gids[j] })
		byContact[cid] = gids
	}
	return byContact, byGroup, nil
}

func (d contactDeps) listAllContacts(ctx context.Context, p appcollab.Principal, limit int32) ([]store.MailboxContacts, error) {
	if ol, ok := d.svc.Q.(contactOrderedLister); ok && ol != nil {
		return ol.PlatformListContactsOrdered(ctx, store.PlatformListContactsOrderedParams{TenantID: p.TenantID, MailboxID: p.MailboxID, PageLimit: limit})
	}
	return d.svc.Q.PlatformListContacts(ctx, store.PlatformListContactsParams{TenantID: p.TenantID, MailboxID: p.MailboxID, PageLimit: limit})
}

func (d contactDeps) validateGroupOwnership(ctx context.Context, p appcollab.Principal, groupID int64) (store.MailboxContactGroups, int, string) {
	if gq, ok := d.groupQuerier(); ok {
		group, err := gq.PlatformGetContactGroup(ctx, store.PlatformGetContactGroupParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: groupID})
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return store.MailboxContactGroups{}, http.StatusNotFound, "CONTACT_GROUP_NOT_FOUND"
		}
		if err != nil {
			return store.MailboxContactGroups{}, http.StatusBadGateway, "CONTACTS_UNAVAILABLE"
		}
		return group, 0, ""
	}
	if d.groups != nil {
		groups, err := d.groups.PlatformListContactGroups(ctx, store.PlatformListContactGroupsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
		if err != nil {
			return store.MailboxContactGroups{}, http.StatusBadGateway, "CONTACTS_UNAVAILABLE"
		}
		for _, g := range groups {
			if g.ID == groupID {
				return g, 0, ""
			}
		}
		return store.MailboxContactGroups{}, http.StatusNotFound, "CONTACT_GROUP_NOT_FOUND"
	}
	return store.MailboxContactGroups{}, http.StatusBadGateway, "CONTACTS_UNAVAILABLE"
}

func dedupePositiveIDs(ids []int64) ([]int64, bool) {
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, false
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, true
}

func contactMatchesQuery(row store.MailboxContacts, qLower string) bool {
	if strings.Contains(strings.ToLower(row.DisplayName), qLower) ||
		strings.Contains(strings.ToLower(row.GivenName), qLower) ||
		strings.Contains(strings.ToLower(row.FamilyName), qLower) ||
		strings.Contains(strings.ToLower(row.Organization), qLower) ||
		strings.Contains(strings.ToLower(row.Department), qLower) ||
		strings.Contains(strings.ToLower(row.JobTitle), qLower) {
		return true
	}
	c := appcollab.ContactFromRow(row)
	for _, e := range c.Emails {
		if strings.Contains(strings.ToLower(e.Address), qLower) {
			return true
		}
	}
	for _, ph := range c.Phones {
		if strings.Contains(strings.ToLower(ph.Number), qLower) {
			return true
		}
	}
	return false
}

// ListContacts returns the mailbox address book page, or filtered search/group results.
func (h MailboxContactsHandler) ListContacts(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var groupID int64
	if rawGroup := strings.TrimSpace(c.Query("group_id")); rawGroup != "" {
		parsed, err := strconv.ParseInt(rawGroup, 10, 64)
		if err != nil || parsed < 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		groupID = parsed
	}

	ctx := c.Request.Context()
	deps := h.defaultDeps()
	if groupID > 0 {
		if _, status, code := deps.validateGroupOwnership(ctx, p, groupID); status != 0 {
			authError(c, status, code)
			return
		}
	}

	memberships, _, err := deps.loadMemberships(ctx, p)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}

	if query != "" || groupID > 0 {
		var rows []store.MailboxContacts
		switch {
		case groupID > 0:
			gq, ok := deps.groupQuerier()
			if !ok {
				authError(c, http.StatusServiceUnavailable, "CONTACTS_UNAVAILABLE")
				return
			}
			rows, err = gq.PlatformListContactGroupMembers(ctx, store.PlatformListContactGroupMembersParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: groupID})
			if err == nil && query != "" {
				qLower := strings.ToLower(query)
				filtered := make([]store.MailboxContacts, 0, len(rows))
				for _, r := range rows {
					if contactMatchesQuery(r, qLower) {
						filtered = append(filtered, r)
					}
				}
				rows = filtered
			}
		default:
			rows, err = deps.searchContacts(ctx, p, query, 200)
		}
		if err != nil {
			authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
			return
		}
		c.JSON(http.StatusOK, gin.H{"contacts": contactViewsWithGroups(rows, memberships), "next_cursor": int64(0)})
		return
	}

	cursor, err := strconv.ParseInt(c.DefaultQuery("cursor", "0"), 10, 64)
	limit, e := strconv.ParseInt(c.DefaultQuery("limit", "100"), 10, 32)
	if err != nil || e != nil || cursor < 0 || limit < 1 || limit > 200 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if pl, ok := deps.svc.Q.(contactPageLister); ok {
		rows, err := pl.PlatformListContactsPage(ctx, store.PlatformListContactsPageParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cursor, Limit: int32(limit + 1)})
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "CONTACTS_UNAVAILABLE")
			return
		}
		next := int64(0)
		if int64(len(rows)) > limit {
			rows = rows[:limit]
			next = rows[len(rows)-1].ID
		}
		c.JSON(http.StatusOK, gin.H{"contacts": contactViewsWithGroups(rows, memberships), "next_cursor": next})
		return
	}
	rows, err := deps.svc.Q.PlatformListContacts(ctx, store.PlatformListContactsParams{TenantID: p.TenantID, MailboxID: p.MailboxID, PageLimit: int32(limit)})
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusOK, gin.H{"contacts": contactViewsWithGroups(rows, memberships), "next_cursor": int64(0)})
}

func (d contactDeps) searchContacts(ctx context.Context, p appcollab.Principal, query string, limit int32) ([]store.MailboxContacts, error) {
	if rs, ok := d.svc.Q.(contactRichSearcher); ok && rs != nil {
		return rs.PlatformSearchContactsRich(ctx, store.PlatformSearchContactsRichParams{
			TenantID:  p.TenantID,
			MailboxID: p.MailboxID,
			Query:     query,
			PageLimit: limit,
		})
	}
	return d.svc.Q.PlatformSearchContacts(ctx, store.PlatformSearchContactsParams{
		TenantID:  p.TenantID,
		MailboxID: p.MailboxID,
		Query:     query,
	})
}

// CreateContact stores one normalized contact.
func (h MailboxContactsHandler) CreateContact(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req contactRequest
	if !bindMailboxMessage(c, &req) {
		return
	}

	var desiredGroups []int64
	if req.GroupIDs != nil {
		deduped, valid := dedupePositiveIDs(*req.GroupIDs)
		if !valid || len(deduped) > 100 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		desiredGroups = deduped
	}

	var view mailboxContactView
	createWithDeps := func(ctx context.Context, deps contactDeps) error {
		book, err := deps.svc.EnsureAddressbook(ctx, p, "Contacts")
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}
		if len(desiredGroups) > 0 {
			for _, gid := range desiredGroups {
				group, status, code := deps.validateGroupOwnership(ctx, p, gid)
				if status != 0 {
					return &contactHTTPError{status: status, code: code}
				}
				if group.AddressbookID != book.ID {
					return &contactHTTPError{status: http.StatusBadRequest, code: "CONTACT_GROUP_SCOPE"}
				}
			}
			if _, ok := deps.groupMemberAdder(); !ok {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
		}
		row, err := deps.svc.CreateContact(ctx, p, book.ID, contactFrom(req))
		if appcollab.IsReadOnlySource(err) {
			return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
		}
		if errors.Is(err, collab.ErrInvalidContact) {
			return &contactHTTPError{status: http.StatusBadRequest, code: "INVALID_PARAMS"}
		}
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}
		if len(desiredGroups) > 0 {
			if err := deps.syncContactGroups(ctx, p, row.ID, desiredGroups); err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
		}
		sortedGroups := append([]int64(nil), desiredGroups...)
		sort.Slice(sortedGroups, func(i, j int) bool { return sortedGroups[i] < sortedGroups[j] })
		view = contactViewWithGroups(store.MailboxContacts(row), sortedGroups)
		return nil
	}

	var err error
	if req.GroupIDs != nil {
		err = h.withTx(c.Request.Context(), p, createWithDeps)
	} else {
		err = createWithDeps(c.Request.Context(), h.defaultDeps())
	}
	if err != nil {
		handleContactTxError(c, err)
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, p.TenantID, "contact.updated.v1", map[string]any{
		"tenant_id":    p.TenantID,
		"mailbox_id":   p.MailboxID,
		"contact_id":   view.ID,
		"display_name": view.DisplayName,
		"action":       "created",
	})
	c.JSON(http.StatusCreated, view)
}

// UpdateContact requires the version the user last read.
func (h MailboxContactsHandler) UpdateContact(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req contactRequest
	if !bindMailboxMessage(c, &req) || req.Version <= 0 {
		if !c.IsAborted() {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		}
		return
	}

	var desiredGroups []int64
	if req.GroupIDs != nil {
		deduped, valid := dedupePositiveIDs(*req.GroupIDs)
		if !valid || len(deduped) > 100 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		desiredGroups = deduped
	}

	var view mailboxContactView
	updateWithDeps := func(ctx context.Context, deps contactDeps) error {
		if req.GroupIDs != nil {
			existing, err := deps.svc.Q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
			if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
				return &contactHTTPError{status: http.StatusConflict, code: "CONTACT_CONFLICT"}
			}
			if err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			for _, gid := range desiredGroups {
				group, status, code := deps.validateGroupOwnership(ctx, p, gid)
				if status != 0 {
					return &contactHTTPError{status: status, code: code}
				}
				if group.AddressbookID != existing.AddressbookID {
					return &contactHTTPError{status: http.StatusBadRequest, code: "CONTACT_GROUP_SCOPE"}
				}
			}
		}

		row, err := deps.svc.UpdateContact(ctx, p, id, req.Version, contactFrom(req))
		if appcollab.IsReadOnlySource(err) {
			return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
		}
		if errors.Is(err, collab.ErrInvalidContact) {
			return &contactHTTPError{status: http.StatusBadRequest, code: "INVALID_PARAMS"}
		}
		if errors.Is(err, appcollab.ErrConflict) || errors.Is(err, pgx.ErrNoRows) {
			return &contactHTTPError{status: http.StatusConflict, code: "CONTACT_CONFLICT"}
		}
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}

		var groupIDs []int64
		if req.GroupIDs != nil {
			if err := deps.syncContactGroups(ctx, p, row.ID, desiredGroups); err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			groupIDs = append([]int64(nil), desiredGroups...)
			sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })
		} else {
			memberships, _, err := deps.loadMemberships(ctx, p)
			if err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			groupIDs = memberships[row.ID]
		}
		view = contactViewWithGroups(store.MailboxContacts(row), groupIDs)
		return nil
	}

	if req.GroupIDs != nil {
		err = h.withTx(c.Request.Context(), p, updateWithDeps)
	} else {
		err = updateWithDeps(c.Request.Context(), h.defaultDeps())
	}
	if err != nil {
		handleContactTxError(c, err)
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, p.TenantID, "contact.updated.v1", map[string]any{
		"tenant_id":    p.TenantID,
		"mailbox_id":   p.MailboxID,
		"contact_id":   view.ID,
		"display_name": view.DisplayName,
		"action":       "updated",
	})
	c.JSON(http.StatusOK, view)
}

func (d contactDeps) syncContactGroups(ctx context.Context, p appcollab.Principal, contactID int64, desiredGroups []int64) error {
	memberships, _, err := d.loadMemberships(ctx, p)
	if err != nil {
		return err
	}
	current := map[int64]struct{}{}
	for _, gid := range memberships[contactID] {
		current[gid] = struct{}{}
	}
	desired := map[int64]struct{}{}
	for _, gid := range desiredGroups {
		desired[gid] = struct{}{}
	}
	for gid := range current {
		if _, keep := desired[gid]; keep {
			continue
		}
		rm, ok := d.groupMemberRemover()
		if !ok {
			return errors.New("group member remover unavailable")
		}
		if _, err := rm.PlatformRemoveContactGroupMember(ctx, store.PlatformRemoveContactGroupMemberParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID, GroupID: gid, ContactID: contactID,
		}); err != nil {
			return err
		}
	}
	for _, gid := range desiredGroups {
		if _, exists := current[gid]; exists {
			continue
		}
		adder, ok := d.groupMemberAdder()
		if !ok {
			return errors.New("group member store unavailable")
		}
		if err := appcollab.AddGroupMember(ctx, adder, p, gid, contactID); err != nil {
			return err
		}
	}
	return nil
}

func (d contactDeps) cleanupDeletedContactMemberships(ctx context.Context, p appcollab.Principal, contactID int64) {
	rm, ok := d.groupMemberRemover()
	if !ok {
		return
	}
	memberships, _, err := d.loadMemberships(ctx, p)
	if err != nil {
		return
	}
	for _, gid := range memberships[contactID] {
		_, _ = rm.PlatformRemoveContactGroupMember(ctx, store.PlatformRemoveContactGroupMemberParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID, GroupID: gid, ContactID: contactID,
		})
	}
}

// DeleteContact tombstones one contact at the expected version.
func (h MailboxContactsHandler) DeleteContact(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	version, verr := strconv.ParseInt(c.Query("version"), 10, 64)
	if err != nil || verr != nil || id <= 0 || version <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	deps := h.defaultDeps()
	if _, err = deps.svc.Q.PlatformDeleteContact(c.Request.Context(), store.PlatformDeleteContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id, Version: version}); err != nil {
		if appcollab.IsReadOnlySource(err) {
			authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusConflict, "CONTACT_CONFLICT")
			return
		}
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	deps.cleanupDeletedContactMemberships(c.Request.Context(), p, id)
	out := gin.H{"deleted": true}
	// 被可写链路覆盖的联系人：返回撤销入口（outbox_id / undo_until，与日程删除同形）。
	if u, uerr := sched.LookupDeleteUndo(c.Request.Context(), h.Pool, "contacts", p.TenantID, p.MailboxID, id); uerr == nil && u != nil {
		out["outbox_id"] = u.OutboxID
		if u.UndoUntil != nil {
			out["undo_until"] = u.UndoUntil
		}
	}
	c.JSON(http.StatusOK, out)
}

// ExportContact returns one contact as vCard.
func (h MailboxContactsHandler) ExportContact(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	row, err := h.Service.Q.PlatformGetContact(c.Request.Context(), store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "CONTACT_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	body, err := collab.VCard(appcollab.ContactFromRow(row))
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.Data(http.StatusOK, "text/vcard; charset=utf-8", []byte(body))
}

// ExportContactsVCF streams every contact in the mailbox address book as one
// vCard (3.0) document, ready for import into standard clients.
// GET /mailbox/contacts/export.vcf
func (h MailboxContactsHandler) ExportContactsVCF(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	rows, err := h.defaultDeps().listAllContacts(c.Request.Context(), p, 1001)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	if len(rows) > 1000 {
		authError(c, http.StatusRequestEntityTooLarge, "DATA_EXPORT_TOO_LARGE")
		return
	}
	var b strings.Builder
	for _, row := range rows {
		card, err := collab.VCard(appcollab.ContactFromRow(row))
		if err != nil {
			authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
			return
		}
		b.WriteString(card)
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "contacts.vcf"}))
	c.Data(http.StatusOK, "text/vcard; charset=utf-8", []byte(b.String()))
}

// ExportContactsCSV streams every active contact in the mailbox address book as CSV.
// GET /mailbox/contacts/export.csv
func (h MailboxContactsHandler) ExportContactsCSV(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	rows, err := h.defaultDeps().listAllContacts(c.Request.Context(), p, 1001)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	if len(rows) > 1000 {
		authError(c, http.StatusRequestEntityTooLarge, "DATA_EXPORT_TOO_LARGE")
		return
	}
	contacts := make([]collab.Contact, 0, len(rows))
	for _, row := range rows {
		contacts = append(contacts, appcollab.ContactFromRow(row))
	}
	body, err := collab.FormatContactsCSV(contacts)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "contacts.csv"}))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(body))
}

// ImportContact stores one uploaded vCard into the mailbox address book.
func (h MailboxContactsHandler) ImportContact(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 || len(raw) > 200000 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	contact, err := collab.ParseVCard(string(raw))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	book, err := h.Service.EnsureAddressbook(c.Request.Context(), p, "Contacts")
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	row, err := h.Service.CreateContact(c.Request.Context(), p, book.ID, contact)
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusCreated, contactView(store.MailboxContacts(row)))
}

func contactFrom(req contactRequest) collab.Contact {
	return collab.Contact{
		DisplayName:  req.DisplayName,
		GivenName:    req.GivenName,
		FamilyName:   req.FamilyName,
		Emails:       req.Emails,
		Phones:       req.Phones,
		Note:         req.Note,
		Organization: req.Organization,
		Department:   req.Department,
		JobTitle:     req.JobTitle,
		Addresses:    req.Addresses,
		Birthday:     req.Birthday,
		Photo:        req.Photo,
		VcardExtra:   req.VcardExtra,
	}
}

// ImportContactsCSV parses an uploaded CSV of contacts and stores the rows it
// describes for the authenticated mailbox.
func (h MailboxContactsHandler) ImportContactsCSV(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 || len(raw) > 1000000 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	contacts, err := collab.ParseContactsCSV(string(raw))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	book, err := h.Service.EnsureAddressbook(c.Request.Context(), p, "Contacts")
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	// 批量闸（§9.2 / §16）：目标集合被可写链路覆盖时，导入前一次确认；放大超过阈值则同事务转 USER_REVIEW。
	dec, gerr := batchgate.Evaluate(c.Request.Context(), h.Pool, p.TenantID, p.MailboxID, book.ID, len(contacts), batchConfirmed(c))
	if gerr != nil {
		writeBatchGateError(c, gerr, dec.LinkName)
		return
	}
	started := time.Now().UTC()
	held := false
	err = h.withTx(c.Request.Context(), p, func(ctx context.Context, deps contactDeps) error {
		var created []int64
		for _, contact := range contacts {
			row, cerr := deps.svc.CreateContact(ctx, p, book.ID, contact)
			if cerr != nil {
				if appcollab.IsReadOnlySource(cerr) {
					return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
				}
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			created = append(created, row.ID)
		}
		if dec.HoldAfter && dec.LinkID > 0 && deps.tx != nil {
			n1, herr := batchgate.HoldUpsertsTx(ctx, deps.tx, dec.LinkID, created)
			if herr != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			n2, herr := batchgate.HoldAllPendingTx(ctx, deps.tx, dec.LinkID, started.Add(-time.Second))
			if herr != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			held = n1 > 0 || n2 > 0
		}
		return nil
	})
	if err != nil {
		handleContactTxError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"imported": len(contacts), "held_for_review": held || dec.HoldAfter})
}

type groupMemberRequest struct {
	GroupAddressbookID   int64 `json:"group_addressbook_id"`
	ContactAddressbookID int64 `json:"contact_addressbook_id"`
	GroupID              int64 `json:"group_id"`
	ContactID            int64 `json:"contact_id"`
}

// AddGroupMember adds one contact to a contact group after validating that
// both records belong to the caller's addressbook scope.
func (h MailboxContactsHandler) AddGroupMember(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req groupMemberRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	if _, err := collab.Member(req.GroupAddressbookID, req.ContactAddressbookID, req.GroupID, req.ContactID); err != nil {
		authError(c, http.StatusBadRequest, "CONTACT_GROUP_SCOPE")
		return
	}
	err := appcollab.AddGroupMember(c.Request.Context(), h.GroupStore, appcollab.Principal{TenantID: p.TenantID, MailboxID: p.MailboxID}, req.GroupID, req.ContactID)
	if errors.Is(err, collab.ErrGroupScope) {
		authError(c, http.StatusBadRequest, "CONTACT_GROUP_SCOPE")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.Status(http.StatusCreated)
}

type contactGroupRequest struct {
	AddressbookID int64  `json:"addressbook_id"`
	Name          string `json:"name"`
}

// ListGroups returns the contact groups owned by the authenticated mailbox with member counts.
func (h MailboxContactsHandler) ListGroups(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	if h.Groups == nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	ctx := c.Request.Context()
	rows, err := h.Groups.PlatformListContactGroups(ctx, store.PlatformListContactGroupsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	_, counts, err := h.defaultDeps().loadMemberships(ctx, p)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	groups := make([]contactGroupView, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, contactGroupView{
			ID:            row.ID,
			AddressbookID: row.AddressbookID,
			Name:          row.Name,
			Count:         counts[row.ID],
		})
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// CreateGroup creates a new contact group for the authenticated mailbox.
func (h MailboxContactsHandler) CreateGroup(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req contactGroupRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if h.Groups == nil || req.AddressbookID < 0 || name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if req.AddressbookID == 0 {
		book, err := h.Service.EnsureAddressbook(c.Request.Context(), p, "Contacts")
		if err != nil {
			authError(c, 503, "CONTACTS_UNAVAILABLE")
			return
		}
		req.AddressbookID = book.ID
	}
	row, err := h.Groups.PlatformInsertContactGroup(c.Request.Context(), store.PlatformInsertContactGroupParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: req.AddressbookID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "CONTACT_GROUP_NOT_FOUND")
		return
	}
	if appcollab.IsConflict(err) {
		authError(c, http.StatusConflict, "CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": row.ID, "addressbook_id": row.AddressbookID, "name": row.Name})
}

// RenameGroup renames one contact group owned by the authenticated mailbox.
// PUT /contacts/groups/:id
func (h MailboxContactsHandler) RenameGroup(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req contactGroupRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var renamer contactGroupRenamer
	if r, ok := h.Groups.(contactGroupRenamer); ok && r != nil {
		renamer = r
	} else if r, ok := h.Service.Q.(contactGroupRenamer); ok && r != nil {
		renamer = r
	}
	if renamer == nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	row, err := renamer.PlatformRenameContactGroup(c.Request.Context(), store.PlatformRenameContactGroupParams{
		TenantID:  p.TenantID,
		MailboxID: p.MailboxID,
		ID:        id,
		Name:      name,
	})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		authError(c, http.StatusNotFound, "CONTACT_GROUP_NOT_FOUND")
		return
	}
	if appcollab.IsConflict(err) {
		authError(c, http.StatusConflict, "CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": row.ID, "addressbook_id": row.AddressbookID, "name": row.Name})
}

// DeleteGroup removes one contact group owned by the authenticated mailbox.
func (h MailboxContactsHandler) DeleteGroup(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if h.Groups == nil || err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	removed, err := h.Groups.PlatformDeleteContactGroup(c.Request.Context(), store.PlatformDeleteContactGroupParams{PTenant: p.TenantID, PMailbox: p.MailboxID, PGroup: id})
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	if !removed {
		authError(c, http.StatusNotFound, "CONTACT_GROUP_NOT_FOUND")
		return
	}
	c.Status(http.StatusNoContent)
}

type bulkContactsRequest struct {
	Action     string           `json:"action"`
	ContactIDs []int64          `json:"contact_ids"`
	Versions   map[string]int64 `json:"versions"`
	GroupID    int64            `json:"group_id"`
}

// BulkContacts executes delete, add_group, or remove_group atomically on up to 200 contacts.
// POST /contacts/bulk
func (h MailboxContactsHandler) BulkContacts(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req bulkContactsRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	ids, valid := dedupePositiveIDs(req.ContactIDs)
	if !valid || len(ids) == 0 || len(ids) > 200 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if req.Action != "delete" && req.Action != "add_group" && req.Action != "remove_group" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if (req.Action == "add_group" || req.Action == "remove_group") && req.GroupID <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	// 批量删除在可写集合上受批量闸约束（§9.2）：按所有受影响来源判定（覆盖跨地址簿混选）；
	// 未确认 ⇒ 428；放大 ⇒ 同事务转 USER_REVIEW。
	bookDecisions := map[int64]batchgate.Decision{}
	contactBooks := map[int64]int64{}
	if req.Action == "delete" {
		if len(ids) > batchgate.HardCap {
			writeBatchGateError(c, batchgate.ErrTooLarge, "")
			return
		}
		bookCounts := map[int64]int{}
		for _, cid := range ids {
			if row, gerr := h.Service.Q.PlatformGetContact(c.Request.Context(), store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cid}); gerr == nil {
				contactBooks[cid] = row.AddressbookID
				bookCounts[row.AddressbookID]++
			}
		}
		bookIDs := make([]int64, 0, len(bookCounts))
		for bid := range bookCounts {
			bookIDs = append(bookIDs, bid)
		}
		sort.Slice(bookIDs, func(i, j int) bool { return bookIDs[i] < bookIDs[j] })
		confirmed := batchConfirmed(c)
		for _, bid := range bookIDs {
			dec, gerr := batchgate.Evaluate(c.Request.Context(), h.Pool, p.TenantID, p.MailboxID, bid, bookCounts[bid], confirmed)
			if gerr != nil {
				writeBatchGateError(c, gerr, dec.LinkName)
				return
			}
			if dec.Covered {
				bookDecisions[bid] = dec
			}
		}
	}
	affected := 0
	skipped := 0
	held := false
	err := h.withTx(c.Request.Context(), p, func(ctx context.Context, deps contactDeps) error {
		switch req.Action {
		case "delete":
			deletedByBook := map[int64][]int64{}
			for _, cid := range ids {
				var ver int64
				bookID := contactBooks[cid]
				explicitVersion := false
				if req.Versions != nil {
					if v, exists := req.Versions[strconv.FormatInt(cid, 10)]; exists && v > 0 {
						ver = v
						explicitVersion = true
					}
				}
				if !explicitVersion || bookID == 0 {
					existing, err := deps.svc.Q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cid})
					if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
						skipped++
						continue
					}
					if err != nil {
						return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
					}
					if !explicitVersion {
						ver = existing.Version
					}
					bookID = existing.AddressbookID
				}
				if _, err := deps.svc.Q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cid, Version: ver}); err != nil {
					if appcollab.IsReadOnlySource(err) {
						return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
					}
					if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
						return &contactHTTPError{status: http.StatusConflict, code: "CONTACT_CONFLICT"}
					}
					return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
				}
				deps.cleanupDeletedContactMemberships(ctx, p, cid)
				deletedByBook[bookID] = append(deletedByBook[bookID], cid)
				affected++
			}
			if deps.tx != nil {
				for bid, dec := range bookDecisions {
					if dec.HoldAfter && dec.LinkID > 0 && len(deletedByBook[bid]) > 0 {
						n, herr := batchgate.HoldDeletesTx(ctx, deps.tx, dec.LinkID, deletedByBook[bid])
						if herr != nil {
							return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
						}
						if n > 0 {
							held = true
						}
					}
				}
			}
			return nil

		case "add_group":
			if _, status, code := deps.validateGroupOwnership(ctx, p, req.GroupID); status != 0 {
				return &contactHTTPError{status: status, code: code}
			}
			adder, ok := deps.groupMemberAdder()
			if !ok {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			memberships, _, err := deps.loadMemberships(ctx, p)
			if err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			for _, cid := range ids {
				alreadyIn := false
				for _, gid := range memberships[cid] {
					if gid == req.GroupID {
						alreadyIn = true
						break
					}
				}
				if alreadyIn {
					skipped++
					continue
				}
				err := appcollab.AddGroupMember(ctx, adder, p, req.GroupID, cid)
				if errors.Is(err, collab.ErrGroupScope) || appcollab.IsConflict(err) {
					skipped++
					continue
				}
				if err != nil {
					return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
				}
				affected++
			}
			return nil

		case "remove_group":
			if _, status, code := deps.validateGroupOwnership(ctx, p, req.GroupID); status != 0 {
				return &contactHTTPError{status: status, code: code}
			}
			rm, ok := deps.groupMemberRemover()
			if !ok {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			for _, cid := range ids {
				n, err := rm.PlatformRemoveContactGroupMember(ctx, store.PlatformRemoveContactGroupMemberParams{
					TenantID:  p.TenantID,
					MailboxID: p.MailboxID,
					GroupID:   req.GroupID,
					ContactID: cid,
				})
				if err != nil {
					return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
				}
				if n == 0 {
					skipped++
				} else {
					affected += int(n)
				}
			}
			return nil
		}
		return nil
	})
	if err != nil {
		handleContactTxError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected, "skipped": skipped, "held_for_review": held})
}

// ListRecentRecipients lists auto-collected recipients for the authenticated mailbox.
// GET /contacts/recent
func (h MailboxContactsHandler) ListRecentRecipients(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	limit, err := strconv.ParseInt(c.DefaultQuery("limit", "50"), 10, 32)
	if err != nil || limit < 1 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if limit > 100 {
		limit = 100
	}
	rs, ok := h.Service.Q.(recentRecipientStore)
	if !ok || rs == nil {
		authError(c, http.StatusServiceUnavailable, "CONTACTS_UNAVAILABLE")
		return
	}
	rows, err := rs.PlatformListRecentRecipients(c.Request.Context(), store.PlatformListRecentRecipientsParams{
		TenantID:  p.TenantID,
		MailboxID: p.MailboxID,
		PageLimit: int32(limit),
	})
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	out := make([]recentRecipientView, 0, len(rows))
	for _, r := range rows {
		out = append(out, recentRecipientView{
			ID:          r.ID,
			Email:       r.Email,
			DisplayName: r.DisplayName,
			UseCount:    r.UseCount,
			LastUsedAt:  timeutil.FromMicro(r.LastUsedAt).UTC().Format(time.RFC3339),
			CreatedAt:   timeutil.FromMicro(r.CreatedAt).UTC().Format(time.RFC3339),
		})
	}
	c.JSON(http.StatusOK, gin.H{"recipients": out})
}

// DeleteRecentRecipient removes one auto-collected recipient entry.
// DELETE /contacts/recent/:id
func (h MailboxContactsHandler) DeleteRecentRecipient(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	rs, ok := h.Service.Q.(recentRecipientStore)
	if !ok || rs == nil {
		authError(c, http.StatusServiceUnavailable, "CONTACTS_UNAVAILABLE")
		return
	}
	deleted, err := rs.PlatformDeleteRecentRecipient(c.Request.Context(), store.PlatformDeleteRecentRecipientParams{
		TenantID:  p.TenantID,
		MailboxID: p.MailboxID,
		ID:        id,
	})
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	if deleted == 0 {
		authError(c, http.StatusNotFound, "CONTACT_NOT_FOUND")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// ListDuplicates clusters active contacts sharing email, phone, or display_name.
// GET /contacts/duplicates
func (h MailboxContactsHandler) ListDuplicates(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	deps := h.defaultDeps()
	rows, err := deps.listAllContacts(ctx, p, 1000)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	memberships, _, err := deps.loadMemberships(ctx, p)
	if err != nil {
		authError(c, http.StatusBadGateway, "CONTACTS_UNAVAILABLE")
		return
	}
	candidates := make([]collab.DuplicateCandidate, 0, len(rows))
	viewsByID := make(map[int64]mailboxContactView, len(rows))
	for _, row := range rows {
		candidates = append(candidates, collab.DuplicateCandidate{
			ID:      row.ID,
			Contact: appcollab.ContactFromRow(row),
		})
		viewsByID[row.ID] = contactViewWithGroups(row, memberships[row.ID])
	}
	clusters := collab.DetectDuplicates(candidates)
	groups := make([]duplicateGroupView, 0, len(clusters))
	for _, cluster := range clusters {
		contacts := make([]mailboxContactView, 0, len(cluster.IDs))
		for _, id := range cluster.IDs {
			if view, ok := viewsByID[id]; ok {
				contacts = append(contacts, view)
			}
		}
		if len(contacts) >= 2 {
			groups = append(groups, duplicateGroupView{
				Reason:   cluster.Reason,
				Key:      cluster.Key,
				Contacts: contacts,
			})
		}
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

type mergeContactsRequest struct {
	PrimaryID      int64                    `json:"primary_id"`
	SecondaryIDs   []int64                  `json:"secondary_ids"`
	FieldOverrides *contactOverridesRequest `json:"field_overrides"`
}

// MergeContacts atomically merges 1..20 secondary contacts into a primary contact and soft-deletes the secondaries.
// POST /contacts/merge
func (h MailboxContactsHandler) MergeContacts(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req mergeContactsRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	secondaryIDs, valid := dedupePositiveIDs(req.SecondaryIDs)
	if req.PrimaryID <= 0 || !valid || len(secondaryIDs) == 0 || len(secondaryIDs) > 20 {
		authError(c, http.StatusBadRequest, "DUPLICATE_MERGE_INVALID")
		return
	}
	for _, sid := range secondaryIDs {
		if sid == req.PrimaryID {
			authError(c, http.StatusBadRequest, "DUPLICATE_MERGE_INVALID")
			return
		}
	}

	var overrides *collab.ContactOverrides
	if req.FieldOverrides != nil {
		overrides = &collab.ContactOverrides{
			DisplayName:  req.FieldOverrides.DisplayName,
			GivenName:    req.FieldOverrides.GivenName,
			FamilyName:   req.FieldOverrides.FamilyName,
			Emails:       req.FieldOverrides.Emails,
			Phones:       req.FieldOverrides.Phones,
			Note:         req.FieldOverrides.Note,
			Organization: req.FieldOverrides.Organization,
			Department:   req.FieldOverrides.Department,
			JobTitle:     req.FieldOverrides.JobTitle,
			Addresses:    req.FieldOverrides.Addresses,
			Birthday:     req.FieldOverrides.Birthday,
			Photo:        req.FieldOverrides.Photo,
			VcardExtra:   req.FieldOverrides.VcardExtra,
		}
	}

	var view mailboxContactView
	mergedCount := 0
	held := false
	err := h.withTx(c.Request.Context(), p, func(ctx context.Context, deps contactDeps) error {
		primaryRow, err := deps.svc.Q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: req.PrimaryID})
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return &contactHTTPError{status: http.StatusNotFound, code: "CONTACT_NOT_FOUND"}
		}
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}

		secondaryRows := make([]store.MailboxContacts, 0, len(secondaryIDs))
		secondaryContacts := make([]collab.Contact, 0, len(secondaryIDs))
		for _, sid := range secondaryIDs {
			secRow, err := deps.svc.Q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: sid})
			if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
				return &contactHTTPError{status: http.StatusNotFound, code: "CONTACT_NOT_FOUND"}
			}
			if err != nil {
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			secondaryRows = append(secondaryRows, secRow)
			secondaryContacts = append(secondaryContacts, appcollab.ContactFromRow(secRow))
		}

		merged, err := collab.MergeContacts(appcollab.ContactFromRow(primaryRow), secondaryContacts, overrides)
		if errors.Is(err, collab.ErrInvalidContact) {
			return &contactHTTPError{status: http.StatusBadRequest, code: "INVALID_PARAMS"}
		}
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}

		updatedRow, err := deps.svc.UpdateContact(ctx, p, primaryRow.ID, primaryRow.Version, merged)
		if appcollab.IsReadOnlySource(err) {
			return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
		}
		if errors.Is(err, collab.ErrInvalidContact) {
			return &contactHTTPError{status: http.StatusBadRequest, code: "INVALID_PARAMS"}
		}
		if errors.Is(err, appcollab.ErrConflict) || errors.Is(err, pgx.ErrNoRows) {
			return &contactHTTPError{status: http.StatusConflict, code: "CONTACT_CONFLICT"}
		}
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}

		memberships, _, err := deps.loadMemberships(ctx, p)
		if err != nil {
			return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
		}
		primaryGroupSet := map[int64]struct{}{}
		for _, gid := range memberships[primaryRow.ID] {
			primaryGroupSet[gid] = struct{}{}
		}
		if adder, ok := deps.groupMemberAdder(); ok {
			for _, sec := range secondaryRows {
				if sec.AddressbookID != primaryRow.AddressbookID {
					continue
				}
				for _, gid := range memberships[sec.ID] {
					if _, exists := primaryGroupSet[gid]; exists {
						continue
					}
					if err := appcollab.AddGroupMember(ctx, adder, p, gid, primaryRow.ID); err == nil {
						primaryGroupSet[gid] = struct{}{}
					}
				}
			}
		}

		secByBook := map[int64][]int64{}
		for _, sec := range secondaryRows {
			if _, err := deps.svc.Q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{
				TenantID:  p.TenantID,
				MailboxID: p.MailboxID,
				ID:        sec.ID,
				Version:   sec.Version,
			}); err != nil {
				if appcollab.IsReadOnlySource(err) {
					return &contactHTTPError{status: http.StatusForbidden, code: "READ_ONLY_SOURCE"}
				}
				if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
					return &contactHTTPError{status: http.StatusConflict, code: "CONTACT_CONFLICT"}
				}
				return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
			}
			deps.cleanupDeletedContactMemberships(ctx, p, sec.ID)
			secByBook[sec.AddressbookID] = append(secByBook[sec.AddressbookID], sec.ID)
			mergedCount++
		}

		// 合并产生的删除永不自动传播（§16）：同事务将所有受影响可写集合上的出站删除转 USER_REVIEW。
		if deps.tx != nil {
			for bid, secIDs := range secByBook {
				cov, ok, cerr := batchgate.CoveringTx(ctx, deps.tx, p.TenantID, p.MailboxID, bid)
				if cerr != nil {
					return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
				}
				if ok {
					n, herr := batchgate.HoldDeletesTx(ctx, deps.tx, cov.LinkID, secIDs)
					if herr != nil {
						return &contactHTTPError{status: http.StatusBadGateway, code: "CONTACTS_UNAVAILABLE"}
					}
					if n > 0 {
						held = true
					}
				}
			}
		}

		finalGroupIDs := make([]int64, 0, len(primaryGroupSet))
		for gid := range primaryGroupSet {
			finalGroupIDs = append(finalGroupIDs, gid)
		}
		sort.Slice(finalGroupIDs, func(i, j int) bool { return finalGroupIDs[i] < finalGroupIDs[j] })
		view = contactViewWithGroups(store.MailboxContacts(updatedRow), finalGroupIDs)
		return nil
	})
	if err != nil {
		handleContactTxError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"contact":         view,
		"merged_count":    mergedCount,
		"held_for_review": held,
	})
}
