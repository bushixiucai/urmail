package extsync

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

func TestBodyCacheAEADAndNoPlaintextOnDisk(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheDir := t.TempDir()
	masterKeyPath := filepath.Join(t.TempDir(), "master.key")
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	if err := os.WriteFile(masterKeyPath, masterKey, 0o600); err != nil {
		t.Fatalf("write master.key: %v", err)
	}

	cache, err := NewBodyCache(BodyCacheConfig{
		BaseDir:       cacheDir,
		MasterKeyPath: masterKeyPath,
	})
	if err != nil {
		t.Fatalf("NewBodyCache: %v", err)
	}

	secretBody := []byte("CONFIDENTIAL-EXTMAIL-BODY-TOKEN-9f8e7d6c5b4a")
	if err := cache.Put(ctx, 101, 202, "<msg-1@gmail.com>", secretBody); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Verify disk file has no plaintext body.
	var foundFiles int
	err = filepath.WalkDir(cacheDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".enc") {
			return walkErr
		}
		foundFiles++
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, secretBody) {
			t.Fatalf("disk cache file %s contains plaintext body", path)
		}
		if bytes.Contains(raw, []byte("CONFIDENTIAL-EXTMAIL-BODY")) {
			t.Fatalf("disk cache file %s contains partial plaintext", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if foundFiles != 1 {
		t.Fatalf("expected 1 encrypted cache file, got %d", foundFiles)
	}

	got, err := cache.Get(ctx, 101, 202, "<msg-1@gmail.com>")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, secretBody) {
		t.Fatalf("Get mismatch: got %q, want %q", got, secretBody)
	}

	// Wrong profile/account must miss.
	if _, err := cache.Get(ctx, 999, 202, "<msg-1@gmail.com>"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("expected ErrCacheMiss for wrong profile, got %v", err)
	}

	// Delete removes entry.
	if err := cache.Delete(ctx, 101, 202, "<msg-1@gmail.com>"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := cache.Get(ctx, 101, 202, "<msg-1@gmail.com>"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("expected ErrCacheMiss after Delete, got %v", err)
	}
}

func TestBodyCacheTTLExpirationAndPurge(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	masterKey := bytes.Repeat([]byte{0x42}, 32)

	cache, err := NewBodyCache(BodyCacheConfig{
		BaseDir:   t.TempDir(),
		MasterKey: masterKey,
		TTL:       14 * 24 * time.Hour,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewBodyCache: %v", err)
	}

	if err := cache.Put(ctx, 1, 10, "msg-old", []byte("old-body")); err != nil {
		t.Fatalf("Put msg-old: %v", err)
	}

	// Advance 10 days: still valid.
	now = now.Add(10 * 24 * time.Hour)
	if err := cache.Put(ctx, 1, 10, "msg-fresh", []byte("fresh-body")); err != nil {
		t.Fatalf("Put msg-fresh: %v", err)
	}
	if _, err := cache.Get(ctx, 1, 10, "msg-old"); err != nil {
		t.Fatalf("expected msg-old valid at day 10, got %v", err)
	}

	// Advance another 5 days (total 15 days for msg-old, 5 days for msg-fresh).
	now = now.Add(5 * 24 * time.Hour)
	purged, err := cache.PurgeExpired(ctx)
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if purged != 1 {
		t.Fatalf("expected 1 purged entry, got %d", purged)
	}

	if _, err := cache.Get(ctx, 1, 10, "msg-old"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("expected ErrCacheMiss for expired msg-old, got %v", err)
	}
	if got, err := cache.Get(ctx, 1, 10, "msg-fresh"); err != nil || string(got) != "fresh-body" {
		t.Fatalf("expected msg-fresh to remain, got %q, err=%v", got, err)
	}
}

func TestBodyCacheMaxBytesLRUEviction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	masterKey := bytes.Repeat([]byte{0x7a}, 32)

	// Each payload is 100 bytes; header(13)+nonce(12)+tag(16)+payload(100) = 141 bytes.
	// MaxBytes = 320 allows 2 entries (282 bytes) but not 3 (423 bytes).
	cache, err := NewBodyCache(BodyCacheConfig{
		BaseDir:   t.TempDir(),
		MasterKey: masterKey,
		TTL:       14 * 24 * time.Hour,
		MaxBytes:  320,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewBodyCache: %v", err)
	}

	payload := bytes.Repeat([]byte("A"), 100)
	if err := cache.Put(ctx, 1, 1, "m1", payload); err != nil {
		t.Fatalf("Put m1: %v", err)
	}
	now = now.Add(1 * time.Minute)
	if err := cache.Put(ctx, 1, 1, "m2", payload); err != nil {
		t.Fatalf("Put m2: %v", err)
	}

	// Access m1 so m2 becomes the least-recently-used entry.
	now = now.Add(1 * time.Minute)
	if _, err := cache.Get(ctx, 1, 1, "m1"); err != nil {
		t.Fatalf("Get m1: %v", err)
	}

	// Inserting m3 must evict m2 (LRU), keeping m1 and m3.
	now = now.Add(1 * time.Minute)
	if err := cache.Put(ctx, 1, 1, "m3", payload); err != nil {
		t.Fatalf("Put m3: %v", err)
	}

	if _, err := cache.Get(ctx, 1, 1, "m2"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("expected m2 to be LRU-evicted, got err=%v", err)
	}
	if _, err := cache.Get(ctx, 1, 1, "m1"); err != nil {
		t.Fatalf("expected m1 to remain cached, got %v", err)
	}
	if _, err := cache.Get(ctx, 1, 1, "m3"); err != nil {
		t.Fatalf("expected m3 to remain cached, got %v", err)
	}
}

func TestComplianceArchivableGate(t *testing.T) {
	t.Parallel()

	if !ComplianceArchivable(provider.ProviderKindLocalDovecot) {
		t.Fatalf("expected local_dovecot to be compliance archivable")
	}
	for _, extKind := range []string{
		provider.ProviderKindGmail,
		provider.ProviderKindMSGraph,
		provider.ProviderKindGenericIMAPSMTP,
		"",
		"custom_external",
	} {
		if ComplianceArchivable(extKind) {
			t.Fatalf("expected external provider %q to be excluded from compliance archiving", extKind)
		}
	}
}

func TestWorkerSyncWindowAndMonotonicSeq(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	store := newMemorySyncStore()
	store.accounts[10] = LinkedAccount{
		ID:               10,
		TenantID:         1,
		AccountProfileID: 7,
		Provider:         provider.ProviderKindGmail,
		EmailAddress:     "alice@gmail.com",
		SyncWindowDays:   90,
		Status:           "active",
	}
	store.accounts[11] = LinkedAccount{
		ID:               11,
		TenantID:         1,
		AccountProfileID: 7,
		Provider:         provider.ProviderKindLocalDovecot,
		EmailAddress:     "alice@example.com",
		LocalMailboxID:   55,
		Status:           "active",
	}

	withinWindow := now.Add(-10 * 24 * time.Hour)
	tooOld := now.Add(-120 * 24 * time.Hour)

	mockExtProv := &mockDeltaProvider{
		kind: provider.ProviderKindGmail,
		pages: []provider.SyncDeltaResult{
			{
				State: provider.SyncState{Cursor: "hist-100"},
				Changes: []provider.DeltaChange{
					{
						Kind: provider.DeltaChangeUpsert,
						ID:   provider.CanonicalMessageID{LinkedAccountID: 10, ProviderNativeID: "ext-recent"},
						Message: &provider.MessageSummary{
							ID:           provider.CanonicalMessageID{LinkedAccountID: 10, ProviderNativeID: "ext-recent"},
							FolderLabels: []string{"INBOX"},
							Subject:      "Recent external mail",
							From:         []provider.Address{{Email: "bob@partner.io"}},
							Snippet:      "hello within 90d",
							Date:         &withinWindow,
						},
					},
					{
						Kind: provider.DeltaChangeUpsert,
						ID:   provider.CanonicalMessageID{LinkedAccountID: 10, ProviderNativeID: "ext-old"},
						Message: &provider.MessageSummary{
							ID:           provider.CanonicalMessageID{LinkedAccountID: 10, ProviderNativeID: "ext-old"},
							FolderLabels: []string{"INBOX"},
							Subject:      "Expired 120d mail",
							From:         []provider.Address{{Email: "old@partner.io"}},
							Snippet:      "should be filtered out",
							Date:         &tooOld,
						},
					},
				},
				HasMore: false,
			},
		},
	}

	cache, err := NewBodyCache(BodyCacheConfig{
		BaseDir:   t.TempDir(),
		MasterKey: bytes.Repeat([]byte{0x11}, 32),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewBodyCache: %v", err)
	}

	worker, err := NewWorker(WorkerConfig{
		Store: store,
		ResolveProvider: func(_ context.Context, acct LinkedAccount) (provider.MailProvider, error) {
			if acct.ID == 10 {
				return mockExtProv, nil
			}
			return &mockDeltaProvider{kind: acct.Provider}, nil
		},
		BodyCache: cache,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	// Local Dovecot account must not be synced by external worker.
	if _, err := worker.SyncAccount(ctx, 11, "INBOX"); !errors.Is(err, ErrAccountNotSyncable) {
		t.Fatalf("expected ErrAccountNotSyncable for local_dovecot, got %v", err)
	}

	// First sync run: only ext-recent is indexed; sync_seq == 1.
	res1, err := worker.SyncAccount(ctx, 10, "INBOX")
	if err != nil {
		t.Fatalf("SyncAccount run1: %v", err)
	}
	if res1.MessagesFetched != 2 || res1.MessagesUpserted != 1 || res1.SyncSeq != 1 {
		t.Fatalf("unexpected run1 result: %+v", res1)
	}
	if _, ok := store.messages[msgKey(10, "ext-old")]; ok {
		t.Fatalf("expected ext-old (>90d) to be excluded from external_messages")
	}
	if _, ok := store.messages[msgKey(10, "ext-recent")]; !ok {
		t.Fatalf("expected ext-recent to be indexed in external_messages")
	}

	// Seed body cache for ext-recent, then delete ext-recent in run2.
	if err := cache.Put(ctx, 7, 10, "ext-recent", []byte("cached-body")); err != nil {
		t.Fatalf("cache.Put: %v", err)
	}
	mockExtProv.idx = 0
	mockExtProv.pages = []provider.SyncDeltaResult{
		{
			State: provider.SyncState{Cursor: "hist-101"},
			Changes: []provider.DeltaChange{
				{
					Kind: provider.DeltaChangeDelete,
					ID:   provider.CanonicalMessageID{LinkedAccountID: 10, ProviderNativeID: "ext-recent"},
				},
			},
			HasMore: false,
		},
	}

	res2, err := worker.SyncAccount(ctx, 10, "INBOX")
	if err != nil {
		t.Fatalf("SyncAccount run2: %v", err)
	}
	if res2.MessagesDeleted != 1 || res2.SyncSeq != 2 {
		t.Fatalf("unexpected run2 result: %+v", res2)
	}
	if _, ok := store.messages[msgKey(10, "ext-recent")]; ok {
		t.Fatalf("expected ext-recent to be deleted from external_messages")
	}
	if _, err := cache.Get(ctx, 7, 10, "ext-recent"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("expected body cache entry to be purged on delete, got %v", err)
	}

	// Verify cursor JSON & sync runs persisted.
	cur, err := parseSyncCursor(store.accounts[10].SyncCursorJSON)
	if err != nil {
		t.Fatalf("parseSyncCursor: %v", err)
	}
	if cur.SyncSeq != 2 || cur.Cursor != "hist-101" {
		t.Fatalf("unexpected persisted cursor: %+v", cur)
	}
	if len(store.runs) != 2 || store.runs[1].Status != syncRunStatusSucceeded {
		t.Fatalf("unexpected sync runs: %+v", store.runs)
	}
}

func TestUnifiedInboxMergeSortAndProfileIsolation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	t1 := base.Add(-1 * time.Minute)
	t2 := base.Add(-2 * time.Minute)
	t3 := base.Add(-3 * time.Minute)
	t4 := base.Add(-4 * time.Minute)

	store := newMemorySyncStore()
	// Profile 100 owns local account 1 and external account 2.
	store.accounts[1] = LinkedAccount{
		ID:               1,
		TenantID:         1,
		AccountProfileID: 100,
		Provider:         provider.ProviderKindLocalDovecot,
		EmailAddress:     "u1@urmail.cn",
		LocalMailboxID:   1001,
		Status:           "active",
	}
	store.accounts[2] = LinkedAccount{
		ID:               2,
		TenantID:         1,
		AccountProfileID: 100,
		Provider:         provider.ProviderKindGmail,
		EmailAddress:     "u1@gmail.com",
		Status:           "active",
	}
	// Profile 200 owns local account 3 and external account 4.
	store.accounts[3] = LinkedAccount{
		ID:               3,
		TenantID:         1,
		AccountProfileID: 200,
		Provider:         provider.ProviderKindLocalDovecot,
		EmailAddress:     "u2@urmail.cn",
		LocalMailboxID:   2001,
		Status:           "active",
	}
	store.accounts[4] = LinkedAccount{
		ID:               4,
		TenantID:         1,
		AccountProfileID: 200,
		Provider:         provider.ProviderKindMSGraph,
		EmailAddress:     "u2@outlook.com",
		Status:           "active",
	}

	store.messages[msgKey(2, "g-1")] = ExternalMessageRecord{
		TenantID:         1,
		AccountProfileID: 100,
		LinkedAccountID:  2,
		ProviderNativeID: "g-1",
		FolderLabels:     []string{"INBOX"},
		Subject:          "Invoice from Gmail",
		FromAddr:         "billing@vendor.com",
		Snippet:          "invoice attached",
		SentAt:           &t1, // newest
	}
	store.messages[msgKey(2, "g-3")] = ExternalMessageRecord{
		TenantID:         1,
		AccountProfileID: 100,
		LinkedAccountID:  2,
		ProviderNativeID: "g-3",
		FolderLabels:     []string{"INBOX"},
		Subject:          "Weekly digest",
		FromAddr:         "news@digest.com",
		Snippet:          "summary",
		SentAt:           &t3,
	}
	store.messages[msgKey(4, "ms-secret")] = ExternalMessageRecord{
		TenantID:         1,
		AccountProfileID: 200,
		LinkedAccountID:  4,
		ProviderNativeID: "ms-secret",
		FolderLabels:     []string{"INBOX"},
		Subject:          "Profile 200 Secret Invoice",
		FromAddr:         "ceo@other.com",
		Snippet:          "confidential",
		SentAt:           &base,
	}

	localProv := &mockLocalListProvider{
		byMailbox: map[int64][]provider.MessageSummary{
			1001: {
				{
					ID:           provider.CanonicalMessageID{ProviderNativeID: "loc-2"},
					FolderLabels: []string{"INBOX"},
					Subject:      "Local Invoice",
					From:         []provider.Address{{Email: "local@urmail.cn"}},
					Date:         &t2,
				},
				{
					ID:           provider.CanonicalMessageID{ProviderNativeID: "loc-4"},
					FolderLabels: []string{"INBOX"},
					Subject:      "Old Local Note",
					From:         []provider.Address{{Email: "peer@urmail.cn"}},
					Date:         &t4,
				},
			},
			2001: {
				{
					ID:           provider.CanonicalMessageID{ProviderNativeID: "loc-p200"},
					FolderLabels: []string{"INBOX"},
					Subject:      "Profile 200 Local Invoice",
					Date:         &base,
				},
			},
		},
	}

	ui, err := NewUnifiedInbox(store, localProv)
	if err != nil {
		t.Fatalf("NewUnifiedInbox: %v", err)
	}

	// Missing AccountProfileID must fail closed.
	if _, err := ui.Query(ctx, UnifiedInboxRequest{}); !errors.Is(err, provider.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized when AccountProfileID=0, got %v", err)
	}

	// Full merge sort descending: g-1 (t1), loc-2 (t2), g-3 (t3), loc-4 (t4).
	page1, err := ui.Query(ctx, UnifiedInboxRequest{
		AccountProfileID: 100,
		Limit:            2,
		Offset:           0,
	})
	if err != nil {
		t.Fatalf("Query page1: %v", err)
	}
	if page1.Total != 4 || !page1.HasMore || len(page1.Messages) != 2 {
		t.Fatalf("unexpected page1 meta: total=%d hasMore=%v len=%d", page1.Total, page1.HasMore, len(page1.Messages))
	}
	if page1.Messages[0].ID.ProviderNativeID != "g-1" || page1.Messages[1].ID.ProviderNativeID != "loc-2" {
		t.Fatalf("unexpected page1 order: %v, %v", page1.Messages[0].ID, page1.Messages[1].ID)
	}

	page2, err := ui.Query(ctx, UnifiedInboxRequest{
		AccountProfileID: 100,
		Limit:            2,
		Offset:           2,
	})
	if err != nil {
		t.Fatalf("Query page2: %v", err)
	}
	if page2.Total != 4 || page2.HasMore || len(page2.Messages) != 2 {
		t.Fatalf("unexpected page2 meta: total=%d hasMore=%v len=%d", page2.Total, page2.HasMore, len(page2.Messages))
	}
	if page2.Messages[0].ID.ProviderNativeID != "g-3" || page2.Messages[1].ID.ProviderNativeID != "loc-4" {
		t.Fatalf("unexpected page2 order: %v, %v", page2.Messages[0].ID, page2.Messages[1].ID)
	}

	// Search across local + external, AND attempt to pass Profile 200's account IDs (3, 4).
	searchRes, err := ui.Query(ctx, UnifiedInboxRequest{
		AccountProfileID: 100,
		Query:            "invoice",
		LinkedAccountIDs: []int64{1, 2, 3, 4},
	})
	if err != nil {
		t.Fatalf("Query search: %v", err)
	}
	if searchRes.Total != 2 || len(searchRes.Messages) != 2 {
		t.Fatalf("expected 2 profile-100 invoice matches, got total=%d len=%d", searchRes.Total, len(searchRes.Messages))
	}
	for _, m := range searchRes.Messages {
		if m.AccountProfileID != 100 {
			t.Fatalf("cross-profile leak detected: %+v", m)
		}
	}

	// Passing ONLY Profile 200's linked account IDs under Profile 100 yields 0 results.
	isolatedRes, err := ui.Query(ctx, UnifiedInboxRequest{
		AccountProfileID: 100,
		LinkedAccountIDs: []int64{3, 4},
	})
	if err != nil {
		t.Fatalf("Query isolated: %v", err)
	}
	if isolatedRes.Total != 0 || len(isolatedRes.Messages) != 0 {
		t.Fatalf("expected 0 results when requesting other profile's linked accounts, got %d", len(isolatedRes.Messages))
	}
}

// --- Test Doubles ---

type msgMapKey struct {
	linkedAccountID int64
	nativeID        string
}

func msgKey(linkedAccountID int64, nativeID string) msgMapKey {
	return msgMapKey{linkedAccountID: linkedAccountID, nativeID: nativeID}
}

type memorySyncStore struct {
	mu       sync.Mutex
	accounts map[int64]LinkedAccount
	messages map[msgMapKey]ExternalMessageRecord
	runs     []ExternalSyncRun
}

func newMemorySyncStore() *memorySyncStore {
	return &memorySyncStore{
		accounts: make(map[int64]LinkedAccount),
		messages: make(map[msgMapKey]ExternalMessageRecord),
	}
}

func (m *memorySyncStore) GetLinkedAccount(_ context.Context, id int64) (*LinkedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acct, ok := m.accounts[id]
	if !ok {
		return nil, provider.ErrNotFound
	}
	cp := acct
	return &cp, nil
}

func (m *memorySyncStore) ListSyncableLinkedAccounts(_ context.Context) ([]LinkedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []LinkedAccount
	for _, acct := range m.accounts {
		if !ComplianceArchivable(acct.Provider) && acct.Status == "active" && !acct.AdminDisabled {
			out = append(out, acct)
		}
	}
	return out, nil
}

func (m *memorySyncStore) CreateSyncRun(_ context.Context, run *ExternalSyncRun) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *run
	cp.ID = int64(len(m.runs) + 1)
	m.runs = append(m.runs, cp)
	return cp.ID, nil
}

func (m *memorySyncStore) FinishSyncRun(
	_ context.Context,
	runID int64,
	_, _ int64,
	status string,
	fetched, upserted, deleted int,
	cursorAfter []byte,
	errCode, errMsg string,
	finishedAt time.Time,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs {
		if m.runs[i].ID == runID {
			m.runs[i].Status = status
			m.runs[i].MessagesFetched = fetched
			m.runs[i].MessagesUpserted = upserted
			m.runs[i].MessagesDeleted = deleted
			m.runs[i].CursorAfter = cursorAfter
			m.runs[i].ErrorCode = errCode
			m.runs[i].ErrorMessage = errMsg
			m.runs[i].FinishedAt = &finishedAt
			return nil
		}
	}
	return provider.ErrNotFound
}

func (m *memorySyncStore) ApplySyncBatch(_ context.Context, batch SyncBatch) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acct, ok := m.accounts[batch.LinkedAccountID]
	if !ok {
		return 0, provider.ErrNotFound
	}
	prev, _ := parseSyncCursor(acct.SyncCursorJSON)
	seq := batch.CursorState.SyncSeq
	if seq <= prev.SyncSeq {
		seq = prev.SyncSeq + 1
	}
	for _, msg := range batch.Upserts {
		msg.SyncSeq = seq
		m.messages[msgKey(batch.LinkedAccountID, msg.ProviderNativeID)] = msg
	}
	for _, upd := range batch.FlagUpdates {
		k := msgKey(batch.LinkedAccountID, upd.ProviderNativeID)
		if rec, exists := m.messages[k]; exists {
			rec.IsUnread = upd.IsUnread
			rec.IsStarred = upd.IsStarred
			rec.SyncSeq = seq
			m.messages[k] = rec
		}
	}
	for _, delID := range batch.Deletes {
		delete(m.messages, msgKey(batch.LinkedAccountID, delID))
	}
	st := batch.CursorState
	st.SyncSeq = seq
	raw, _ := json.Marshal(st)
	acct.SyncCursorJSON = raw
	m.accounts[batch.LinkedAccountID] = acct
	return seq, nil
}

func (m *memorySyncStore) ListProfileLinkedAccounts(_ context.Context, tenantID, profileID int64) ([]LinkedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []LinkedAccount
	for _, acct := range m.accounts {
		if acct.TenantID == tenantID && acct.AccountProfileID == profileID {
			out = append(out, acct)
		}
	}
	return out, nil
}

func (m *memorySyncStore) QueryExternalMessages(_ context.Context, q ExternalMessagesQuery) (*ExternalMessagesPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched []ExternalMessageRecord
	needle := strings.ToLower(q.Query)
	for _, rec := range m.messages {
		if rec.TenantID != q.TenantID || rec.AccountProfileID != q.AccountProfileID {
			continue
		}
		if len(q.LinkedAccountIDs) > 0 && !slices.Contains(q.LinkedAccountIDs, rec.LinkedAccountID) {
			continue
		}
		if q.Folder != "" && q.Folder != "*" && !slices.Contains(rec.FolderLabels, q.Folder) {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(rec.Subject), needle) &&
			!strings.Contains(strings.ToLower(rec.FromAddr), needle) &&
			!strings.Contains(strings.ToLower(rec.Snippet), needle) {
			continue
		}
		matched = append(matched, rec)
	}
	return &ExternalMessagesPage{
		Messages: matched,
		Total:    len(matched),
	}, nil
}

type mockDeltaProvider struct {
	kind  string
	pages []provider.SyncDeltaResult
	idx   int
}

func (p *mockDeltaProvider) ProviderKind() string { return p.kind }
func (p *mockDeltaProvider) ListFolders(context.Context, provider.ListFoldersRequest) ([]provider.Folder, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) ListMessages(context.Context, provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) GetMessage(context.Context, provider.GetMessageRequest) (*provider.MessageDetail, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) GetAttachment(context.Context, provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) SetFlags(context.Context, provider.SetFlagsRequest) error {
	return provider.ErrUnsupported
}
func (p *mockDeltaProvider) MoveMessages(context.Context, provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) DeleteMessages(context.Context, provider.DeleteMessagesRequest) error {
	return provider.ErrUnsupported
}
func (p *mockDeltaProvider) SendMessage(context.Context, provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) SyncState(context.Context, provider.SyncStateRequest) (*provider.SyncState, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockDeltaProvider) SyncDelta(context.Context, provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	if p.idx >= len(p.pages) {
		return &provider.SyncDeltaResult{}, nil
	}
	res := p.pages[p.idx]
	p.idx++
	return &res, nil
}

type mockLocalListProvider struct {
	byMailbox map[int64][]provider.MessageSummary
}

func (p *mockLocalListProvider) ProviderKind() string { return provider.ProviderKindLocalDovecot }
func (p *mockLocalListProvider) ListFolders(context.Context, provider.ListFoldersRequest) ([]provider.Folder, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) ListMessages(_ context.Context, req provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	all := p.byMailbox[req.MailboxID]
	needle := strings.ToLower(req.Query)
	var filtered []provider.MessageSummary
	for _, m := range all {
		if req.Folder != "" && req.Folder != "*" && !slices.Contains(m.FolderLabels, req.Folder) {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(m.Subject), needle) &&
			!strings.Contains(strings.ToLower(m.Snippet), needle) {
			continue
		}
		filtered = append(filtered, m)
	}
	return &provider.ListMessagesResult{
		Messages: filtered,
		Total:    len(filtered),
	}, nil
}
func (p *mockLocalListProvider) GetMessage(context.Context, provider.GetMessageRequest) (*provider.MessageDetail, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) GetAttachment(context.Context, provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) SetFlags(context.Context, provider.SetFlagsRequest) error {
	return provider.ErrUnsupported
}
func (p *mockLocalListProvider) MoveMessages(context.Context, provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) DeleteMessages(context.Context, provider.DeleteMessagesRequest) error {
	return provider.ErrUnsupported
}
func (p *mockLocalListProvider) SendMessage(context.Context, provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) SyncState(context.Context, provider.SyncStateRequest) (*provider.SyncState, error) {
	return nil, provider.ErrUnsupported
}
func (p *mockLocalListProvider) SyncDelta(context.Context, provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	return nil, provider.ErrUnsupported
}
