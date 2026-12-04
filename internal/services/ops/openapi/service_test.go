package openapi

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type memStore struct {
	mu         sync.Mutex
	nextID     int64
	health     HealthAndQueues
	backups    map[int64]BackupJob
	alerts     []Alert
	migrations map[int64]MigrationJob
}

func newMemStore() *memStore {
	return &memStore{
		health: HealthAndQueues{
			Status: "healthy",
			Components: []ComponentHealth{
				{Name: "postgres", Status: "healthy", LatencyMS: 2},
				{Name: "postfix", Status: "healthy", LatencyMS: 4},
			},
			Queues: []QueueMetrics{
				{Name: "outbound", Depth: 12, InFlight: 3, Failed: 0, OldestAgeSeconds: 5},
			},
		},
		backups:    make(map[int64]BackupJob),
		migrations: make(map[int64]MigrationJob),
	}
}

func (m *memStore) allocID() int64 {
	m.nextID++
	return m.nextID
}

func (m *memStore) GetHealthAndQueues(_ context.Context) (HealthAndQueues, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.health, nil
}

func (m *memStore) CreateBackup(_ context.Context, job BackupJob) (BackupJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job.ID = m.allocID()
	m.backups[job.ID] = job
	return job, nil
}

func (m *memStore) GetBackup(_ context.Context, backupID int64) (BackupJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.backups[backupID]
	if !ok {
		return BackupJob{}, ErrNotFound
	}
	return job, nil
}

func (m *memStore) ListAlerts(_ context.Context, tenantID *int64, severity AlertSeverity, afterID int64, limit int) ([]Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Alert
	for _, a := range m.alerts {
		if a.ID <= afterID {
			continue
		}
		if tenantID != nil {
			if a.TenantID == nil || *a.TenantID != *tenantID {
				continue
			}
		}
		if severity != "" && a.Severity != severity {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) CreateMigrationJob(_ context.Context, job MigrationJob) (MigrationJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job.ID = m.allocID()
	m.migrations[job.ID] = job
	return job, nil
}

func (m *memStore) GetMigrationJob(_ context.Context, tenantID, jobID int64) (MigrationJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.migrations[jobID]
	if !ok || job.TenantID != tenantID {
		return MigrationJob{}, ErrNotFound
	}
	return job, nil
}

func (m *memStore) UpdateMigrationJobStatus(_ context.Context, tenantID, jobID int64, status MigrationStatus, now time.Time) (MigrationJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.migrations[jobID]
	if !ok || job.TenantID != tenantID {
		return MigrationJob{}, ErrNotFound
	}
	job.Status = status
	job.UpdatedAt = now
	if status == MigrationStatusCompleted || status == MigrationStatusFailed || status == MigrationStatusCancelled {
		t := now
		job.CompletedAt = &t
	}
	m.migrations[jobID] = job
	return job, nil
}

func fixedClock() func() time.Time {
	t := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	return func() time.Time { return t }
}

func platformAdminPrincipal() principal.Principal {
	return principal.Principal{
		UserID:   1,
		Role:     principal.RolePlatformAdmin,
		Scopes:   []string{ScopeOpsRead, ScopeOpsWrite},
		AuthType: principal.AuthTypeAPIKey,
	}
}

func tenantPrincipal(tenantID, userID int64, scopes ...string) principal.Principal {
	return principal.Principal{
		TenantID: tenantID,
		UserID:   userID,
		Role:     "admin",
		Scopes:   scopes,
		AuthType: principal.AuthTypeAPIKey,
	}
}

func TestPlatformOnlyEnforcementOnOpsEndpoints(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	svc, err := New(store, fixedClock())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tenantAdmin := tenantPrincipal(10, 20, ScopeOpsRead, ScopeOpsWrite)

	if _, err := svc.GetHealthAndQueues(ctx, tenantAdmin); !errors.Is(err, principal.ErrPlatformRequired) {
		t.Fatalf("GetHealthAndQueues tenant err = %v, want ErrPlatformRequired", err)
	}
	if _, err := svc.TriggerBackup(ctx, tenantAdmin, TriggerBackupInput{Target: "full"}); !errors.Is(err, principal.ErrPlatformRequired) {
		t.Fatalf("TriggerBackup tenant err = %v, want ErrPlatformRequired", err)
	}
	if _, err := svc.GetBackupStatus(ctx, tenantAdmin, 1); !errors.Is(err, principal.ErrPlatformRequired) {
		t.Fatalf("GetBackupStatus tenant err = %v, want ErrPlatformRequired", err)
	}

	// Platform admin without required scope is rejected.
	platformNoScope := principal.Principal{
		UserID: 1,
		Role:   principal.RolePlatformAdmin,
		Scopes: []string{ScopeOpsRead},
	}
	if _, err := svc.TriggerBackup(ctx, platformNoScope, TriggerBackupInput{Target: "db"}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("TriggerBackup missing scope err = %v, want ErrForbiddenScope", err)
	}

	// Platform admin with proper scopes succeeds.
	plat := platformAdminPrincipal()
	hq, err := svc.GetHealthAndQueues(ctx, plat)
	if err != nil {
		t.Fatalf("GetHealthAndQueues platform: %v", err)
	}
	if hq.Status != "healthy" || len(hq.Queues) != 1 {
		t.Fatalf("unexpected health payload: %+v", hq)
	}

	backup, err := svc.TriggerBackup(ctx, plat, TriggerBackupInput{Target: "db", Notes: "nightly"})
	if err != nil {
		t.Fatalf("TriggerBackup platform: %v", err)
	}
	if backup.Status != BackupStatusPending || backup.Target != "db" {
		t.Fatalf("unexpected backup: %+v", backup)
	}

	gotBackup, err := svc.GetBackupStatus(ctx, plat, backup.ID)
	if err != nil {
		t.Fatalf("GetBackupStatus platform: %v", err)
	}
	if gotBackup.ID != backup.ID || gotBackup.Notes != "nightly" {
		t.Fatalf("unexpected GetBackupStatus: %+v", gotBackup)
	}
}

func TestListAlertsScopingAndPagination(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	t1 := int64(1)
	t2 := int64(2)
	store.alerts = []Alert{
		{ID: 1, TenantID: nil, Severity: AlertSeverityCritical, Code: "DISK_FULL", Message: "platform disk high"},
		{ID: 2, TenantID: &t1, Severity: AlertSeverityWarning, Code: "QUOTA_80", Message: "tenant 1 quota 80%"},
		{ID: 3, TenantID: &t1, Severity: AlertSeverityInfo, Code: "DNS_OK", Message: "tenant 1 dns ok"},
		{ID: 4, TenantID: &t2, Severity: AlertSeverityCritical, Code: "BOUNCE_SPIKE", Message: "tenant 2 bounce"},
	}
	svc, err := New(store, fixedClock())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Tenant 1 cannot query tenant 2's alerts.
	p1 := tenantPrincipal(1, 100, ScopeOpsRead)
	if _, err := svc.ListAlerts(ctx, p1, ListAlertsFilter{TenantID: &t2}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("cross-tenant ListAlerts err = %v, want ErrTenantMismatch", err)
	}

	// Tenant 1 sees only tenant 1 alerts, paginated 1 per page.
	page1, err := svc.ListAlerts(ctx, p1, ListAlertsFilter{Limit: 1})
	if err != nil {
		t.Fatalf("ListAlerts page1: %v", err)
	}
	if len(page1.Items) != 1 || page1.Items[0].ID != 2 || !page1.PageInfo.HasMore || page1.PageInfo.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	page2, err := svc.ListAlerts(ctx, p1, ListAlertsFilter{Cursor: page1.PageInfo.NextCursor, Limit: 1})
	if err != nil {
		t.Fatalf("ListAlerts page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].ID != 3 || page2.PageInfo.HasMore {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	// Platform admin sees all alerts including platform-wide ones.
	platPage, err := svc.ListAlerts(ctx, platformAdminPrincipal(), ListAlertsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListAlerts platform: %v", err)
	}
	if len(platPage.Items) != 4 {
		t.Fatalf("platform alert count = %d, want 4", len(platPage.Items))
	}
}

func TestMigrationJobTenantIsolationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	svc, err := New(store, fixedClock())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t1Write := tenantPrincipal(1, 10, ScopeMigrationsRead, ScopeMigrationsWrite)
	t2Write := tenantPrincipal(2, 20, ScopeMigrationsRead, ScopeMigrationsWrite)
	t1ReadOnly := tenantPrincipal(1, 11, ScopeMigrationsRead)

	// Missing write scope.
	if _, err := svc.CreateMigrationJob(ctx, t1ReadOnly, CreateMigrationJobInput{
		Kind:      MigrationKindMail,
		Direction: MigrationDirectionImport,
		SourceURI: "imaps://legacy.example.com",
	}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("CreateMigrationJob read-only err = %v, want ErrForbiddenScope", err)
	}

	// Cross-tenant creation rejected.
	if _, err := svc.CreateMigrationJob(ctx, t1Write, CreateMigrationJobInput{
		TenantID:  2,
		Kind:      MigrationKindContacts,
		Direction: MigrationDirectionExport,
		TargetURI: "s3://bucket/contacts.vcf",
	}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("CreateMigrationJob cross-tenant err = %v, want ErrTenantMismatch", err)
	}

	// Validation errors.
	if _, err := svc.CreateMigrationJob(ctx, t1Write, CreateMigrationJobInput{
		Kind:      MigrationKindCalendar,
		Direction: MigrationDirectionImport,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CreateMigrationJob missing source_uri err = %v, want ErrInvalidInput", err)
	}

	// Create valid mail import job in tenant 1.
	job, err := svc.CreateMigrationJob(ctx, t1Write, CreateMigrationJobInput{
		MailboxID: 42,
		Kind:      MigrationKindMail,
		Direction: MigrationDirectionImport,
		SourceURI: "imaps://mail.old.example.com/INBOX",
	})
	if err != nil {
		t.Fatalf("CreateMigrationJob: %v", err)
	}
	if job.TenantID != 1 || job.Status != MigrationStatusQueued || job.Kind != MigrationKindMail || job.Direction != MigrationDirectionImport {
		t.Fatalf("unexpected job: %+v", job)
	}

	// Tenant 2 cannot read or cancel tenant 1's job.
	if _, err := svc.GetMigrationJob(ctx, t2Write, 1, job.ID); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("GetMigrationJob cross-tenant err = %v, want ErrTenantMismatch", err)
	}
	if _, err := svc.CancelMigrationJob(ctx, t2Write, 1, job.ID); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("CancelMigrationJob cross-tenant err = %v, want ErrTenantMismatch", err)
	}

	// Tenant 1 can read and cancel queued job.
	got, err := svc.GetMigrationJob(ctx, t1ReadOnly, 1, job.ID)
	if err != nil || got.ID != job.ID {
		t.Fatalf("GetMigrationJob: got=%+v err=%v", got, err)
	}

	cancelled, err := svc.CancelMigrationJob(ctx, t1Write, 1, job.ID)
	if err != nil {
		t.Fatalf("CancelMigrationJob: %v", err)
	}
	if cancelled.Status != MigrationStatusCancelled || cancelled.CompletedAt == nil {
		t.Fatalf("expected cancelled job with completed_at, got %+v", cancelled)
	}

	// Cancelling an already cancelled job returns ErrConflict.
	if _, err := svc.CancelMigrationJob(ctx, t1Write, 1, job.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("CancelMigrationJob already cancelled err = %v, want ErrConflict", err)
	}

	// Create a calendar export job, transition to running, then cancel.
	job2, err := svc.CreateMigrationJob(ctx, t1Write, CreateMigrationJobInput{
		Kind:      MigrationKindCalendar,
		Direction: MigrationDirectionExport,
		TargetURI: "s3://exports/cal.ics",
	})
	if err != nil {
		t.Fatalf("CreateMigrationJob export: %v", err)
	}
	if _, err := store.UpdateMigrationJobStatus(ctx, 1, job2.ID, MigrationStatusRunning, fixedClock()()); err != nil {
		t.Fatalf("UpdateMigrationJobStatus running: %v", err)
	}
	cancelled2, err := svc.CancelMigrationJob(ctx, t1Write, 1, job2.ID)
	if err != nil || cancelled2.Status != MigrationStatusCancelled {
		t.Fatalf("CancelMigrationJob running: job=%+v err=%v", cancelled2, err)
	}
}
