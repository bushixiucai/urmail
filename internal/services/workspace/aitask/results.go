package aitask

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/store"
)

// Reconcile never re-executes a request. Queued attempts abandoned before
// dispatch are released; submitted attempts must be proved by the provider.
func (s *Service) Reconcile(ctx context.Context, who Owner, id string) (Outcome, error) {
	var op store.WorkspaceAiOperations
	var current Outcome
	err := s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		op, e = q.AIGetOperation(ctx, store.AIGetOperationParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id})
		if e != nil {
			return e
		}
		current, e = snapshot(ctx, q, op)
		return e
	})
	if err != nil {
		return Outcome{}, err
	}
	if op.Status == "completed" || op.Status == "released" {
		return current, nil
	}
	// Never release a reservation belonging to a live caller between its
	// reservation and dispatch commits.
	if op.Status == "reserved" && time.Since(time.Unix(op.UpdatedAt, 0)) < 2*time.Minute {
		return current, nil
	}
	if !op.Dispatched {
		return s.finish(ctx, who, id, Receipt{Status: "released"}, true)
	}
	if s.provider == nil {
		return current, ErrDisabled
	}
	rcpt, e := s.provider.Reconcile(ctx, who, op.AppID, op.TaskType, id)
	if e != nil {
		return current, e
	}
	return s.durableFinish(ctx, who, id, rcpt)
}

// Summaries lists saved versions visible to the owner of the original message.
func (s *Service) Summaries(ctx context.Context, who Owner, msg Message) (out []store.AIListSummariesRow, err error) {
	key, err := msg.key()
	if err != nil {
		return nil, err
	}
	if err = s.authorize(ctx, who, "", Summary, &msg); err != nil {
		return nil, err
	}
	err = s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		out, e = q.AIListSummaries(ctx, store.AIListSummariesParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key})
		return e
	})
	return
}

// SetDefaultSummary selects an existing completed summary as the default.
func (s *Service) SetDefaultSummary(ctx context.Context, who Owner, msg Message, id string) error {
	key, err := msg.key()
	if err != nil {
		return err
	}
	if err = s.authorize(ctx, who, "", Summary, &msg); err != nil {
		return err
	}
	return s.tx(ctx, who, func(q *store.Queries) error {
		op, e := q.AIGetOperation(ctx, store.AIGetOperationParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id})
		if e != nil {
			return e
		}
		if op.MessageKey != key || op.TaskType != Summary || op.Status != "completed" {
			return ErrInvalid
		}
		if _, e = q.AIGetResult(ctx, store.AIGetResultParams{TenantID: who.TenantID, MailboxID: who.MailboxID, OperationID: id}); e != nil {
			return e
		}
		_, e = q.AIChangeMessage(ctx, store.AIChangeMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key, DefaultOperation: id})
		return e
	})
}

// DeleteSummary removes a saved version and suppresses automatic regeneration of a deleted default.
func (s *Service) DeleteSummary(ctx context.Context, who Owner, msg Message, id string) error {
	key, err := msg.key()
	if err != nil {
		return err
	}
	if err = s.authorize(ctx, who, "", Summary, &msg); err != nil {
		return err
	}
	return s.tx(ctx, who, func(q *store.Queries) error {
		state, e := q.AIGetMessage(ctx, store.AIGetMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key})
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if _, e = q.AIDeleteSummary(ctx, store.AIDeleteSummaryParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key, OperationID: id}); e != nil {
			return e
		}
		if state.DefaultOperation != id || state.Purged {
			return nil
		}
		_, e = q.AIChangeMessage(ctx, store.AIChangeMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key, Suppressed: true})
		return e
	})
}

// PurgeMessage is an internal hook for confirmed permanent source deletion.
// The tombstone prevents delayed work from recreating content.
func (s *Service) PurgeMessage(ctx context.Context, who Owner, msg Message) error {
	key, err := msg.key()
	if err != nil {
		return err
	}
	return s.tx(ctx, who, func(q *store.Queries) error {
		if e := q.AIEnsureMessage(ctx, store.AIEnsureMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key}); e != nil {
			return e
		}
		if _, e := q.AIChangeMessage(ctx, store.AIChangeMessageParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key, Suppressed: true, Purged: true}); e != nil {
			return e
		}
		if msg.Source == "imap" && msg.Account == "native" {
			if e := q.AIDeleteImportedRisk(ctx, store.AIDeleteImportedRiskParams{TenantID: who.TenantID, MailboxID: who.MailboxID, Folder: msg.Folder, SourceUid: msg.NativeID, SourceValidity: msg.Version}); e != nil {
				return e
			}
		}
		return q.AIDeleteMessageResults(ctx, store.AIDeleteMessageResultsParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key})
	})
}

// Usage returns daily company and personal usage for this mailbox.
func (s *Service) Usage(ctx context.Context, who Owner) (rows []store.WorkspaceAiDailyUsage, err error) {
	err = s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		rows, e = q.AIDailyUsage(ctx, store.AIDailyUsageParams{TenantID: who.TenantID, MailboxID: who.MailboxID})
		return e
	})
	return
}

// Audit returns the mailbox operation journal without message contents.
func (s *Service) Audit(ctx context.Context, who Owner, limit int32) (rows []store.AIListAuditRow, err error) {
	if limit <= 0 || limit > 200 {
		return nil, ErrInvalid
	}
	err = s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		rows, e = q.AIListAudit(ctx, store.AIListAuditParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MaxRows: limit})
		return e
	})
	return
}

// GetBudget reads the effective mailbox override or site budget.
func (s *Service) GetBudget(ctx context.Context, who Owner) (store.AIEffectiveBudgetRow, error) {
	if s == nil || s.pool == nil || who.TenantID <= 0 || who.MailboxID < 0 {
		return store.AIEffectiveBudgetRow{}, ErrInvalid
	}
	return store.New(s.pool).AIEffectiveBudget(ctx, store.AIEffectiveBudgetParams{TenantID: who.TenantID, MailboxID: who.MailboxID})
}
