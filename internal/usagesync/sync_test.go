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
	scoped := isolation.WrapQuerier(nil, fake)

	// Without ScopePlatform, the S3 scoped querier rejects PlatformUsageMailboxes.
	if _, err := scoped.PlatformUsageMailboxes(context.Background()); err == nil {
		t.Fatal("expected PlatformUsageMailboxes without ScopePlatform to fail S3 scope check")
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
	}, scoped)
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
