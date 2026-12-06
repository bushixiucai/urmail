package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
)

// ErrProbeForbidden indicates missing or revoked probe authorization.
var ErrProbeForbidden = errors.New("probe authorization changed or denied")

// ErrProbeChanged indicates the network result no longer matches its snapshot.
var ErrProbeChanged = errors.New("probe snapshot changed")

// ProbeActor is authenticated identity, never a client-supplied tenant selector.
type ProbeActor struct{ TenantID, UserID int64 }

// DomainVerificationRepository cannot run arbitrary queries or return a pool/transaction.
// Each method must commit/release all database resources before returning.
type DomainVerificationRepository interface {
	ReadVerification(context.Context, ProbeActor, int64) (store.GetDomainByIDRow, error)
	CompleteVerification(context.Context, ProbeActor, store.GetDomainByIDRow) (store.VerifyDomainChallengeRow, error)
}

type probeRepository struct{ pool *db.Pool }
type domainVerificationRepository struct{ probeRepository }

// NewDomainVerificationRepository grants only tenant domain verification operations.
func NewDomainVerificationRepository(pool *db.Pool) DomainVerificationRepository {
	return &domainVerificationRepository{probeRepository{pool: pool}}
}

func (r probeRepository) transaction(ctx context.Context, actor ProbeActor, fn func(context.Context, *store.Queries) error) error {
	if r.pool == nil || actor.TenantID <= 0 || actor.UserID <= 0 {
		return ErrProbeForbidden
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := r.pool.UserTx(ctx, actor.TenantID, actor.UserID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopeTenant, TenantID: actor.TenantID, ActorID: actor.UserID})
	platCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: actor.UserID})
	q := db.Queries(tx)
	// Match tenant mutations' existing lock protocol, but only for these short
	// database phases. In particular no lock is held during DNS/HTTP I/O.
	if err = q.PlatformLockBillingTenant(platCtx, actor.TenantID); err != nil {
		return err
	}
	role, err := q.GetUserRoleForTenant(ctx, store.GetUserRoleForTenantParams{UserID: actor.UserID, TenantID: actor.TenantID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrProbeForbidden
		}
		return err
	}
	if role != "owner" && role != "admin" {
		return ErrProbeForbidden
	}
	if err = fn(ctx, q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *domainVerificationRepository) ReadVerification(ctx context.Context, actor ProbeActor, id int64) (row store.GetDomainByIDRow, err error) {
	err = r.transaction(ctx, actor, func(ctx context.Context, q *store.Queries) error {
		var e error
		row, e = q.GetDomainByID(ctx, store.GetDomainByIDParams{TenantID: actor.TenantID, ID: id})
		return e
	})
	return
}
func (r *domainVerificationRepository) CompleteVerification(ctx context.Context, actor ProbeActor, snapshot store.GetDomainByIDRow) (row store.VerifyDomainChallengeRow, err error) {
	err = r.transaction(ctx, actor, func(ctx context.Context, q *store.Queries) error {
		current, e := q.GetDomainByID(ctx, store.GetDomainByIDParams{TenantID: actor.TenantID, ID: snapshot.ID})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrProbeChanged
		}
		if e != nil {
			return e
		}
		if snapshot.TenantID != actor.TenantID || !reflect.DeepEqual(current, snapshot) {
			return ErrProbeChanged
		}
		row, e = q.VerifyDomainChallenge(ctx, store.VerifyDomainChallengeParams{TenantID: actor.TenantID, ID: snapshot.ID, VerificationToken: snapshot.VerificationToken})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrProbeChanged
		}
		if e != nil {
			return e
		}
		return q.RecordTenantAudit(ctx, store.RecordTenantAuditParams{TenantID: actor.TenantID, UserID: actor.UserID, Action: "POST /domains/:id/verify", Target: strconv.FormatInt(snapshot.ID, 10), Status: 200})
	})
	return
}
func probeAudit(ctx context.Context, q *store.Queries, actor ProbeActor, action, target, outcome string) error {
	detail, _ := json.Marshal(map[string]string{"outcome": outcome})
	platCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: actor.UserID})
	_, err := q.CreateAuditLog(platCtx, store.CreateAuditLogParams{TenantID: pgtype.Int8{Int64: actor.TenantID, Valid: true}, ActorUserID: pgtype.Int8{Int64: actor.UserID, Valid: true}, Action: action, TargetType: pgtype.Text{String: target, Valid: true}, Detail: detail})
	return err
}
