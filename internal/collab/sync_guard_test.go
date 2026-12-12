package collab

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func guardErr(code, constraint, detail string) error {
	return fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code, ConstraintName: constraint, Detail: detail})
}

func TestSyncGuardClassifiers(t *testing.T) {
	cases := []struct {
		name                   string
		err                    error
		confirm, locked, sched bool
		reason                 string
	}{
		{"confirm", guardErr("42501", "sync_confirm_required", ""), true, false, false, ""},
		{"item locked", guardErr("42501", "sync_item_locked", "ATTENDEE"), false, true, false, "ATTENDEE"},
		{"scheduling locked", guardErr("42501", "sync_scheduling_locked", "BREAKER"), false, false, true, ""},
		{"read-only source is not a sched guard", guardErr("42501", "dav_sources_readonly", ""), false, false, false, ""},
		{"same constraint other code", guardErr("23505", "sync_confirm_required", ""), false, false, false, ""},
		{"plain", errors.New("boom"), false, false, false, ""},
		{"nil", nil, false, false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSyncConfirmRequired(tc.err); got != tc.confirm {
				t.Fatalf("confirm=%v", got)
			}
			if got := IsSyncItemLocked(tc.err); got != tc.locked {
				t.Fatalf("locked=%v", got)
			}
			if got := IsSyncSchedulingLocked(tc.err); got != tc.sched {
				t.Fatalf("sched=%v", got)
			}
			if got := IsSyncGuardRejection(tc.err); got != (tc.confirm || tc.locked || tc.sched) {
				t.Fatalf("rejection=%v", got)
			}
			if got := SyncItemLockReason(tc.err); got != tc.reason {
				t.Fatalf("reason=%q", got)
			}
		})
	}
}
