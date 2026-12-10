package aitask

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// RiskFinding reads an existing verdict after mailbox/source verification.
// Missing evidence, including expired v4 findings, leaves the banner absent.
func (s *Service) RiskFinding(ctx context.Context, who Owner, folder string, uid, validity uint32) (*webmail.PhishingFinding, error) {
	if validity == 0 {
		return nil, nil //nolint:nilnil // No applicable verdict leaves the mailbox banner absent.
	}
	msg := NativeMessage(folder, uid, validity)
	key, err := msg.key()
	if err != nil {
		return nil, err
	}
	var raw []byte
	var at time.Time
	err = s.tx(ctx, who, func(q *store.Queries) error {
		r, e := q.AILatestRisk(ctx, store.AILatestRiskParams{TenantID: who.TenantID, MailboxID: who.MailboxID, MessageKey: key})
		if errors.Is(e, pgx.ErrNoRows) {
			prior, lookup := q.AIImportedRisk(ctx, store.AIImportedRiskParams{TenantID: who.TenantID, MailboxID: who.MailboxID, Folder: msg.Folder, SourceUid: msg.NativeID, SourceValidity: msg.Version})
			if lookup != nil {
				return lookup
			}
			raw, at = prior.Result, time.Unix(prior.UpdatedAt, 0).UTC()
			return nil
		}
		if e == nil {
			raw, at = r.Result, time.Unix(r.UpdatedAt, 0).UTC()
		}
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // No applicable verdict leaves the mailbox banner absent.
	}
	if err != nil {
		return nil, err
	}
	if !validateResult(Risk, raw) {
		return nil, ErrProvider
	}
	var out webmail.PhishingFinding
	if err = json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	out.AnalyzedAt = at
	return &out, nil
}

// RecoverDue probes receipts without sending content. Multiple gateway
// replicas may inspect the same operation; settlement remains transactional.
func (s *Service) RecoverDue(ctx context.Context) error {
	rows, err := store.New(s.pool).AIDueForRecovery(ctx)
	if err != nil {
		return err
	}
	var first error
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
		who := Owner{TenantID: row.TenantID, MailboxID: row.MailboxID}
		_, e := s.Reconcile(lookup, who, row.OperationID)
		cancel()
		if e != nil {
			// Move the metadata-only probe forward so sustained outages in one
			// provider cannot starve the remaining rows in the next sweep.
			_, _ = s.durableFinish(ctx, who, row.OperationID, Receipt{Status: "uncertain"})
			if first == nil {
				first = e
			}
		}
	}
	return first
}

// VerifyNativeMailbox receives an authenticated mailbox connection from the
// inbound watcher. Only definitive disappearance or UIDVALIDITY change may
// purge data. Transport and temporary access failures retain the results.
func (s *Service) VerifyNativeMailbox(ctx context.Context, who Owner, exists func(context.Context, string, uint32, uint32) (bool, error)) error {
	var checks []store.AIClaimNativeChecksRow
	err := s.tx(ctx, who, func(q *store.Queries) error {
		var e error
		checks, e = q.AIClaimNativeChecks(ctx, store.AIClaimNativeChecksParams{TenantID: who.TenantID, MailboxID: who.MailboxID})
		return e
	})
	if err != nil {
		return err
	}
	for _, c := range checks {
		uid, e := strconv.ParseUint(c.SourceUid, 10, 32)
		if e != nil {
			return e
		}
		v, e := strconv.ParseUint(c.SourceValidity, 10, 32)
		if e != nil {
			return e
		}
		found, e := exists(ctx, c.SourceFolder, uint32(uid), uint32(v))
		if e != nil {
			return e
		}
		if !found {
			if e = s.PurgeMessage(ctx, who, NativeMessage(c.SourceFolder, uint32(uid), uint32(v))); e != nil {
				return e
			}
		}
	}
	return nil
}
