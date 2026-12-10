// Package grants implements the explicit compliance mailbox read grant
// lifecycle and mandatory append-only audit logging.
package grants

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Compliance grant service sentinel errors.
var (
	ErrMissingStore  = errors.New("grants: store must not be nil")
	ErrInvalidInput  = errors.New("grants: invalid grant input")
	ErrGrantNotFound = errors.New("grants: grant not found")
	ErrGrantRequired = errors.New("grants: active compliance read grant required")
	ErrGrantExpired  = errors.New("grants: compliance read grant expired")
	ErrGrantRevoked  = errors.New("grants: compliance read grant revoked")
	ErrAuditFailed   = errors.New("grants: failed to append compliance audit entry")
)

// Grant represents a row in compliance.mailbox_read_grants.
type Grant struct {
	ID               int64      `json:"id"`
	TenantID         int64      `json:"tenant_id"`
	TargetMailboxID  int64      `json:"target_mailbox_id"`
	GrantedToUserID  int64      `json:"granted_to_user_id"`
	ApprovedByUserID int64      `json:"approved_by_user_id"`
	Reason           string     `json:"reason"`
	ExpiresAt        time.Time  `json:"expires_at"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

// AuditEntry represents an append-only compliance audit record.
type AuditEntry struct {
	TenantID        int64     `json:"tenant_id"`
	GrantID         int64     `json:"grant_id"`
	TargetMailboxID int64     `json:"target_mailbox_id"`
	ActorUserID     int64     `json:"actor_user_id"`
	Action          string    `json:"action"`
	Resource        string    `json:"resource"`
	Allowed         bool      `json:"allowed"`
	Reason          string    `json:"reason"`
	CreatedAt       time.Time `json:"created_at"`
}

// RequestAndApproveParams holds parameters for creating an approved grant.
type RequestAndApproveParams struct {
	TenantID         int64     `json:"tenant_id"`
	TargetMailboxID  int64     `json:"target_mailbox_id"`
	GrantedToUserID  int64     `json:"granted_to_user_id"`
	ApprovedByUserID int64     `json:"approved_by_user_id"`
	Reason           string    `json:"reason"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// Authorizer verifies whether an actor holds an active compliance read grant
// for a target mailbox and records an audit entry.
type Authorizer interface {
	AuthorizeRead(ctx context.Context, tenantID, targetMailboxID, actorUserID int64, resource string) (*Grant, error)
}

type transactionalStore interface {
	CreateGrantAndAudit(ctx context.Context, g Grant, entry AuditEntry) (Grant, error)
	RevokeGrantAndAudit(ctx context.Context, tenantID, grantID int64, revokedAt time.Time, entry AuditEntry) error
}

// Store abstracts persistence for compliance grants and append-only audit logs.
type Store interface {
	CreateGrant(ctx context.Context, g Grant) (Grant, error)
	RevokeGrant(ctx context.Context, tenantID, grantID int64, revokedAt time.Time) error
	FindActiveGrant(ctx context.Context, tenantID, targetMailboxID, grantedToUserID int64, now time.Time) (*Grant, error)
	AppendAudit(ctx context.Context, entry AuditEntry) error
}

// Service manages compliance mailbox read grants.
type Service struct {
	store Store
	now   func() time.Time
}

// New constructs a compliance grants Service.
func New(store Store, clock func() time.Time) (*Service, error) {
	if store == nil {
		return nil, ErrMissingStore
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store: store,
		now:   clock,
	}, nil
}

// RequestAndApprove validates, creates, and audits a new compliance mailbox read grant.
func (s *Service) RequestAndApprove(ctx context.Context, params RequestAndApproveParams) (Grant, error) {
	now := s.now().UTC()
	reason := strings.TrimSpace(params.Reason)
	if params.TenantID <= 0 || params.TargetMailboxID <= 0 || params.GrantedToUserID <= 0 || params.ApprovedByUserID <= 0 {
		return Grant{}, fmt.Errorf("%w: tenant, mailbox, grantee, and approver IDs must be positive", ErrInvalidInput)
	}
	if reason == "" {
		return Grant{}, fmt.Errorf("%w: reason is required", ErrInvalidInput)
	}
	if !params.ExpiresAt.After(now) {
		return Grant{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}

	grant := Grant{
		TenantID:         params.TenantID,
		TargetMailboxID:  params.TargetMailboxID,
		GrantedToUserID:  params.GrantedToUserID,
		ApprovedByUserID: params.ApprovedByUserID,
		Reason:           reason,
		ExpiresAt:        params.ExpiresAt.UTC(),
		CreatedAt:        now,
	}
	audit := AuditEntry{
		TenantID:        params.TenantID,
		TargetMailboxID: params.TargetMailboxID,
		ActorUserID:     params.ApprovedByUserID,
		Action:          "grant.approved",
		Resource:        fmt.Sprintf("mailbox:%d", params.TargetMailboxID),
		Allowed:         true,
		Reason:          reason,
		CreatedAt:       now,
	}
	if txStore, ok := s.store.(transactionalStore); ok {
		return txStore.CreateGrantAndAudit(ctx, grant, audit)
	}

	created, err := s.store.CreateGrant(ctx, grant)
	if err != nil {
		return Grant{}, err
	}
	audit.GrantID = created.ID
	if err := s.store.AppendAudit(ctx, audit); err != nil {
		return Grant{}, fmt.Errorf("%w: %w", ErrAuditFailed, err)
	}

	return created, nil
}

// Revoke revokes an existing grant and appends an audit entry.
func (s *Service) Revoke(ctx context.Context, tenantID, grantID, actorUserID int64, reason string) error {
	if tenantID <= 0 || grantID <= 0 || actorUserID <= 0 {
		return fmt.Errorf("%w: tenant, grant, and actor IDs must be positive", ErrInvalidInput)
	}
	now := s.now().UTC()
	audit := AuditEntry{
		TenantID:    tenantID,
		GrantID:     grantID,
		ActorUserID: actorUserID,
		Action:      "grant.revoked",
		Resource:    fmt.Sprintf("grant:%d", grantID),
		Allowed:     true,
		Reason:      strings.TrimSpace(reason),
		CreatedAt:   now,
	}
	if txStore, ok := s.store.(transactionalStore); ok {
		return txStore.RevokeGrantAndAudit(ctx, tenantID, grantID, now, audit)
	}
	if err := s.store.RevokeGrant(ctx, tenantID, grantID, now); err != nil {
		return err
	}
	if err := s.store.AppendAudit(ctx, audit); err != nil {
		return fmt.Errorf("%w: %w", ErrAuditFailed, err)
	}
	return nil
}

// AuthorizeRead verifies that actorUserID holds an active, non-expired,
// non-revoked grant for targetMailboxID and ALWAYS appends an audit entry.
func (s *Service) AuthorizeRead(ctx context.Context, tenantID, targetMailboxID, actorUserID int64, resource string) (*Grant, error) {
	now := s.now().UTC()
	if tenantID <= 0 || targetMailboxID <= 0 || actorUserID <= 0 {
		_ = s.store.AppendAudit(ctx, AuditEntry{
			TenantID:        tenantID,
			TargetMailboxID: targetMailboxID,
			ActorUserID:     actorUserID,
			Action:          "mailbox.read.denied",
			Resource:        resource,
			Allowed:         false,
			Reason:          "invalid identifiers",
			CreatedAt:       now,
		})
		return nil, ErrInvalidInput
	}

	grant, err := s.store.FindActiveGrant(ctx, tenantID, targetMailboxID, actorUserID, now)
	var denyErr error
	var denyReason string
	var grantID int64

	switch {
	case err != nil:
		denyErr = fmt.Errorf("%w: %w", ErrGrantRequired, err)
		denyReason = "lookup error"
	case grant == nil:
		denyErr = ErrGrantRequired
		denyReason = "no active grant"
	case grant.RevokedAt != nil:
		grantID = grant.ID
		denyErr = ErrGrantRevoked
		denyReason = "grant revoked"
	case !grant.ExpiresAt.After(now):
		grantID = grant.ID
		denyErr = ErrGrantExpired
		denyReason = "grant expired"
	}

	if denyErr != nil {
		if auditErr := s.store.AppendAudit(ctx, AuditEntry{
			TenantID:        tenantID,
			GrantID:         grantID,
			TargetMailboxID: targetMailboxID,
			ActorUserID:     actorUserID,
			Action:          "mailbox.read.denied",
			Resource:        resource,
			Allowed:         false,
			Reason:          denyReason,
			CreatedAt:       now,
		}); auditErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrAuditFailed, auditErr)
		}
		return nil, denyErr
	}

	if auditErr := s.store.AppendAudit(ctx, AuditEntry{
		TenantID:        tenantID,
		GrantID:         grant.ID,
		TargetMailboxID: targetMailboxID,
		ActorUserID:     actorUserID,
		Action:          "mailbox.read.allowed",
		Resource:        resource,
		Allowed:         true,
		Reason:          grant.Reason,
		CreatedAt:       now,
	}); auditErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrAuditFailed, auditErr)
	}

	cp := *grant
	return &cp, nil
}
