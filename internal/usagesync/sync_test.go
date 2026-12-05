package usagesync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
)

func TestReadMaildirQuotaBytesFromSharedVolume(t *testing.T) {
	root := t.TempDir()
	maildir := filepath.Join(root, "mail", "mailboxes", "example.test", "alice")
	if err := os.MkdirAll(maildir, 0o755); err != nil {
		t.Fatal(err)
	}
	ledger := "1048576S,1000C\n4096 1\n2048 1\n-1024 -1\n"
	if err := os.WriteFile(filepath.Join(maildir, "maildirsize"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ReadMaildirQuotaBytes(root, "alice@example.test")
	if err != nil {
		t.Fatalf("ReadMaildirQuotaBytes: %v", err)
	}
	if got != 5120 {
		t.Fatalf("got %d bytes, want 5120", got)
	}

	// Reject path traversal / invalid identity.
	if _, err := ReadMaildirQuotaBytes(root, "../evil@example.test"); err == nil {
		t.Fatal("expected unsafe mailbox identity to fail")
	}

	// Verify ParseMaildirQuotaBytes directly.
	parsed, err := ParseMaildirQuotaBytes(strings.NewReader(ledger))
	if err != nil || parsed != 5120 {
		t.Fatalf("ParseMaildirQuotaBytes = (%d, %v), want (5120, nil)", parsed, err)
	}
}

func TestUsageSyncSchedulerRunsPeriodically(t *testing.T) {
	var runs atomic.Int32
	sched := &Scheduler{
		Interval: 15 * time.Millisecond,
		Clock:    time.Now,
		SyncFn: func(context.Context) (int, error) {
			runs.Add(1)
			return 2, nil
		},
	}
	stop := sched.Start(t.Context())
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if runs.Load() < 2 {
		t.Fatalf("expected Scheduler to run at least twice, got %d", runs.Load())
	}
}

type fakeUsageQuerier struct {
	store.Querier
	rows       []store.PlatformUsageMailboxesRow
	listScopes []isolation.ScopeContext
	recScopes  []isolation.ScopeContext
	recorded   []store.PlatformRecordMailboxUsageParams
}

func (f *fakeUsageQuerier) PlatformUsageMailboxes(ctx context.Context) ([]store.PlatformUsageMailboxesRow, error) {
	sc, _ := isolation.ScopeFromContext(ctx)
	f.listScopes = append(f.listScopes, sc)
	return f.rows, nil
}

func (f *fakeUsageQuerier) PlatformRecordMailboxUsage(ctx context.Context, arg store.PlatformRecordMailboxUsageParams) error {
	sc, _ := isolation.ScopeFromContext(ctx)
	f.recScopes = append(f.recScopes, sc)
	f.recorded = append(f.recorded, arg)
	return nil
}

func (f *fakeUsageQuerier) PlatformRecordMailboxUsageError(ctx context.Context, _ store.PlatformRecordMailboxUsageErrorParams) error {
	sc, _ := isolation.ScopeFromContext(ctx)
	f.recScopes = append(f.recScopes, sc)
	return nil
}

func TestSyncBindsPlatformScopeForPlatformUsageMailboxes(t *testing.T) {
	fake := &fakeUsageQuerier{
		rows: []store.PlatformUsageMailboxesRow{{ID: 42, TenantID: 7, Address: "alice@example.test"}},
	}
	n, err := syncWithQuerier(context.Background(), Options{
		SkipHoldCheck: true,
		MeasureMailbox: func(ctx context.Context, _, _ string) (int64, error) {
			sc, ok := isolation.ScopeFromContext(ctx)
			if !ok || sc.Scope != isolation.ScopePlatform {
				t.Fatalf("MeasureMailbox scope = (%+v, %v), want ScopePlatform", sc, ok)
			}
			return 1024, nil
		},
	}, fake)
	if err != nil {
		t.Fatalf("syncWithQuerier: %v", err)
	}
	if n != 1 {
		t.Fatalf("synced count = %d, want 1", n)
	}
	if len(fake.listScopes) != 1 || fake.listScopes[0].Scope != isolation.ScopePlatform {
		t.Fatalf("PlatformUsageMailboxes scopes = %+v, want [ScopePlatform]", fake.listScopes)
	}
	if len(fake.recScopes) != 1 || fake.recScopes[0].Scope != isolation.ScopePlatform {
		t.Fatalf("PlatformRecordMailboxUsage scopes = %+v, want [ScopePlatform]", fake.recScopes)
	}
	if len(fake.recorded) != 1 || fake.recorded[0].BytesUsed != 1024 || fake.recorded[0].ID != 42 || fake.recorded[0].TenantID != 7 {
		t.Fatalf("recorded usage = %+v, want 1024 bytes for tenant=7 id=42", fake.recorded)
	}
}

func TestDoveadmQuotaArgs(t *testing.T) {
	t.Setenv("URMAIL_RENDERED_CONFIG_DIR", "/srv/urmail/config")
	got := doveadmQuotaArgs("alice@example.test")
	want := []string{"-c", "/srv/urmail/config/dovecot/dovecot.conf", "-f", "json", "quota", "get", "-u", "alice@example.test"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("compose doveadmQuotaArgs = %v, want %v", got, want)
	}

	t.Setenv("URMAIL_RENDERED_CONFIG_DIR", "")
	gotHost := doveadmQuotaArgs("alice@example.test")
	wantHost := []string{"-f", "json", "quota", "get", "-u", "alice@example.test"}
	if strings.Join(gotHost, " ") != strings.Join(wantHost, " ") {
		t.Fatalf("host doveadmQuotaArgs = %v, want %v", gotHost, wantHost)
	}
}

func TestReadMaildirStorageBytesFallback(t *testing.T) {
	root := t.TempDir()

	// Missing Maildir directory (newly provisioned or purged deleted mailbox) returns 0, nil.
	gotMissing, err := ReadMaildirStorageBytes(root, "ghost@example.test")
	if err != nil {
		t.Fatalf("missing maildir returned err: %v", err)
	}
	if gotMissing != 0 {
		t.Fatalf("missing maildir got %d bytes, want 0", gotMissing)
	}

	// Maildir without maildirsize sums cur/new and .Folder/cur/new, ignoring tmp/ and dovecot indexes.
	maildir := filepath.Join(root, "mail", "mailboxes", "example.test", "noreply")
	for _, dir := range []string{
		filepath.Join(maildir, "cur"),
		filepath.Join(maildir, "new"),
		filepath.Join(maildir, "tmp"),
		filepath.Join(maildir, ".Sent", "cur"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(maildir, "cur", "1700000001.M123,S=1200,W=1230:2,S"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(maildir, "new", "plainmsg"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(maildir, ".Sent", "cur", "1700000002.M456,S=800:2,S"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(maildir, "tmp", "ignored-tmp"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(maildir, "dovecot.index.cache"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}

	gotFallback, err := ReadMaildirStorageBytes(root, "noreply@example.test")
	if err != nil {
		t.Fatalf("fallback ReadMaildirStorageBytes: %v", err)
	}
	if gotFallback != 2005 {
		t.Fatalf("fallback got %d bytes, want 2005", gotFallback)
	}

	// When maildirsize exists, ReadMaildirStorageBytes uses it.
	ledger := "1048576S,1000C\n4096 1\n"
	if err := os.WriteFile(filepath.Join(maildir, "maildirsize"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	gotLedger, err := ReadMaildirStorageBytes(root, "noreply@example.test")
	if err != nil {
		t.Fatalf("ledger ReadMaildirStorageBytes: %v", err)
	}
	if gotLedger != 4096 {
		t.Fatalf("ledger got %d bytes, want 4096", gotLedger)
	}

	// Path traversal and symlink maildirs are rejected.
	if _, err := ReadMaildirStorageBytes(root, "../evil@example.test"); err == nil {
		t.Fatal("expected traversal identity to fail")
	}
	symMaildir := filepath.Join(root, "mail", "mailboxes", "example.test", "sym")
	if err := os.Symlink(maildir, symMaildir); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMaildirStorageBytes(root, "sym@example.test"); err == nil {
		t.Fatal("expected symlink maildir to fail")
	}
}
