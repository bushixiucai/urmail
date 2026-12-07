package grants

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memoryStore struct {
	mu     sync.Mutex
	nextID int64
	grants map[int64]Grant
	audits []AuditEntry
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		grants: make(map[int64]Grant),
	}
}

func (m *memoryStore) CreateGrant(_ context.Context, g Grant) (Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	g.ID = m.nextID
	m.grants[g.ID] = g
	return g, nil
}

func (m *memoryStore) RevokeGrant(_ context.Context, tenantID, grantID int64, revokedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[grantID]
	if !ok || g.TenantID != tenantID {
		return ErrGrantNotFound
	}
	t := revokedAt
	g.RevokedAt = &t
	m.grants[grantID] = g
	return nil
}

func (m *memoryStore) FindActiveGrant(_ context.Context, tenantID, targetMailboxID, grantedToUserID int64, now time.Time) (*Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.grants {
		if g.TenantID == tenantID &&
			g.TargetMailboxID == targetMailboxID &&
			g.GrantedToUserID == grantedToUserID &&
			g.RevokedAt == nil &&
			g.ExpiresAt.After(now) {
			cp := g
			return &cp, nil
		}
	}
	return nil, nil //nolint:nilnil // FindActiveGrant returns (nil, nil) when no active grant exists
}

func (m *memoryStore) AppendAudit(_ context.Context, entry AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, entry)
	return nil
}

func TestGrants_LifecycleAndMandatoryAudit(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	currentNow := now
	store := newMemoryStore()
	svc, err := New(store, func() time.Time { return currentNow })
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	// Denied when no grant exists, and audit entry is still written.
	if _, err := svc.AuthorizeRead(context.Background(), 1, 50, 200, "messages:list"); !errors.Is(err, ErrGrantRequired) {
		t.Fatalf("expected ErrGrantRequired, got %v", err)
	}
	if len(store.audits) != 1 || store.audits[0].Allowed {
		t.Fatalf("expected 1 denied audit entry, got %+v", store.audits)
	}

	// RequestAndApprove creates grant and writes audit.
	g, err := svc.RequestAndApprove(context.Background(), RequestAndApproveParams{
		TenantID:         1,
		TargetMailboxID:  50,
		GrantedToUserID:  200,
		ApprovedByUserID: 300,
		Reason:           "legal hold discovery",
		ExpiresAt:        now.Add(1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("RequestAndApprove() error = %v", err)
	}
	if len(store.audits) != 2 || store.audits[1].Action != "grant.approved" {
		t.Fatalf("expected grant.approved audit, got %+v", store.audits)
	}

	// AuthorizeRead succeeds while active.
	authorized, err := svc.AuthorizeRead(context.Background(), 1, 50, 200, "messages:get:99")
	if err != nil {
		t.Fatalf("AuthorizeRead() error = %v", err)
	}
	if authorized.ID != g.ID {
		t.Fatalf("authorized.ID = %d, want %d", authorized.ID, g.ID)
	}
	if len(store.audits) != 3 || !store.audits[2].Allowed || store.audits[2].Resource != "messages:get:99" {
		t.Fatalf("expected allowed audit entry, got %+v", store.audits)
	}

	// Expiration denies read and writes audit.
	currentNow = now.Add(2 * time.Hour)
	if _, err := svc.AuthorizeRead(context.Background(), 1, 50, 200, "messages:get:99"); !errors.Is(err, ErrGrantRequired) {
		t.Fatalf("expected ErrGrantRequired after expiry, got %v", err)
	}
	if len(store.audits) != 4 || store.audits[3].Allowed {
		t.Fatalf("expected denied audit after expiry, got %+v", store.audits)
	}

	// Reset clock, revoke grant, and verify denied + audited.
	currentNow = now.Add(10 * time.Minute)
	if err := svc.Revoke(context.Background(), 1, g.ID, 300, "investigation closed"); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
	if _, err := svc.AuthorizeRead(context.Background(), 1, 50, 200, "messages:get:99"); !errors.Is(err, ErrGrantRequired) {
		t.Fatalf("expected ErrGrantRequired after revoke, got %v", err)
	}
	if len(store.audits) != 6 || store.audits[4].Action != "grant.revoked" || store.audits[5].Allowed {
		t.Fatalf("expected grant.revoked and denied audits, got %+v", store.audits)
	}
}
