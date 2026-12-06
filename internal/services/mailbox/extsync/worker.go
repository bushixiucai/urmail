package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

const (
	// DefaultSyncWindowDays is the default lookback window for external mail indexing.
	DefaultSyncWindowDays = 90

	// DefaultSyncBatchLimit is the default per-page delta batch size.
	DefaultSyncBatchLimit = 100

	// DefaultSyncPollInterval is the default polling interval for Worker.Run.
	DefaultSyncPollInterval = 5 * time.Minute

	syncRunStatusRunning   = "running"
	syncRunStatusSucceeded = "succeeded"
	syncRunStatusFailed    = "failed"
)

var (
	// ErrAccountNotSyncable is returned when an account is disabled, non-active,
	// or uses a local provider that does not sync via external_messages.
	ErrAccountNotSyncable = errors.New("extsync: linked account is not syncable")

	// ErrInvalidWorkerConfig is returned when Worker dependencies are missing.
	ErrInvalidWorkerConfig = errors.New("extsync: invalid worker configuration")
)

// ComplianceArchivable reports whether messages from providerKind are eligible
// for enterprise compliance archiving. External providers (gmail, msgraph,
// generic_imap_smtp, or any unknown external provider) ALWAYS return false so
// external mail never enters compliance archive tables.
func ComplianceArchivable(providerKind string) bool {
	return strings.TrimSpace(providerKind) == provider.ProviderKindLocalDovecot
}

// SyncCursorState is the JSON structure persisted in
// mailbox.linked_accounts.sync_cursor_json.
type SyncCursorState struct {
	Cursor        string    `json:"cursor,omitempty"`
	SyncSeq       int64     `json:"sync_seq"`
	UIDValidity   uint32    `json:"uid_validity,omitempty"`
	HighestModSeq uint64    `json:"highest_modseq,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

// LinkedAccount represents a row in mailbox.linked_accounts.
type LinkedAccount struct {
	ID               int64
	TenantID         int64
	AccountProfileID int64
	Provider         string
	EmailAddress     string
	LocalMailboxID   int64
	SyncWindowDays   int
	SyncCursorJSON   []byte
	AdminDisabled    bool
	Status           string
}

// ExternalMessageRecord represents indexed metadata and lightweight snippet in
// mailbox.external_messages. Full message bodies are never persisted here.
type ExternalMessageRecord struct {
	TenantID         int64
	AccountProfileID int64
	LinkedAccountID  int64
	ProviderNativeID string
	ThreadNativeID   string
	FolderLabels     []string
	Subject          string
	FromAddr         string
	ToAddrs          []string
	Snippet          string
	SentAt           *time.Time
	IsUnread         bool
	IsStarred        bool
	HasAttachments   bool
	SyncSeq          int64
}

// ExternalSyncRun represents a row in mailbox.external_sync_runs.
type ExternalSyncRun struct {
	ID               int64
	TenantID         int64
	AccountProfileID int64
	LinkedAccountID  int64
	Status           string
	MessagesFetched  int
	MessagesUpserted int
	MessagesDeleted  int
	CursorBefore     []byte
	CursorAfter      []byte
	ErrorCode        string
	ErrorMessage     string
	StartedAt        time.Time
	FinishedAt       *time.Time
}

// SyncBatch is the atomic persistence unit for one incremental sync pass.
type SyncBatch struct {
	TenantID         int64
	AccountProfileID int64
	LinkedAccountID  int64
	Upserts          []ExternalMessageRecord
	FlagUpdates      []FlagUpdate
	Deletes          []string
	CursorState      SyncCursorState
	LastSyncAt       time.Time
}

// FlagUpdate updates read/starred/folder flags on an existing indexed message.
type FlagUpdate struct {
	ProviderNativeID string
	IsUnread         bool
	IsStarred        bool
	FolderLabels     []string
	SyncSeq          int64
}

// SyncStore abstracts PostgreSQL persistence for the external sync worker.
type SyncStore interface {
	GetLinkedAccount(ctx context.Context, linkedAccountID int64) (*LinkedAccount, error)
	ListSyncableLinkedAccounts(ctx context.Context) ([]LinkedAccount, error)
	CreateSyncRun(ctx context.Context, run *ExternalSyncRun) (int64, error)
	FinishSyncRun(ctx context.Context, runID int64, tenantID, profileID int64, status string, fetched, upserted, deleted int, cursorAfter []byte, errCode, errMsg string, finishedAt time.Time) error
	ApplySyncBatch(ctx context.Context, batch SyncBatch) (int64, error)
}

// ProviderResolver resolves a MailProvider implementation for a LinkedAccount.
type ProviderResolver func(ctx context.Context, acct LinkedAccount) (provider.MailProvider, error)

// WorkerConfig configures the external incremental sync Worker.
type WorkerConfig struct {
	Store            SyncStore
	ResolveProvider  ProviderResolver
	BodyCache        *BodyCache
	DefaultWindowDay int
	BatchLimit       int
	PollInterval     time.Duration
	Now              func() time.Time
}

// SyncAccountResult summarizes one completed account sync run.
type SyncAccountResult struct {
	RunID            int64
	LinkedAccountID  int64
	MessagesFetched  int
	MessagesUpserted int
	MessagesDeleted  int
	SyncSeq          int64
	CursorAfter      SyncCursorState
}

// Worker performs incremental metadata synchronization for external linked accounts.
type Worker struct {
	store            SyncStore
	resolveProvider  ProviderResolver
	bodyCache        *BodyCache
	defaultWindowDay int
	batchLimit       int
	pollInterval     time.Duration
	now              func() time.Time
}

// NewWorker constructs an external incremental sync Worker.
func NewWorker(cfg WorkerConfig) (*Worker, error) {
	if cfg.Store == nil || cfg.ResolveProvider == nil {
		return nil, fmt.Errorf("%w: store and resolveProvider are required", ErrInvalidWorkerConfig)
	}
	winDays := cfg.DefaultWindowDay
	if winDays <= 0 {
		winDays = DefaultSyncWindowDays
	}
	batchLimit := cfg.BatchLimit
	if batchLimit <= 0 {
		batchLimit = DefaultSyncBatchLimit
	}
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultSyncPollInterval
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Worker{
		store:            cfg.Store,
		resolveProvider:  cfg.ResolveProvider,
		bodyCache:        cfg.BodyCache,
		defaultWindowDay: winDays,
		batchLimit:       batchLimit,
		pollInterval:     pollInterval,
		now:              nowFn,
	}, nil
}

// Run polls and syncs all active external linked accounts until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	if err := w.SyncAll(ctx); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := w.SyncAll(ctx); err != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
}

// SyncAll runs incremental sync for every active external linked account.
func (w *Worker) SyncAll(ctx context.Context) error {
	accounts, err := w.store.ListSyncableLinkedAccounts(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, acct := range accounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ComplianceArchivable(acct.Provider) || acct.AdminDisabled || acct.Status != "active" {
			continue
		}
		if _, err := w.SyncAccount(ctx, acct.ID, ""); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// SyncAccount performs an incremental delta sync for a single external linked account.
func (w *Worker) SyncAccount(ctx context.Context, linkedAccountID int64, folder string) (*SyncAccountResult, error) {
	acct, err := w.store.GetLinkedAccount(ctx, linkedAccountID)
	if err != nil {
		return nil, err
	}
	if ComplianceArchivable(acct.Provider) || acct.AdminDisabled || acct.Status != "active" {
		return nil, ErrAccountNotSyncable
	}

	tenantID := acct.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}

	cursorBefore, err := parseSyncCursor(acct.SyncCursorJSON)
	if err != nil {
		cursorBefore = SyncCursorState{}
	}
	cursorBeforeBytes, _ := json.Marshal(cursorBefore)

	startedAt := w.now().UTC()
	runID, err := w.store.CreateSyncRun(ctx, &ExternalSyncRun{
		TenantID:         tenantID,
		AccountProfileID: acct.AccountProfileID,
		LinkedAccountID:  acct.ID,
		Status:           syncRunStatusRunning,
		CursorBefore:     cursorBeforeBytes,
		StartedAt:        startedAt,
	})
	if err != nil {
		return nil, fmt.Errorf("create sync run: %w", err)
	}

	var (
		totalFetched  int
		totalUpserted int
		totalDeleted  int
		curState      = cursorBefore
	)

	finishErr := func(errCode string, cause error) (*SyncAccountResult, error) {
		afterBytes, _ := json.Marshal(curState)
		_ = w.store.FinishSyncRun(
			ctx, runID, tenantID, acct.AccountProfileID,
			syncRunStatusFailed, totalFetched, totalUpserted, totalDeleted,
			afterBytes, errCode, cause.Error(), w.now().UTC(),
		)
		return nil, cause
	}

	mailProv, err := w.resolveProvider(ctx, *acct)
	if err != nil {
		return finishErr("provider_resolve_failed", err)
	}
	if ComplianceArchivable(mailProv.ProviderKind()) {
		return finishErr("non_external_provider", ErrAccountNotSyncable)
	}

	windowDays := acct.SyncWindowDays
	if windowDays <= 0 {
		windowDays = w.defaultWindowDay
	}
	cutoff := w.now().UTC().Add(-time.Duration(windowDays) * 24 * time.Hour)

	for {
		if err := ctx.Err(); err != nil {
			return finishErr("context_canceled", err)
		}

		delta, err := mailProv.SyncDelta(ctx, provider.SyncDeltaRequest{
			LinkedAccountID: acct.ID,
			Address:         acct.EmailAddress,
			Folder:          folder,
			Cursor:          curState.Cursor,
			Limit:           w.batchLimit,
		})
		if err != nil {
			return finishErr("sync_delta_failed", err)
		}

		totalFetched += len(delta.Changes)
		nextSeq := curState.SyncSeq + 1

		var (
			upserts     []ExternalMessageRecord
			flagUpdates []FlagUpdate
			deletes     []string
		)

		for _, ch := range delta.Changes {
			switch ch.Kind {
			case provider.DeltaChangeUpsert:
				if ch.Message == nil {
					continue
				}
				msgTime := messageTimestamp(ch.Message)
				if msgTime != nil && msgTime.Before(cutoff) {
					continue
				}
				upserts = append(upserts, messageSummaryToRecord(tenantID, acct.AccountProfileID, acct.ID, ch.Message, nextSeq))
			case provider.DeltaChangeFlags:
				if ch.ID.ProviderNativeID == "" {
					continue
				}
				isUnread, isStarred := flagsToBool(ch.Flags)
				if ch.Message != nil {
					isUnread = !ch.Message.Read
					isStarred = ch.Message.Starred
				}
				flagUpdates = append(flagUpdates, FlagUpdate{
					ProviderNativeID: ch.ID.ProviderNativeID,
					IsUnread:         isUnread,
					IsStarred:        isStarred,
					SyncSeq:          nextSeq,
				})
			case provider.DeltaChangeDelete:
				if ch.ID.ProviderNativeID == "" {
					continue
				}
				deletes = append(deletes, ch.ID.ProviderNativeID)
			}
		}

		now := w.now().UTC()
		curState = SyncCursorState{
			Cursor:        delta.State.Cursor,
			SyncSeq:       nextSeq,
			UIDValidity:   delta.State.UIDValidity,
			HighestModSeq: delta.State.HighestModSeq,
			UpdatedAt:     now,
		}

		appliedSeq, err := w.store.ApplySyncBatch(ctx, SyncBatch{
			TenantID:         tenantID,
			AccountProfileID: acct.AccountProfileID,
			LinkedAccountID:  acct.ID,
			Upserts:          upserts,
			FlagUpdates:      flagUpdates,
			Deletes:          deletes,
			CursorState:      curState,
			LastSyncAt:       now,
		})
		if err != nil {
			return finishErr("apply_sync_batch_failed", err)
		}
		if appliedSeq > curState.SyncSeq {
			curState.SyncSeq = appliedSeq
		}

		if w.bodyCache != nil {
			for _, delID := range deletes {
				_ = w.bodyCache.Delete(ctx, acct.AccountProfileID, acct.ID, delID)
			}
		}

		totalUpserted += len(upserts)
		totalDeleted += len(deletes)

		if !delta.HasMore {
			break
		}
	}

	afterBytes, _ := json.Marshal(curState)
	if err := w.store.FinishSyncRun(
		ctx, runID, tenantID, acct.AccountProfileID,
		syncRunStatusSucceeded, totalFetched, totalUpserted, totalDeleted,
		afterBytes, "", "", w.now().UTC(),
	); err != nil {
		return nil, fmt.Errorf("finish sync run: %w", err)
	}

	return &SyncAccountResult{
		RunID:            runID,
		LinkedAccountID:  acct.ID,
		MessagesFetched:  totalFetched,
		MessagesUpserted: totalUpserted,
		MessagesDeleted:  totalDeleted,
		SyncSeq:          curState.SyncSeq,
		CursorAfter:      curState,
	}, nil
}

func parseSyncCursor(raw []byte) (SyncCursorState, error) {
	if len(raw) == 0 {
		return SyncCursorState{}, nil
	}
	var st SyncCursorState
	if err := json.Unmarshal(raw, &st); err != nil {
		return SyncCursorState{}, err
	}
	return st, nil
}

func messageTimestamp(msg *provider.MessageSummary) *time.Time {
	if msg == nil {
		return nil
	}
	if msg.Date != nil {
		t := msg.Date.UTC()
		return &t
	}
	if msg.InternalDate != nil {
		t := msg.InternalDate.UTC()
		return &t
	}
	return nil
}

func messageSummaryToRecord(tenantID, profileID, linkedAccountID int64, msg *provider.MessageSummary, syncSeq int64) ExternalMessageRecord {
	fromAddr := ""
	if len(msg.From) > 0 {
		fromAddr = formatAddress(msg.From[0])
	}
	toAddrs := make([]string, 0, len(msg.To))
	for _, a := range msg.To {
		if formatted := formatAddress(a); formatted != "" {
			toAddrs = append(toAddrs, formatted)
		}
	}
	labels := make([]string, len(msg.FolderLabels))
	copy(labels, msg.FolderLabels)

	return ExternalMessageRecord{
		TenantID:         tenantID,
		AccountProfileID: profileID,
		LinkedAccountID:  linkedAccountID,
		ProviderNativeID: msg.ID.ProviderNativeID,
		ThreadNativeID:   msg.ThreadID,
		FolderLabels:     labels,
		Subject:          msg.Subject,
		FromAddr:         fromAddr,
		ToAddrs:          toAddrs,
		Snippet:          msg.Snippet,
		SentAt:           messageTimestamp(msg),
		IsUnread:         !msg.Read,
		IsStarred:        msg.Starred,
		HasAttachments:   msg.HasAttachments,
		SyncSeq:          syncSeq,
	}
}

func formatAddress(a provider.Address) string {
	email := strings.TrimSpace(a.Email)
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return email
	}
	if email == "" {
		return name
	}
	return fmt.Sprintf("%s <%s>", name, email)
}

func flagsToBool(flags []string) (isUnread bool, isStarred bool) {
	seen := slices.ContainsFunc(flags, func(f string) bool {
		return strings.EqualFold(f, `\Seen`) || strings.EqualFold(f, "seen") || strings.EqualFold(f, "read")
	})
	starred := slices.ContainsFunc(flags, func(f string) bool {
		return strings.EqualFold(f, `\Flagged`) || strings.EqualFold(f, "flagged") || strings.EqualFold(f, "starred")
	})
	return !seen, starred
}

// PGStore implements SyncStore and UnifiedInboxStore against PostgreSQL 16
// using transaction-local RLS context settings.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore constructs a PostgreSQL-backed store for external sync and unified inbox.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func setLocalRLS(ctx context.Context, tx pgx.Tx, tenantID, profileID int64) error {
	if tenantID <= 0 {
		tenantID = 1
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if profileID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.profile_id', $1, true)`, strconv.FormatInt(profileID, 10)); err != nil {
			return err
		}
	}
	return nil
}

// GetLinkedAccount fetches a single linked_accounts row by ID.
func (s *PGStore) GetLinkedAccount(ctx context.Context, linkedAccountID int64) (*LinkedAccount, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, 1, 0); err != nil {
		return nil, err
	}

	var acct LinkedAccount
	var localMailboxID *int64
	err = tx.QueryRow(ctx, `
		SELECT id, tenant_id, account_profile_id, provider, email_address,
		       local_mailbox_id, sync_window_days, sync_cursor_json,
		       admin_disabled, status
		FROM mailbox.linked_accounts
		WHERE id = $1
	`, linkedAccountID).Scan(
		&acct.ID, &acct.TenantID, &acct.AccountProfileID, &acct.Provider, &acct.EmailAddress,
		&localMailboxID, &acct.SyncWindowDays, &acct.SyncCursorJSON,
		&acct.AdminDisabled, &acct.Status,
	)
	if err != nil {
		return nil, err
	}
	if localMailboxID != nil {
		acct.LocalMailboxID = *localMailboxID
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &acct, nil
}

// ListSyncableLinkedAccounts lists all active external linked accounts.
func (s *PGStore) ListSyncableLinkedAccounts(ctx context.Context) ([]LinkedAccount, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, 1, 0); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, tenant_id, account_profile_id, provider, email_address,
		       local_mailbox_id, sync_window_days, sync_cursor_json,
		       admin_disabled, status
		FROM mailbox.linked_accounts
		WHERE provider <> $1 AND status = 'active' AND admin_disabled = FALSE
		ORDER BY id ASC
	`, provider.ProviderKindLocalDovecot)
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

// CreateSyncRun inserts a running record into mailbox.external_sync_runs.
func (s *PGStore) CreateSyncRun(ctx context.Context, run *ExternalSyncRun) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, run.TenantID, run.AccountProfileID); err != nil {
		return 0, err
	}

	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO mailbox.external_sync_runs (
			tenant_id, account_profile_id, linked_account_id, status,
			cursor_before, started_at
		) VALUES ($1, $2, $3, $4, $5::jsonb, $6)
		RETURNING id
	`, run.TenantID, run.AccountProfileID, run.LinkedAccountID, run.Status, string(run.CursorBefore), run.StartedAt).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

// FinishSyncRun updates a completed or failed record in mailbox.external_sync_runs.
func (s *PGStore) FinishSyncRun(
	ctx context.Context,
	runID int64,
	tenantID, profileID int64,
	status string,
	fetched, upserted, deleted int,
	cursorAfter []byte,
	errCode, errMsg string,
	finishedAt time.Time,
) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, tenantID, profileID); err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `
		UPDATE mailbox.external_sync_runs
		SET status = $2,
		    messages_fetched = $3,
		    messages_upserted = $4,
		    messages_deleted = $5,
		    cursor_after = $6::jsonb,
		    error_code = NULLIF($7, ''),
		    error_message = NULLIF($8, ''),
		    finished_at = $9
		WHERE id = $1
	`, runID, status, fetched, upserted, deleted, string(cursorAfter), errCode, errMsg, finishedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ApplySyncBatch atomically persists indexed message upserts, flag updates,
// deletions, and the monotonic sync_cursor_json checkpoint.
func (s *PGStore) ApplySyncBatch(ctx context.Context, batch SyncBatch) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := setLocalRLS(ctx, tx, batch.TenantID, batch.AccountProfileID); err != nil {
		return 0, err
	}

	var curRaw []byte
	if err := tx.QueryRow(ctx, `
		SELECT sync_cursor_json
		FROM mailbox.linked_accounts
		WHERE id = $1 AND account_profile_id = $2
		FOR UPDATE
	`, batch.LinkedAccountID, batch.AccountProfileID).Scan(&curRaw); err != nil {
		return 0, err
	}

	prev, _ := parseSyncCursor(curRaw)
	seq := batch.CursorState.SyncSeq
	if seq <= prev.SyncSeq {
		seq = prev.SyncSeq + 1
	}
	state := batch.CursorState
	state.SyncSeq = seq

	for _, msg := range batch.Upserts {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mailbox.external_messages (
				tenant_id, account_profile_id, linked_account_id, provider_native_id,
				thread_native_id, folder_labels, subject, from_addr, to_addrs,
				snippet, sent_at, is_unread, is_starred, has_attachments, sync_seq, updated_at
			) VALUES (
				$1, $2, $3, $4,
				NULLIF($5, ''), $6, $7, $8, $9,
				$10, $11, $12, $13, $14, $15, now()
			)
			ON CONFLICT (linked_account_id, provider_native_id) DO UPDATE SET
				thread_native_id = EXCLUDED.thread_native_id,
				folder_labels    = EXCLUDED.folder_labels,
				subject          = EXCLUDED.subject,
				from_addr        = EXCLUDED.from_addr,
				to_addrs         = EXCLUDED.to_addrs,
				snippet          = EXCLUDED.snippet,
				sent_at          = EXCLUDED.sent_at,
				is_unread        = EXCLUDED.is_unread,
				is_starred       = EXCLUDED.is_starred,
				has_attachments  = EXCLUDED.has_attachments,
				sync_seq         = EXCLUDED.sync_seq,
				updated_at       = now()
		`,
			batch.TenantID, batch.AccountProfileID, batch.LinkedAccountID, msg.ProviderNativeID,
			msg.ThreadNativeID, msg.FolderLabels, msg.Subject, msg.FromAddr, msg.ToAddrs,
			msg.Snippet, msg.SentAt, msg.IsUnread, msg.IsStarred, msg.HasAttachments, seq,
		); err != nil {
			return 0, err
		}
	}

	for _, upd := range batch.FlagUpdates {
		if _, err := tx.Exec(ctx, `
			UPDATE mailbox.external_messages
			SET is_unread = $3, is_starred = $4, sync_seq = $5, updated_at = now()
			WHERE linked_account_id = $1 AND provider_native_id = $2
		`, batch.LinkedAccountID, upd.ProviderNativeID, upd.IsUnread, upd.IsStarred, seq); err != nil {
			return 0, err
		}
	}

	if len(batch.Deletes) > 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM mailbox.external_messages
			WHERE linked_account_id = $1 AND provider_native_id = ANY($2)
		`, batch.LinkedAccountID, batch.Deletes); err != nil {
			return 0, err
		}
	}

	cursorBytes, err := json.Marshal(state)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE mailbox.linked_accounts
		SET sync_cursor_json = $2::jsonb,
		    last_sync_at = $3,
		    last_error = NULL,
		    updated_at = now()
		WHERE id = $1
	`, batch.LinkedAccountID, string(cursorBytes), batch.LastSyncAt); err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return seq, nil
}
