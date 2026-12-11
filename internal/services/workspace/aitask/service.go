package aitask

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
)

// Service coordinates access, reservations, dispatch and durable results.
type Service struct {
	pool     *db.Pool
	provider Provider
	access   Access
}

// New creates a mailbox task service using the supplied provider and access policy.
func New(pool *db.Pool, provider Provider, access Access) *Service {
	return &Service{pool: pool, provider: provider, access: access}
}

func (s *Service) txPG(ctx context.Context, who Owner, fn func(pgx.Tx, *store.Queries) error) error {
	if s == nil || s.pool == nil || who.TenantID <= 0 || who.MailboxID <= 0 {
		return ErrDenied
	}
	tx, err := s.pool.MailboxTx(ctx, who.TenantID, who.MailboxID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := store.New(tx)
	if err = q.AILockMailbox(ctx, store.AILockMailboxParams{TenantID: who.TenantID, MailboxID: who.MailboxID}); err != nil {
		return err
	}
	if err = fn(tx, q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) tx(ctx context.Context, who Owner, fn func(*store.Queries) error) error {
	return s.txPG(ctx, who, func(_ pgx.Tx, q *store.Queries) error { return fn(q) })
}

func (s *Service) authorize(ctx context.Context, who Owner, app, task string, msg *Message) error {
	if s.access == nil {
		return ErrDenied
	}
	ok, err := s.access(ctx, who, app, task, msg)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// DefaultProvider resolves the administrator selection for one task type.
func (s *Service) DefaultProvider(ctx context.Context, task string) (string, error) {
	if s == nil || s.pool == nil || !IsTask(task) {
		return "", ErrInvalid
	}
	app, err := store.New(s.pool).AIGetDefault(ctx, task)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrDisabled
	}
	return app, err
}

// SetDefaultProvider and SetBudget must be called through administrator RBAC.
func (s *Service) SetDefaultProvider(ctx context.Context, task, app string) error {
	if s == nil || s.pool == nil || !IsTask(task) {
		return ErrInvalid
	}
	q := store.New(s.pool)
	if app == "" {
		return q.AIClearDefault(ctx, task)
	}
	if !validText(app, 64) {
		return ErrInvalid
	}
	return q.AISetDefault(ctx, store.AISetDefaultParams{TaskType: task, AppID: app})
}

// SetBudget updates site or mailbox spending ceilings.
func (s *Service) SetBudget(ctx context.Context, who Owner, b Budget) error {
	if s == nil || s.pool == nil || who.TenantID <= 0 || who.MailboxID < 0 || b.Calls < 0 || b.Calls > maxAmount || b.Tokens < 0 || b.Tokens > maxAmount || b.CostMicros < 0 || b.CostMicros > maxAmount {
		return ErrInvalid
	}
	return store.New(s.pool).AISetBudget(ctx, store.AISetBudgetParams{TenantID: who.TenantID, MailboxID: who.MailboxID, CallLimit: b.Calls, TokenLimit: b.Tokens, CostLimit: b.CostMicros})
}

// SetCloudConsent records a mailbox decision about cloud use for one app.
func (s *Service) SetCloudConsent(ctx context.Context, who Owner, app string, granted bool) error {
	if !validText(app, 64) {
		return ErrInvalid
	}
	return s.tx(ctx, who, func(q *store.Queries) error {
		return q.AISetConsent(ctx, store.AISetConsentParams{TenantID: who.TenantID, MailboxID: who.MailboxID, AppID: app, Granted: granted})
	})
}

// GetCloudConsent returns the current mailbox grant for one app.
func (s *Service) GetCloudConsent(ctx context.Context, who Owner, app string) (granted bool, err error) {
	if !validText(app, 64) {
		return false, ErrInvalid
	}
	err = s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		granted, e = q.AIGetConsent(ctx, store.AIGetConsentParams{TenantID: who.TenantID, MailboxID: who.MailboxID, AppID: app})
		return e
	})
	return
}

func checkConsent(ctx context.Context, q *store.Queries, who Owner, app, locality string) error {
	if locality != Cloud {
		return nil
	}
	yes, err := q.AIGetConsent(ctx, store.AIGetConsentParams{TenantID: who.TenantID, MailboxID: who.MailboxID, AppID: app})
	if err != nil {
		return err
	}
	if !yes {
		return ErrConsent
	}
	return nil
}

func snapshot(ctx context.Context, q *store.Queries, op store.WorkspaceAiOperations) (Outcome, error) {
	o := Outcome{OperationID: op.OperationID, Status: op.Status}
	if op.Status != "completed" {
		return o, nil
	}
	value, err := q.AIGetResult(ctx, store.AIGetResultParams{TenantID: op.TenantID, MailboxID: op.MailboxID, OperationID: op.OperationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrDeleted
	}
	o.Result = json.RawMessage(value)
	return o, err
}

func inspect(ctx context.Context, q *store.Queries, r RunRequest, key, opID, hash string) (store.WorkspaceAiSummaryMessages, *Outcome, error) {
	var msg store.WorkspaceAiSummaryMessages
	var err error
	if key != "" {
		entry := store.AIEnsureMessageParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, MessageKey: key}
		if r.Message != nil && r.Message.Source == "imap" && r.Message.Account == "native" {
			entry.SourceFolder, entry.SourceUid, entry.SourceValidity = r.Message.Folder, r.Message.NativeID, r.Message.Version
		}
		err = q.AIEnsureMessage(ctx, entry)
		if err != nil {
			return msg, nil, err
		}
		msg, err = q.AIGetMessage(ctx, store.AIGetMessageParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, MessageKey: key})
		if err != nil {
			return msg, nil, err
		}
		if msg.Purged {
			return msg, nil, ErrDeleted
		}
		if r.Task == Summary && !r.Regenerate {
			if msg.Suppressed {
				return msg, nil, ErrReadOnly
			}
			if msg.DefaultOperation != "" {
				data, e := q.AIGetResult(ctx, store.AIGetResultParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, OperationID: msg.DefaultOperation})
				return msg, &Outcome{OperationID: msg.DefaultOperation, Status: "completed", Result: json.RawMessage(data)}, e
			}
		}
	}
	op, err := q.AIGetOperation(ctx, store.AIGetOperationParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, OperationID: opID})
	if errors.Is(err, pgx.ErrNoRows) {
		return msg, nil, nil
	}
	if err != nil {
		return msg, nil, err
	}
	if op.RequestHash != hash {
		return msg, nil, ErrConflict
	}
	if r.Task == Summary && !r.Regenerate && op.Status == "released" {
		return msg, nil, nil
	}
	out, err := snapshot(ctx, q, op)
	return msg, &out, err
}

// Run executes an authorized task or retrieves its existing outcome.
func (s *Service) Run(ctx context.Context, r RunRequest) (Outcome, error) {
	key, opID, hash, err := r.identity()
	if err != nil {
		return Outcome{}, err
	}
	app, err := s.DefaultProvider(ctx, r.Task)
	if err != nil {
		return Outcome{}, err
	}
	if err = s.authorize(ctx, r.Owner, app, r.Task, r.Message); err != nil {
		return Outcome{}, err
	}
	var existing *Outcome
	err = s.tx(ctx, r.Owner, func(q *store.Queries) error {
		var e error
		_, existing, e = inspect(ctx, q, r, key, opID, hash)
		return e
	})
	if err != nil {
		return Outcome{}, err
	}
	if existing != nil {
		if existing.Status == "reserved" || existing.Status == "uncertain" {
			return s.Reconcile(ctx, r.Owner, existing.OperationID)
		}
		return *existing, nil
	}
	if err = validateInput(r.Task, r.Input); err != nil {
		return Outcome{}, err
	}
	if s.provider == nil {
		return Outcome{}, ErrDisabled
	}
	raw, _ := json.Marshal(r.Input)
	res, err := s.provider.Resolve(ctx, r.Owner, app, r.Task, len(raw))
	if err != nil {
		return Outcome{}, err
	}
	if !res.valid() {
		return Outcome{}, ErrProvider
	}
	err = s.txPG(ctx, r.Owner, func(tx pgx.Tx, q *store.Queries) error {
		msg, found, e := inspect(ctx, q, r, key, opID, hash)
		existing = found
		if e != nil || found != nil {
			return e
		}
		if e = checkConsent(ctx, q, r.Owner, app, res.Locality); e != nil {
			return e
		}
		if r.Task == Summary && !r.Regenerate {
			if _, e = tx.Exec(ctx, `DELETE FROM workspace.ai_operations WHERE tenant_id=$1 AND mailbox_id=$2 AND operation_id=$3 AND status='released'`, r.Owner.TenantID, r.Owner.MailboxID, opID); e != nil {
				return e
			}
		}
		return reserve(ctx, q, r, key, opID, hash, app, res, msg.Generation)
	})
	if err != nil {
		return Outcome{}, err
	}
	if existing != nil {
		return *existing, nil
	}

	// Distinguish queued reservations from attempts that may already have
	// reached the provider. Recovery may release the former without guessing.
	err = s.authorize(ctx, r.Owner, app, r.Task, r.Message)
	if err == nil {
		err = s.tx(ctx, r.Owner, func(q *store.Queries) error {
			current, e := q.AIGetDefault(ctx, r.Task)
			if errors.Is(e, pgx.ErrNoRows) || (e == nil && current != app) {
				return ErrDisabled
			}
			if e != nil {
				return e
			}
			if e = checkConsent(ctx, q, r.Owner, app, res.Locality); e != nil {
				return e
			}
			if key != "" {
				msg, e := q.AIGetMessage(ctx, store.AIGetMessageParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, MessageKey: key})
				if e != nil {
					return e
				}
				if msg.Purged || (r.Task == Summary && !r.Regenerate && msg.Suppressed) {
					return ErrDeleted
				}
			}
			n, e := q.AIDispatch(ctx, store.AIDispatchParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, OperationID: opID})
			if e == nil && n != 1 {
				return ErrConflict
			}
			return e
		})
	}
	if err != nil {
		// Commit acknowledgement might have been lost, but this caller has
		// not handed any content to the provider yet.
		_, saveErr := s.durableFinish(ctx, r.Owner, opID, Receipt{Status: "released"})
		return Outcome{}, errors.Join(err, saveErr)
	}
	reply, callErr := s.provider.Execute(ctx, r.Owner, app, r.Task, opID, res, r.Input)
	if callErr != nil {
		reply = Receipt{Status: "uncertain"}
	}
	out, saveErr := s.durableFinish(ctx, r.Owner, opID, reply)
	return out, errors.Join(callErr, saveErr)
}

func reserve(ctx context.Context, q *store.Queries, r RunRequest, key, opID, hash, app string, res Resolution, generation int64) error {
	hold := store.AIHoldUsageParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, Payer: res.Payer, TokensToHold: res.MaxTokens, CostToHold: res.MaxCostMicros}
	if res.Payer == Company {
		limits, err := q.AIEffectiveBudget(ctx, store.AIEffectiveBudgetParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID})
		if err != nil {
			return err
		}
		if !limits.Initialized {
			return ErrBudgetImport
		}
		if limits.CostMicros > 0 && !res.CostKnown {
			return ErrBudget
		}
		hold.CallLimit, hold.TokenLimit, hold.CostLimit = limits.Calls, limits.Tokens, limits.CostMicros
	}
	if err := q.AIEnsureUsage(ctx, store.AIEnsureUsageParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, Payer: res.Payer}); err != nil {
		return err
	}
	day, err := q.AIHoldUsage(ctx, hold)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBudget
	}
	if err != nil {
		return err
	}
	kind := "task"
	if r.Task == Summary {
		kind = "default"
		if r.Input.Instruction != "" {
			kind = "custom"
		}
	}
	_, err = q.AIInsertOperation(ctx, store.AIInsertOperationParams{TenantID: r.Owner.TenantID, MailboxID: r.Owner.MailboxID, OperationID: opID, RequestHash: hash,
		TaskType: r.Task, AppID: app, ConfigRevision: res.ConfigRevision, Locality: res.Locality, Payer: res.Payer, UsageDay: day, HeldTokens: res.MaxTokens, HeldCostMicros: res.MaxCostMicros, MessageKey: key, Generation: generation, ResultKind: kind})
	return err
}

func (s *Service) durableFinish(ctx context.Context, who Owner, id string, r Receipt) (Outcome, error) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.finish(saveCtx, who, id, r, false)
}

func validCompletedReceipt(op store.WorkspaceAiOperations, r Receipt) bool {
	if !op.Dispatched || !validateResult(op.TaskType, r.Result) {
		return false
	}
	if r.Tokens < 0 || r.Tokens > op.HeldTokens {
		return false
	}
	if r.CostMicros < 0 || r.CostMicros > maxAmount {
		return false
	}
	if op.HeldCostMicros > 0 && r.CostMicros > op.HeldCostMicros {
		return false
	}
	return true
}

func (s *Service) finish(ctx context.Context, who Owner, id string, r Receipt, requireUnsent bool) (Outcome, error) {
	var out Outcome
	var invalid bool
	var ackApp, ackTask string
	err := s.tx(ctx, who, func(q *store.Queries) error {
		op, e := q.AIGetOperation(ctx, store.AIGetOperationParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id})
		if e != nil {
			return e
		}
		if op.Status == "completed" || op.Status == "released" || (requireUnsent && op.Dispatched) {
			out, e = snapshot(ctx, q, op)
			return e
		}
		// Invalid/missing receipts must not release funds or invite a repeat.
		if (r.Status != "completed" && r.Status != "released" && r.Status != "uncertain") ||
			(r.Status == "completed" && !validCompletedReceipt(op, r)) ||
			(r.Status != "completed" && (r.Tokens != 0 || r.CostMicros != 0)) {
			invalid = true
			r = Receipt{Status: "uncertain"}
		}
		out = Outcome{OperationID: id, Status: r.Status}
		if r.Status != "uncertain" {
			var used int64
			if r.Status == "completed" {
				used = 1
			}
			n, e := q.AISettleUsage(ctx, store.AISettleUsageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, UsageDay: op.UsageDay, Payer: op.Payer,
				ReleaseTokens: op.HeldTokens, ReleaseCost: op.HeldCostMicros, UsedCalls: used, UsedTokens: r.Tokens, UsedCost: r.CostMicros})
			if e != nil {
				return e
			}
			if n != 1 {
				return ErrConflict
			}
		}
		n, e := q.AIFinishOperation(ctx, store.AIFinishOperationParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id, Status: r.Status, ActualTokens: r.Tokens, ActualCostMicros: r.CostMicros})
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrConflict
		}
		if op.Dispatched && r.Status != "uncertain" {
			ackApp, ackTask = op.AppID, op.TaskType
		}
		if r.Status != "completed" {
			return nil
		}
		if op.MessageKey != "" {
			msg, e := q.AIGetMessage(ctx, store.AIGetMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: op.MessageKey})
			if e != nil {
				return e
			}
			if msg.Purged || (op.TaskType == Summary && msg.Suppressed && op.Generation != msg.Generation) {
				return nil
			}
			if op.ResultKind == "default" && op.Generation == msg.Generation {
				_, e = q.AIChangeMessage(ctx, store.AIChangeMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: op.MessageKey, DefaultOperation: id})
				if e != nil {
					return e
				}
			}
		}
		out.Result = r.Result
		return q.AIStoreResult(ctx, store.AIStoreResultParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id, Result: r.Result})
	})
	if err == nil && ackApp != "" {
		if a, ok := s.provider.(interface {
			Acknowledge(context.Context, Owner, string, string, string) error
		}); ok {
			// Failure to acknowledge leaves the bounded recovery copy to expire.
			ackCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = a.Acknowledge(ackCtx, who, ackApp, ackTask, id)
			cancel()
		}
	}
	if invalid {
		return out, errors.Join(ErrProvider, err)
	}
	return out, err
}
