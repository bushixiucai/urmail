package send

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TransactionalMessage represents a row in messaging.transactional_messages.
type TransactionalMessage struct {
	ID                int64
	TenantID          int64
	SenderAddress     string
	Recipient         string
	Subject           string
	Status            string
	ProviderMessageID string
	CreatedAt         time.Time
}

// PGStore provides PostgreSQL persistence for messaging.transactional_messages
// and messaging.transactional_senders with tenant RLS enforced via SET LOCAL.
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Directory = (*PGStore)(nil)

// NewPGStore returns a PostgreSQL-backed store for transactional messaging.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// LookupMailbox resolves a tenant mailbox by address for send authorization.
func (s *PGStore) LookupMailbox(ctx context.Context, tenantID int64, address string) (*MailboxRecord, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	if addr == "" {
		return nil, nil //nolint:nilnil // empty address means no mailbox match
	}
	var rec MailboxRecord
	var found bool
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, user_id, address, status, send_enabled
			 FROM public.mailboxes
			 WHERE tenant_id = $1 AND lower(address) = $2`,
			tenantID, addr,
		).Scan(&rec.ID, &rec.TenantID, &rec.UserID, &rec.Address, &status, &rec.Active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rec.Active = rec.Active && status == "active"
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &rec, nil
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("send: pgx pool must not be nil")
	}
	if tenantID <= 0 {
		return ErrUnauthorized
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// LookupTransactionalSender resolves an enabled transactional sender and its
// domain verification status for tenantID.
func (s *PGStore) LookupTransactionalSender(ctx context.Context, tenantID int64, address string) (*TransactionalSenderRecord, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	if addr == "" {
		return nil, nil //nolint:nilnil // empty address means no transactional sender match
	}
	var rec TransactionalSenderRecord
	var found bool
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT ts.id, ts.tenant_id, ts.domain_id, ts.address,
			        (d.status = 'active') AS domain_verified,
			        ts.rate_limit_per_min, ts.daily_quota, ts.enabled
			 FROM messaging.transactional_senders ts
			 JOIN public.domains d
			   ON d.id = ts.domain_id AND d.tenant_id = ts.tenant_id
			 WHERE ts.tenant_id = $1 AND lower(ts.address) = $2`,
			tenantID, addr,
		).Scan(
			&rec.ID,
			&rec.TenantID,
			&rec.DomainID,
			&rec.Address,
			&rec.DomainVerified,
			&rec.RateLimitPerMin,
			&rec.DailyQuota,
			&rec.Enabled,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &rec, nil
}

// RecordTransactionalMessage inserts a row into messaging.transactional_messages.
func (s *PGStore) RecordTransactionalMessage(ctx context.Context, msg TransactionalMessage) (TransactionalMessage, error) {
	var out TransactionalMessage
	err := s.withTenantTx(ctx, msg.TenantID, func(tx pgx.Tx) error {
		var providerID *string
		if msg.ProviderMessageID != "" {
			p := msg.ProviderMessageID
			providerID = &p
		}
		return tx.QueryRow(ctx,
			`INSERT INTO messaging.transactional_messages
			 (tenant_id, sender_address, recipient, subject, status, provider_message_id)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 RETURNING id, tenant_id, sender_address, recipient, subject, status,
			           COALESCE(provider_message_id, ''), created_at`,
			msg.TenantID, msg.SenderAddress, msg.Recipient, msg.Subject, msg.Status, providerID,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.SenderAddress,
			&out.Recipient,
			&out.Subject,
			&out.Status,
			&out.ProviderMessageID,
			&out.CreatedAt,
		)
	})
	return out, err
}

// ListTransactionalMessages lists recent transactional messages for tenantID.
func (s *PGStore) ListTransactionalMessages(ctx context.Context, tenantID int64, limit int) ([]TransactionalMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	var out []TransactionalMessage
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, sender_address, recipient, subject, status,
			        COALESCE(provider_message_id, ''), created_at
			 FROM messaging.transactional_messages
			 WHERE tenant_id = $1
			 ORDER BY created_at DESC, id DESC
			 LIMIT $2`,
			tenantID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var msg TransactionalMessage
			if err := rows.Scan(
				&msg.ID,
				&msg.TenantID,
				&msg.SenderAddress,
				&msg.Recipient,
				&msg.Subject,
				&msg.Status,
				&msg.ProviderMessageID,
				&msg.CreatedAt,
			); err != nil {
				return err
			}
			out = append(out, msg)
		}
		return rows.Err()
	})
	return out, err
}
