package extsync

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

const (
	// DefaultUnifiedInboxLimit is the default page size for UnifiedInbox.Query.
	DefaultUnifiedInboxLimit = 50
	// MaxUnifiedInboxLimit caps the maximum page size for UnifiedInbox.Query.
	MaxUnifiedInboxLimit = 200
)

// ExternalMessagesQuery specifies a profile-scoped query against
// mailbox.external_messages.
type ExternalMessagesQuery struct {
	TenantID         int64
	AccountProfileID int64
	LinkedAccountIDs []int64
	Folder           string
	Query            string
	Limit            int
	Offset           int
}

// ExternalMessagesPage holds a page of external_messages rows plus total count.
type ExternalMessagesPage struct {
	Messages []ExternalMessageRecord
	Total    int
}

// UnifiedInboxStore abstracts profile-scoped linked_accounts and
// external_messages queries.
type UnifiedInboxStore interface {
	ListProfileLinkedAccounts(ctx context.Context, tenantID, profileID int64) ([]LinkedAccount, error)
	QueryExternalMessages(ctx context.Context, q ExternalMessagesQuery) (*ExternalMessagesPage, error)
}

// UnifiedInboxRequest configures a cross-account unified inbox query or search.
type UnifiedInboxRequest struct {
	TenantID         int64
	AccountProfileID int64
	Folder           string
	Query            string
	LinkedAccountIDs []int64
	Limit            int
	Offset           int
}

// UnifiedMessage is a normalized message item returned by UnifiedInbox.Query.
type UnifiedMessage struct {
	provider.MessageSummary
	AccountProfileID int64     `json:"account_profile_id"`
	LinkedAccountID  int64     `json:"linked_account_id"`
	Provider         string    `json:"provider"`
	AccountEmail     string    `json:"account_email,omitempty"`
	SortTime         time.Time `json:"sort_time"`
}

// UnifiedInboxResult holds a merged, time-sorted page across local and
// external accounts belonging to a single AccountProfileID.
type UnifiedInboxResult struct {
	Messages []UnifiedMessage `json:"messages"`
	Total    int              `json:"total"`
	HasMore  bool             `json:"has_more"`
}

// UnifiedInbox aggregates local Dovecot messages and indexed external messages
// into a single time-descending, profile-isolated feed.
type UnifiedInbox struct {
	store         UnifiedInboxStore
	localProvider provider.MailProvider
}

// NewUnifiedInbox constructs a UnifiedInbox aggregator.
func NewUnifiedInbox(store UnifiedInboxStore, localProvider provider.MailProvider) (*UnifiedInbox, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: unified inbox store is required", ErrInvalidWorkerConfig)
	}
	return &UnifiedInbox{
		store:         store,
		localProvider: localProvider,
	}, nil
}

// Query fetches and merge-sorts messages across local Dovecot and external
// linked accounts strictly isolated to req.AccountProfileID.
func (u *UnifiedInbox) Query(ctx context.Context, req UnifiedInboxRequest) (*UnifiedInboxResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.AccountProfileID <= 0 {
		return nil, provider.ErrUnauthorized
	}

	tenantID := req.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultUnifiedInboxLimit
	}
	if limit > MaxUnifiedInboxLimit {
		limit = MaxUnifiedInboxLimit
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		folder = "INBOX"
	}
	query := strings.TrimSpace(req.Query)

	accounts, err := u.store.ListProfileLinkedAccounts(ctx, tenantID, req.AccountProfileID)
	if err != nil {
		return nil, err
	}

	var filterSet map[int64]struct{}
	if len(req.LinkedAccountIDs) > 0 {
		filterSet = make(map[int64]struct{}, len(req.LinkedAccountIDs))
		for _, id := range req.LinkedAccountIDs {
			filterSet[id] = struct{}{}
		}
	}

	var (
		localAccounts []LinkedAccount
		extAccountMap = make(map[int64]LinkedAccount)
		extIDs        []int64
	)

	for _, acct := range accounts {
		// Enforce strict AccountProfileID isolation even if a store returns extra rows.
		if acct.AccountProfileID != req.AccountProfileID {
			continue
		}
		if acct.AdminDisabled || acct.Status != "active" {
			continue
		}
		if filterSet != nil {
			if _, ok := filterSet[acct.ID]; !ok {
				continue
			}
		}
		if acct.Provider == provider.ProviderKindLocalDovecot {
			localAccounts = append(localAccounts, acct)
		} else {
			extAccountMap[acct.ID] = acct
			extIDs = append(extIDs, acct.ID)
		}
	}

	fetchLimit := offset + limit
	var (
		merged     []UnifiedMessage
		totalCount int
	)

	if u.localProvider != nil {
		for _, acct := range localAccounts {
			if acct.LocalMailboxID <= 0 {
				continue
			}
			res, err := u.localProvider.ListMessages(ctx, provider.ListMessagesRequest{
				MailboxID:       acct.LocalMailboxID,
				LinkedAccountID: acct.ID,
				Address:         acct.EmailAddress,
				Folder:          folder,
				Query:           query,
				Limit:           fetchLimit,
				Offset:          0,
				SortBy:          "date",
				SortDesc:        true,
				Preview:         true,
			})
			if err != nil {
				return nil, err
			}
			totalCount += res.Total
			for _, msg := range res.Messages {
				msg.ID.LinkedAccountID = acct.ID
				merged = append(merged, UnifiedMessage{
					MessageSummary:   msg,
					AccountProfileID: req.AccountProfileID,
					LinkedAccountID:  acct.ID,
					Provider:         acct.Provider,
					AccountEmail:     acct.EmailAddress,
					SortTime:         summarySortTime(msg),
				})
			}
		}
	}

	if len(extIDs) > 0 {
		extPage, err := u.store.QueryExternalMessages(ctx, ExternalMessagesQuery{
			TenantID:         tenantID,
			AccountProfileID: req.AccountProfileID,
			LinkedAccountIDs: extIDs,
			Folder:           folder,
			Query:            query,
			Limit:            fetchLimit,
			Offset:           0,
		})
		if err != nil {
			return nil, err
		}
		totalCount += extPage.Total
		for _, rec := range extPage.Messages {
			if rec.AccountProfileID != req.AccountProfileID {
				continue
			}
			acct, ok := extAccountMap[rec.LinkedAccountID]
			if !ok {
				continue
			}
			summary := recordToMessageSummary(rec)
			merged = append(merged, UnifiedMessage{
				MessageSummary:   summary,
				AccountProfileID: req.AccountProfileID,
				LinkedAccountID:  rec.LinkedAccountID,
				Provider:         acct.Provider,
				AccountEmail:     acct.EmailAddress,
				SortTime:         summarySortTime(summary),
			})
		}
	}

	sort.Slice(merged, func(i, j int) bool {
		if !merged[i].SortTime.Equal(merged[j].SortTime) {
			return merged[i].SortTime.After(merged[j].SortTime)
		}
		if merged[i].LinkedAccountID != merged[j].LinkedAccountID {
			return merged[i].LinkedAccountID < merged[j].LinkedAccountID
		}
		return merged[i].ID.ProviderNativeID < merged[j].ID.ProviderNativeID
	})

	if offset >= len(merged) {
		return &UnifiedInboxResult{
			Messages: nil,
			Total:    totalCount,
			HasMore:  false,
		}, nil
	}

	end := min(offset+limit, len(merged))
	page := make([]UnifiedMessage, end-offset)
	copy(page, merged[offset:end])

	return &UnifiedInboxResult{
		Messages: page,
		Total:    totalCount,
		HasMore:  offset+len(page) < totalCount,
	}, nil
}

func summarySortTime(msg provider.MessageSummary) time.Time {
	if msg.Date != nil {
		return msg.Date.UTC()
	}
	if msg.InternalDate != nil {
		return msg.InternalDate.UTC()
	}
	return time.Time{}
}

func recordToMessageSummary(rec ExternalMessageRecord) provider.MessageSummary {
	var from []provider.Address
	if rec.FromAddr != "" {
		from = []provider.Address{{Email: rec.FromAddr}}
	}
	to := make([]provider.Address, 0, len(rec.ToAddrs))
	for _, addr := range rec.ToAddrs {
		if addr != "" {
			to = append(to, provider.Address{Email: addr})
		}
	}
	labels := make([]string, len(rec.FolderLabels))
	copy(labels, rec.FolderLabels)

	var sentCopy *time.Time
	if rec.SentAt != nil {
		t := rec.SentAt.UTC()
		sentCopy = &t
	}

	return provider.MessageSummary{
		ID: provider.CanonicalMessageID{
			LinkedAccountID:  rec.LinkedAccountID,
			ProviderNativeID: rec.ProviderNativeID,
		},
		ThreadID:       rec.ThreadNativeID,
		FolderLabels:   labels,
		Subject:        rec.Subject,
		From:           from,
		To:             to,
		Snippet:        rec.Snippet,
		Read:           !rec.IsUnread,
		Starred:        rec.IsStarred,
		HasAttachments: rec.HasAttachments,
		Date:           sentCopy,
		InternalDate:   sentCopy,
	}
}

// ListProfileLinkedAccounts returns all linked accounts owned by profileID.
func (s *PGStore) ListProfileLinkedAccounts(ctx context.Context, tenantID, profileID int64) ([]LinkedAccount, error) {
	if profileID <= 0 {
		return nil, provider.ErrUnauthorized
	}
	if tenantID <= 0 {
		tenantID = 1
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, tenantID, profileID); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, tenant_id, account_profile_id, provider, email_address,
		       local_mailbox_id, sync_window_days, sync_cursor_json,
		       admin_disabled, status
		FROM mailbox.linked_accounts
		WHERE tenant_id = $1 AND account_profile_id = $2
		ORDER BY id ASC
	`, tenantID, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LinkedAccount
	for rows.Next() {
		var acct LinkedAccount
		var localMailboxID *int64
		if err := rows.Scan(
			&acct.ID, &acct.TenantID, &acct.AccountProfileID, &acct.Provider, &acct.EmailAddress,
			&localMailboxID, &acct.SyncWindowDays, &acct.SyncCursorJSON,
			&acct.AdminDisabled, &acct.Status,
		); err != nil {
			return nil, err
		}
		if localMailboxID != nil {
			acct.LocalMailboxID = *localMailboxID
		}
		out = append(out, acct)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// QueryExternalMessages queries indexed external messages strictly scoped to
// q.AccountProfileID.
func (s *PGStore) QueryExternalMessages(ctx context.Context, q ExternalMessagesQuery) (*ExternalMessagesPage, error) {
	if q.AccountProfileID <= 0 {
		return nil, provider.ErrUnauthorized
	}
	tenantID := q.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultUnifiedInboxLimit
	}
	offset := max(q.Offset, 0)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, tenantID, q.AccountProfileID); err != nil {
		return nil, err
	}

	var total int
	err = tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM mailbox.external_messages
		WHERE tenant_id = $1
		  AND account_profile_id = $2
		  AND (cardinality($3::bigint[]) = 0 OR linked_account_id = ANY($3::bigint[]))
		  AND ($4 = '' OR $4 = '*' OR $4 = ANY(folder_labels))
		  AND (
		      $5 = ''
		      OR subject ILIKE '%' || $5 || '%'
		      OR from_addr ILIKE '%' || $5 || '%'
		      OR snippet ILIKE '%' || $5 || '%'
		  )
	`, tenantID, q.AccountProfileID, q.LinkedAccountIDs, q.Folder, q.Query).Scan(&total)
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT tenant_id, account_profile_id, linked_account_id, provider_native_id,
		       COALESCE(thread_native_id, ''), folder_labels, COALESCE(subject, ''),
		       COALESCE(from_addr, ''), COALESCE(to_addrs, '{}'), COALESCE(snippet, ''),
		       sent_at, is_unread, is_starred, has_attachments, sync_seq
		FROM mailbox.external_messages
		WHERE tenant_id = $1
		  AND account_profile_id = $2
		  AND (cardinality($3::bigint[]) = 0 OR linked_account_id = ANY($3::bigint[]))
		  AND ($4 = '' OR $4 = '*' OR $4 = ANY(folder_labels))
		  AND (
		      $5 = ''
		      OR subject ILIKE '%' || $5 || '%'
		      OR from_addr ILIKE '%' || $5 || '%'
		      OR snippet ILIKE '%' || $5 || '%'
		  )
		ORDER BY sent_at DESC NULLS LAST, id DESC
		LIMIT $6 OFFSET $7
	`, tenantID, q.AccountProfileID, q.LinkedAccountIDs, q.Folder, q.Query, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []ExternalMessageRecord
	for rows.Next() {
		var rec ExternalMessageRecord
		if err := rows.Scan(
			&rec.TenantID, &rec.AccountProfileID, &rec.LinkedAccountID, &rec.ProviderNativeID,
			&rec.ThreadNativeID, &rec.FolderLabels, &rec.Subject,
			&rec.FromAddr, &rec.ToAddrs, &rec.Snippet,
			&rec.SentAt, &rec.IsUnread, &rec.IsStarred, &rec.HasAttachments, &rec.SyncSeq,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &ExternalMessagesPage{
		Messages: msgs,
		Total:    total,
	}, nil
}
