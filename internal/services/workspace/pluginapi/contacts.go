package pluginapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/store"
)

const (
	contactsAddressbook = "Contacts"
	maxContactQuery     = 100
)

type contactView struct {
	ID           int64            `json:"id"`
	Version      int64            `json:"version"`
	DisplayName  string           `json:"display_name"`
	GivenName    string           `json:"given_name"`
	FamilyName   string           `json:"family_name"`
	Emails       []collab.Email   `json:"emails"`
	Phones       []collab.Phone   `json:"phones"`
	Note         string           `json:"note"`
	Organization string           `json:"organization"`
	Department   string           `json:"department"`
	JobTitle     string           `json:"job_title"`
	Addresses    []collab.Address `json:"addresses"`
	Birthday     string           `json:"birthday"`
	CreatedAt    string           `json:"created_at"`
	UpdatedAt    string           `json:"updated_at"`
}

func toContactView(row store.MailboxContacts) contactView {
	c := appcollab.ContactFromRow(row)
	v := contactView{
		ID: row.ID, Version: row.Version, DisplayName: c.DisplayName, GivenName: c.GivenName, FamilyName: c.FamilyName,
		Emails: c.Emails, Phones: c.Phones, Note: c.Note, Organization: c.Organization, Department: c.Department,
		JobTitle: c.JobTitle, Addresses: c.Addresses, Birthday: c.Birthday,
		CreatedAt: micro(row.CreatedAt), UpdatedAt: micro(row.UpdatedAt),
	}
	if v.Emails == nil {
		v.Emails = []collab.Email{}
	}
	if v.Phones == nil {
		v.Phones = []collab.Phone{}
	}
	if v.Addresses == nil {
		v.Addresses = []collab.Address{}
	}
	return v
}

type contactListIn struct {
	target
	Query  string `json:"q"`
	Cursor int64  `json:"cursor"`
	Limit  int    `json:"limit"`
}

type contactIDIn struct {
	target
	ID int64 `json:"id"`
}

type contactDeleteIn struct {
	target
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

type contactFields struct {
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
}

type contactCreateIn struct {
	target
	contactFields
}

type contactUpdateIn struct {
	target
	contactFields
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

type contactBatchIn struct {
	target
	Items []contactFields `json:"items"`
}

func applyContactFields(c *collab.Contact, f contactFields) error {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	set(&c.DisplayName, f.DisplayName)
	set(&c.GivenName, f.GivenName)
	set(&c.FamilyName, f.FamilyName)
	set(&c.Organization, f.Organization)
	set(&c.Department, f.Department)
	set(&c.JobTitle, f.JobTitle)
	set(&c.Birthday, f.Birthday)
	if f.Note != nil {
		if err := checkText(*f.Note, maxBodyBytes); err != nil {
			return err
		}
		c.Note = *f.Note
	}
	if f.Emails != nil {
		c.Emails = *f.Emails
	}
	if f.Phones != nil {
		c.Phones = *f.Phones
	}
	if f.Addresses != nil {
		c.Addresses = *f.Addresses
	}
	return nil
}

func init() {
	register(&OpDef{Name: "contacts.list", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:read", ReadOnly: true, TargetsMailbox: true, exec: execContactsList})
	register(&OpDef{Name: "contacts.get", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:read", ReadOnly: true, TargetsMailbox: true, exec: execContactsGet})
	register(&OpDef{Name: "contacts.create", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:write", exec: execContactsCreate, replay: replayContact})
	register(&OpDef{Name: "contacts.update", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:write", exec: execContactsUpdate, replay: replayContact})
	register(&OpDef{Name: "contacts.delete", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:delete", HighRisk: true, exec: execContactsDelete})
	register(&OpDef{Name: "contacts.create_batch", Resource: plugin.WorkspaceResourceContacts, Scope: "workspace.contacts:bulk_write", HighRisk: true, exec: execContactsCreateBatch})
}

func execContactsList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactListIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	limit, err := a.pageSize(in.Limit)
	query := strings.TrimSpace(in.Query)
	if err != nil || in.Cursor < 0 || len([]rune(query)) > maxContactQuery {
		return nil, resourceRef{}, ErrInvalidParams
	}
	var rows []store.MailboxContacts
	var next int64
	err = a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		var err error
		if query != "" {
			// 搜索结果不分页：上限即页大小，调用方应收窄关键字。
			rows, err = q.PlatformSearchContactsRich(ctx, store.PlatformSearchContactsRichParams{
				TenantID: p.TenantID, MailboxID: p.MailboxID, Query: query, PageLimit: clampInt32(limit),
			})
			return err
		}
		rows, err = q.PlatformListContactsPage(ctx, store.PlatformListContactsPageParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.Cursor, Limit: clampInt32(limit + 1),
		})
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			next = rows[len(rows)-1].ID
		}
		return nil
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	items := make([]contactView, 0, len(rows))
	for _, row := range rows {
		items = append(items, toContactView(row))
	}
	return map[string]any{"items": items, "next_cursor": next}, resourceRef{}, nil
}

func (a *API) loadContactView(ctx context.Context, s *subject, id int64) (contactView, error) {
	var out contactView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		row, err := q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
		if err != nil {
			return err
		}
		out = toContactView(row)
		return nil
	})
	return out, err
}

func execContactsGet(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactIDIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	v, err := a.loadContactView(ctx, s, in.ID)
	return v, resourceRef{}, err
}

func (a *API) createContact(ctx context.Context, q *store.Queries, p appcollab.Principal, f contactFields) (contactView, error) {
	var c collab.Contact
	if err := applyContactFields(&c, f); err != nil {
		return contactView{}, err
	}
	svc := appcollab.Service{Q: q}
	book, err := svc.EnsureAddressbook(ctx, p, contactsAddressbook)
	if err != nil {
		return contactView{}, err
	}
	row, err := svc.CreateContact(ctx, p, book.ID, c)
	if err != nil {
		return contactView{}, err
	}
	return toContactView(store.MailboxContacts(row)), nil
}

func execContactsCreate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactCreateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	var view contactView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		var err error
		view, err = a.createContact(ctx, q, p, in.contactFields)
		return err
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return view, resourceRef{Type: "contact", ID: int64ID(view.ID)}, nil
}

func execContactsUpdate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactUpdateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.ID <= 0 || in.Version <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	var view contactView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		row, err := q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID})
		if err != nil {
			return err
		}
		c := appcollab.ContactFromRow(row)
		if err := applyContactFields(&c, in.contactFields); err != nil {
			return err
		}
		updated, err := (appcollab.Service{Q: q}).UpdateContact(ctx, p, in.ID, in.Version, c)
		if err != nil {
			return err
		}
		view = toContactView(store.MailboxContacts(updated))
		return nil
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return view, resourceRef{Type: "contact", ID: int64ID(view.ID)}, nil
}

func execContactsDelete(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactDeleteIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.ID <= 0 || in.Version <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		if _, err := q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID}); err != nil {
			return err
		}
		if _, err := q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID, Version: in.Version}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		// 与 UI 一致：软删除后清理该联系人的分组成员关系（尽力而为，失败不影响删除结果）。
		if rows, err := q.PlatformListContactMemberships(ctx, store.PlatformListContactMembershipsParams{TenantID: p.TenantID, MailboxID: p.MailboxID}); err == nil {
			for _, m := range rows {
				if m.ContactID == in.ID {
					_, _ = q.PlatformRemoveContactGroupMember(ctx, store.PlatformRemoveContactGroupMemberParams{
						TenantID: p.TenantID, MailboxID: p.MailboxID, GroupID: m.GroupID, ContactID: in.ID,
					})
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return map[string]any{"deleted": true, "id": in.ID}, resourceRef{Type: "contact", ID: int64ID(in.ID)}, nil
}

func execContactsCreateBatch(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in contactBatchIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if len(in.Items) == 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	if len(in.Items) > a.limits.MaxBatch {
		return nil, resourceRef{}, ErrBatchTooLarge
	}
	type itemResult struct {
		Index int    `json:"index"`
		OK    bool   `json:"ok"`
		ID    int64  `json:"id,omitempty"`
		Code  string `json:"code,omitempty"`
	}
	results := make([]itemResult, 0, len(in.Items))
	created := 0
	for i, item := range in.Items {
		// 每条独立事务：单条非法不影响其余条目，结果逐条返回。
		var view contactView
		err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
			var err error
			view, err = a.createContact(ctx, q, p, item)
			return err
		})
		if err != nil {
			results = append(results, itemResult{Index: i, Code: asError(err).Code})
			continue
		}
		created++
		results = append(results, itemResult{Index: i, OK: true, ID: view.ID})
	}
	return map[string]any{"results": results, "created": created}, resourceRef{Type: "contact_batch", ID: strconv.Itoa(created)}, nil
}

func replayContact(ctx context.Context, a *API, s *subject, ref resourceRef) (any, error) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil {
		return nil, ErrNotFound
	}
	return a.loadContactView(ctx, s, id)
}
