// Package openapi implements the v2 Ops & Bulk Migration Open API
// application service with strict platform-admin and tenant-isolation checks.
package openapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// Required Open API scopes for ops and migration endpoints.
const (
	ScopeOpsRead         = "ops:read"
	ScopeOpsWrite        = "ops:write"
	ScopeMigrationsRead  = "migrations:read"
	ScopeMigrationsWrite = "migrations:write"
)

// Ops Open API sentinel errors.
var (
	ErrNilStore       = errors.New("ops/openapi: store must not be nil")
	ErrInvalidInput   = errors.New("ops/openapi: invalid input")
	ErrNotFound       = errors.New("ops/openapi: not found")
	ErrConflict       = errors.New("ops/openapi: conflict")
	ErrForbiddenScope = errors.New("ops/openapi: missing required scope")
)

// PageInfo describes cursor-based pagination state.
type PageInfo struct {
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// ComponentHealth represents the health of a platform subsystem.
type ComponentHealth struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Message   string `json:"message,omitempty"`
}

// QueueMetrics represents backlog and throughput metrics for a background queue.
type QueueMetrics struct {
	Name             string `json:"name"`
	Depth            int64  `json:"depth"`
	InFlight         int64  `json:"in_flight"`
	Failed           int64  `json:"failed"`
	OldestAgeSeconds int64  `json:"oldest_age_seconds,omitempty"`
}

// HealthAndQueues aggregates platform health and queue metrics.
type HealthAndQueues struct {
	Status     string            `json:"status"`
	CheckedAt  time.Time         `json:"checked_at"`
	Components []ComponentHealth `json:"components"`
	Queues     []QueueMetrics    `json:"queues"`
}

// BackupStatus represents the lifecycle state of a backup job.
type BackupStatus string

// Backup job lifecycle statuses.
const (
	BackupStatusPending   BackupStatus = "pending"
	BackupStatusRunning   BackupStatus = "running"
	BackupStatusCompleted BackupStatus = "completed"
	BackupStatusFailed    BackupStatus = "failed"
)

// BackupJob represents a platform backup operation.
type BackupJob struct {
	ID           int64        `json:"id"`
	Target       string       `json:"target"`
	Status       BackupStatus `json:"status"`
	Notes        string       `json:"notes,omitempty"`
	SizeBytes    int64        `json:"size_bytes,omitempty"`
	Location     string       `json:"location,omitempty"`
	ErrorMessage string       `json:"error_message,omitempty"`
	RequestedBy  int64        `json:"requested_by"`
	CreatedAt    time.Time    `json:"created_at"`
	CompletedAt  *time.Time   `json:"completed_at,omitempty"`
}

// TriggerBackupInput configures a new platform backup request.
type TriggerBackupInput struct {
	Target string `json:"target"`
	Notes  string `json:"notes,omitempty"`
}

// AlertSeverity classifies operational alerts.
type AlertSeverity string

// Operational alert severity levels.
const (
	AlertSeverityInfo     AlertSeverity = "info"
	AlertSeverityWarning  AlertSeverity = "warning"
	AlertSeverityCritical AlertSeverity = "critical"
)

// Alert represents a platform or tenant-scoped operational alert.
type Alert struct {
	ID           int64         `json:"id"`
	TenantID     *int64        `json:"tenant_id,omitempty"`
	Severity     AlertSeverity `json:"severity"`
	Code         string        `json:"code"`
	Message      string        `json:"message"`
	Acknowledged bool          `json:"acknowledged"`
	CreatedAt    time.Time     `json:"created_at"`
}

// ListAlertsFilter configures alert listing and pagination.
type ListAlertsFilter struct {
	TenantID *int64        `json:"tenant_id,omitempty"`
	Severity AlertSeverity `json:"severity,omitempty"`
	Cursor   string        `json:"cursor,omitempty"`
	Limit    int           `json:"limit,omitempty"`
}

// AlertPage is a cursor-paginated page of operational alerts.
type AlertPage struct {
	Items    []Alert  `json:"items"`
	PageInfo PageInfo `json:"page_info"`
}

// MigrationKind identifies the data domain of a bulk migration job.
type MigrationKind string

// Migration job data domains.
const (
	MigrationKindMail     MigrationKind = "mail"
	MigrationKindContacts MigrationKind = "contacts"
	MigrationKindCalendar MigrationKind = "calendar"
)

// MigrationDirection identifies whether a migration imports or exports data.
type MigrationDirection string

// Migration job directions.
const (
	MigrationDirectionImport MigrationDirection = "import"
	MigrationDirectionExport MigrationDirection = "export"
)

// MigrationStatus represents the lifecycle state of a migration job.
type MigrationStatus string

// Migration job lifecycle statuses.
const (
	MigrationStatusQueued    MigrationStatus = "queued"
	MigrationStatusRunning   MigrationStatus = "running"
	MigrationStatusCompleted MigrationStatus = "completed"
	MigrationStatusFailed    MigrationStatus = "failed"
	MigrationStatusCancelled MigrationStatus = "cancelled" //nolint:misspell // matches persisted DB/API status value
)

// MigrationJob represents a tenant-scoped bulk import/export job.
type MigrationJob struct {
	ID             int64              `json:"id"`
	TenantID       int64              `json:"tenant_id"`
	MailboxID      int64              `json:"mailbox_id,omitempty"`
	Kind           MigrationKind      `json:"kind"`
	Direction      MigrationDirection `json:"direction"`
	SourceURI      string             `json:"source_uri,omitempty"`
	TargetURI      string             `json:"target_uri,omitempty"`
	Status         MigrationStatus    `json:"status"`
	TotalItems     int64              `json:"total_items"`
	ProcessedItems int64              `json:"processed_items"`
	FailedItems    int64              `json:"failed_items"`
	ErrorMessage   string             `json:"error_message,omitempty"`
	CreatedBy      int64              `json:"created_by"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
	CompletedAt    *time.Time         `json:"completed_at,omitempty"`
}

// CreateMigrationJobInput configures a new bulk migration job.
type CreateMigrationJobInput struct {
	TenantID  int64              `json:"tenant_id,omitempty"`
	MailboxID int64              `json:"mailbox_id,omitempty"`
	Kind      MigrationKind      `json:"kind"`
	Direction MigrationDirection `json:"direction"`
	SourceURI string             `json:"source_uri,omitempty"`
	TargetURI string             `json:"target_uri,omitempty"`
}

// Store abstracts persistence for ops health, backups, alerts, and migration jobs.
type Store interface {
	GetHealthAndQueues(ctx context.Context) (HealthAndQueues, error)
	CreateBackup(ctx context.Context, job BackupJob) (BackupJob, error)
	GetBackup(ctx context.Context, backupID int64) (BackupJob, error)
	ListAlerts(ctx context.Context, tenantID *int64, severity AlertSeverity, afterID int64, limit int) ([]Alert, error)
	CreateMigrationJob(ctx context.Context, job MigrationJob) (MigrationJob, error)
	GetMigrationJob(ctx context.Context, tenantID, jobID int64) (MigrationJob, error)
	UpdateMigrationJobStatus(ctx context.Context, tenantID, jobID int64, status MigrationStatus, now time.Time) (MigrationJob, error)
}

// Service implements the Ops & Migration Open API application logic.
type Service struct {
	store Store
	now   func() time.Time
}

// New constructs an ops Open API Service.
func New(store Store, clock func() time.Time) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store: store,
		now:   clock,
	}, nil
}

// GetHealthAndQueues returns platform health and queue metrics (platform admin only).
func (s *Service) GetHealthAndQueues(ctx context.Context, p principal.Principal) (HealthAndQueues, error) {
	if err := p.RequirePlatform(); err != nil {
		return HealthAndQueues{}, err
	}
	if !p.HasScope(ScopeOpsRead) {
		return HealthAndQueues{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeOpsRead)
	}
	hq, err := s.store.GetHealthAndQueues(ctx)
	if err != nil {
		return HealthAndQueues{}, err
	}
	if hq.CheckedAt.IsZero() {
		hq.CheckedAt = s.now().UTC()
	}
	return hq, nil
}

// TriggerBackup initiates a new platform backup job (platform admin only).
func (s *Service) TriggerBackup(ctx context.Context, p principal.Principal, in TriggerBackupInput) (BackupJob, error) {
	if err := p.RequirePlatform(); err != nil {
		return BackupJob{}, err
	}
	if !p.HasScope(ScopeOpsWrite) {
		return BackupJob{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeOpsWrite)
	}
	target := strings.TrimSpace(strings.ToLower(in.Target))
	if target == "" {
		target = "full"
	}
	switch target {
	case "full", "db", "maildir":
	default:
		return BackupJob{}, fmt.Errorf("%w: unsupported backup target %q", ErrInvalidInput, in.Target)
	}
	now := s.now().UTC()
	return s.store.CreateBackup(ctx, BackupJob{
		Target:      target,
		Status:      BackupStatusPending,
		Notes:       strings.TrimSpace(in.Notes),
		RequestedBy: p.UserID,
		CreatedAt:   now,
	})
}

// GetBackupStatus retrieves the status of a platform backup job (platform admin only).
func (s *Service) GetBackupStatus(ctx context.Context, p principal.Principal, backupID int64) (BackupJob, error) {
	if err := p.RequirePlatform(); err != nil {
		return BackupJob{}, err
	}
	if !p.HasScope(ScopeOpsRead) {
		return BackupJob{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeOpsRead)
	}
	if backupID <= 0 {
		return BackupJob{}, fmt.Errorf("%w: backup_id must be positive", ErrInvalidInput)
	}
	return s.store.GetBackup(ctx, backupID)
}

// ListAlerts returns platform-wide alerts for platform admins or tenant-scoped
// alerts for tenant principals.
func (s *Service) ListAlerts(ctx context.Context, p principal.Principal, filter ListAlertsFilter) (AlertPage, error) {
	if !p.HasScope(ScopeOpsRead) {
		return AlertPage{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeOpsRead)
	}

	var effectiveTenantID *int64
	if err := p.RequirePlatform(); err == nil {
		if filter.TenantID != nil {
			if *filter.TenantID <= 0 {
				return AlertPage{}, fmt.Errorf("%w: tenant_id must be positive", ErrInvalidInput)
			}
			tid := *filter.TenantID
			effectiveTenantID = &tid
		}
	} else {
		if p.TenantID <= 0 {
			return AlertPage{}, principal.ErrTenantMismatch
		}
		if filter.TenantID != nil && *filter.TenantID != p.TenantID {
			return AlertPage{}, principal.ErrTenantMismatch
		}
		tid := p.TenantID
		effectiveTenantID = &tid
	}

	if filter.Severity != "" {
		switch filter.Severity {
		case AlertSeverityInfo, AlertSeverityWarning, AlertSeverityCritical:
		default:
			return AlertPage{}, fmt.Errorf("%w: unsupported severity %q", ErrInvalidInput, filter.Severity)
		}
	}

	afterID, err := decodeCursor(filter.Cursor)
	if err != nil {
		return AlertPage{}, err
	}
	limit := clampLimit(filter.Limit)

	items, err := s.store.ListAlerts(ctx, effectiveTenantID, filter.Severity, afterID, limit+1)
	if err != nil {
		return AlertPage{}, err
	}

	var pageInfo PageInfo
	if len(items) > limit {
		pageInfo.HasMore = true
		items = items[:limit]
		pageInfo.NextCursor = encodeCursor(items[len(items)-1].ID)
	}
	return AlertPage{
		Items:    items,
		PageInfo: pageInfo,
	}, nil
}

// CreateMigrationJob creates a strictly tenant-scoped bulk migration job.
func (s *Service) CreateMigrationJob(ctx context.Context, p principal.Principal, in CreateMigrationJobInput) (MigrationJob, error) {
	if !p.HasScope(ScopeMigrationsWrite) {
		return MigrationJob{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeMigrationsWrite)
	}
	tenantID := in.TenantID
	if tenantID == 0 {
		tenantID = p.TenantID
	}
	if err := p.RequireTenant(tenantID); err != nil {
		return MigrationJob{}, err
	}
	if in.MailboxID < 0 {
		return MigrationJob{}, fmt.Errorf("%w: mailbox_id must be non-negative", ErrInvalidInput)
	}

	switch in.Kind {
	case MigrationKindMail, MigrationKindContacts, MigrationKindCalendar:
	default:
		return MigrationJob{}, fmt.Errorf("%w: unsupported migration kind %q", ErrInvalidInput, in.Kind)
	}
	switch in.Direction {
	case MigrationDirectionImport, MigrationDirectionExport:
	default:
		return MigrationJob{}, fmt.Errorf("%w: unsupported migration direction %q", ErrInvalidInput, in.Direction)
	}

	sourceURI := strings.TrimSpace(in.SourceURI)
	targetURI := strings.TrimSpace(in.TargetURI)
	if in.Direction == MigrationDirectionImport && sourceURI == "" {
		return MigrationJob{}, fmt.Errorf("%w: source_uri is required for import", ErrInvalidInput)
	}
	if in.Direction == MigrationDirectionExport && targetURI == "" {
		return MigrationJob{}, fmt.Errorf("%w: target_uri is required for export", ErrInvalidInput)
	}

	now := s.now().UTC()
	return s.store.CreateMigrationJob(ctx, MigrationJob{
		TenantID:  tenantID,
		MailboxID: in.MailboxID,
		Kind:      in.Kind,
		Direction: in.Direction,
		SourceURI: sourceURI,
		TargetURI: targetURI,
		Status:    MigrationStatusQueued,
		CreatedBy: p.UserID,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// GetMigrationJob retrieves a tenant-scoped migration job.
func (s *Service) GetMigrationJob(ctx context.Context, p principal.Principal, tenantID, jobID int64) (MigrationJob, error) {
	if !p.HasScope(ScopeMigrationsRead) {
		return MigrationJob{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeMigrationsRead)
	}
	if err := p.RequireTenant(tenantID); err != nil {
		return MigrationJob{}, err
	}
	if jobID <= 0 {
		return MigrationJob{}, fmt.Errorf("%w: job_id must be positive", ErrInvalidInput)
	}
	return s.store.GetMigrationJob(ctx, tenantID, jobID)
}

// CancelMigrationJob cancels a queued or running tenant-scoped migration job.
func (s *Service) CancelMigrationJob(ctx context.Context, p principal.Principal, tenantID, jobID int64) (MigrationJob, error) {
	if !p.HasScope(ScopeMigrationsWrite) {
		return MigrationJob{}, fmt.Errorf("%w: %s", ErrForbiddenScope, ScopeMigrationsWrite)
	}
	if err := p.RequireTenant(tenantID); err != nil {
		return MigrationJob{}, err
	}
	if jobID <= 0 {
		return MigrationJob{}, fmt.Errorf("%w: job_id must be positive", ErrInvalidInput)
	}

	job, err := s.store.GetMigrationJob(ctx, tenantID, jobID)
	if err != nil {
		return MigrationJob{}, err
	}
	switch job.Status {
	case MigrationStatusQueued, MigrationStatusRunning:
		return s.store.UpdateMigrationJobStatus(ctx, tenantID, jobID, MigrationStatusCancelled, s.now().UTC())
	default:
		return MigrationJob{}, fmt.Errorf("%w: cannot cancel migration job in status %q", ErrConflict, job.Status)
	}
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultPageLimit
	}
	if limit > maxPageLimit {
		return maxPageLimit
	}
	return limit
}

func encodeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

func decodeCursor(cursor string) (int64, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
	}
	return id, nil
}
