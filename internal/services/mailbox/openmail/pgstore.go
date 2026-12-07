package openmail

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against mailbox.openmail_* PostgreSQL tables
// with tenant RLS enforced via transaction-local SET LOCAL.
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PGStore)(nil)

// NewPGStore returns a PostgreSQL-backed OpenMail Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("openmail: pgx pool must not be nil")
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

func normalizeLimit(limit int) int {
	if limit <= 0 || limit > 200 {
		return 50
	}
	return limit
}

func normalizeOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

// ListFolders returns folders belonging to mailboxID.
func (s *PGStore) ListFolders(ctx context.Context, tenantID, mailboxID int64) ([]Folder, error) {
	var out []Folder
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, mailbox_id, name, special_use, unread_count, total_count
			 FROM mailbox.openmail_folders
			 WHERE tenant_id = $1 AND mailbox_id = $2
			 ORDER BY id ASC`,
			tenantID, mailboxID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Folder
			if err := rows.Scan(&f.ID, &f.TenantID, &f.MailboxID, &f.Name, &f.SpecialUse, &f.UnreadCount, &f.TotalCount); err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// ListThreads lists message threads in mailboxID.
func (s *PGStore) ListThreads(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Thread, error) {
	var out []Thread
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, mailbox_id, subject, message_count, unread_count, last_active_at
			 FROM mailbox.openmail_threads
			 WHERE tenant_id = $1 AND mailbox_id = $2
			 ORDER BY last_active_at DESC, id DESC
			 LIMIT $3 OFFSET $4`,
			tenantID, mailboxID, normalizeLimit(opts.Limit), normalizeOffset(opts.Offset),
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Thread
			if err := rows.Scan(&t.ID, &t.TenantID, &t.MailboxID, &t.Subject, &t.MessageCount, &t.UnreadCount, &t.LastActiveAt); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// GetThread fetches a single thread by ID from mailboxID.
func (s *PGStore) GetThread(ctx context.Context, tenantID, mailboxID, threadID int64) (*Thread, error) {
	var t Thread
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, mailbox_id, subject, message_count, unread_count, last_active_at
			 FROM mailbox.openmail_threads
			 WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3`,
			tenantID, mailboxID, threadID,
		).Scan(&t.ID, &t.TenantID, &t.MailboxID, &t.Subject, &t.MessageCount, &t.UnreadCount, &t.LastActiveAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListMessages lists messages in mailboxID matching opts.
func (s *PGStore) ListMessages(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Message, error) {
	var out []Message
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, mailbox_id, thread_id, folder_id, sender, recipients,
			        subject, snippet, text_body, html_body, is_read, is_starred, is_archived, is_spam, received_at
			 FROM mailbox.openmail_messages
			 WHERE tenant_id = $1 AND mailbox_id = $2 AND ($3 = 0 OR folder_id = $3)
			 ORDER BY received_at DESC, id DESC
			 LIMIT $4 OFFSET $5`,
			tenantID, mailboxID, opts.FolderID, normalizeLimit(opts.Limit), normalizeOffset(opts.Offset),
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m Message
			if err := rows.Scan(
				&m.ID, &m.TenantID, &m.MailboxID, &m.ThreadID, &m.FolderID,
				&m.From, &m.To, &m.Subject, &m.Snippet, &m.TextBody, &m.HTMLBody,
				&m.Read, &m.Starred, &m.Archived, &m.Spam, &m.ReceivedAt,
			); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// GetMessage fetches a single message by ID from mailboxID.
func (s *PGStore) GetMessage(ctx context.Context, tenantID, mailboxID, messageID int64) (*Message, error) {
	var m Message
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, mailbox_id, thread_id, folder_id, sender, recipients,
			        subject, snippet, text_body, html_body, is_read, is_starred, is_archived, is_spam, received_at
			 FROM mailbox.openmail_messages
			 WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3`,
			tenantID, mailboxID, messageID,
		).Scan(
			&m.ID, &m.TenantID, &m.MailboxID, &m.ThreadID, &m.FolderID,
			&m.From, &m.To, &m.Subject, &m.Snippet, &m.TextBody, &m.HTMLBody,
			&m.Read, &m.Starred, &m.Archived, &m.Spam, &m.ReceivedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// GetAttachment fetches a message attachment by ID from mailboxID.
func (s *PGStore) GetAttachment(ctx context.Context, tenantID, mailboxID, messageID, attachmentID int64) (*Attachment, error) {
	var a Attachment
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, mailbox_id, message_id, filename, content_type, size_bytes, content
			 FROM mailbox.openmail_attachments
			 WHERE tenant_id = $1 AND mailbox_id = $2 AND message_id = $3 AND id = $4`,
			tenantID, mailboxID, messageID, attachmentID,
		).Scan(&a.ID, &a.TenantID, &a.MailboxID, &a.MessageID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.Content)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateMessageFlags updates flags on a message in mailboxID.
func (s *PGStore) UpdateMessageFlags(ctx context.Context, tenantID, mailboxID, messageID int64, flags FlagsUpdate) (*Message, error) {
	var m Message
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		sets := make([]string, 0, 4)
		args := []any{tenantID, mailboxID, messageID}
		idx := 4
		if flags.Read != nil {
			sets = append(sets, fmt.Sprintf("is_read = $%d", idx))
			args = append(args, *flags.Read)
			idx++
		}
		if flags.Starred != nil {
			sets = append(sets, fmt.Sprintf("is_starred = $%d", idx))
			args = append(args, *flags.Starred)
			idx++
		}
		if flags.Archive != nil {
			sets = append(sets, fmt.Sprintf("is_archived = $%d", idx))
			args = append(args, *flags.Archive)
			idx++
		}
		if flags.Spam != nil {
			sets = append(sets, fmt.Sprintf("is_spam = $%d", idx))
			args = append(args, *flags.Spam)
		}
		if len(sets) == 0 {
			return ErrInvalidInput
		}
		query := fmt.Sprintf(
			`UPDATE mailbox.openmail_messages
			 SET %s
			 WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3
			 RETURNING id, tenant_id, mailbox_id, thread_id, folder_id, sender, recipients,
			           subject, snippet, text_body, html_body, is_read, is_starred, is_archived, is_spam, received_at`,
			strings.Join(sets, ", "),
		)
		err := tx.QueryRow(ctx, query, args...).Scan(
			&m.ID, &m.TenantID, &m.MailboxID, &m.ThreadID, &m.FolderID,
			&m.From, &m.To, &m.Subject, &m.Snippet, &m.TextBody, &m.HTMLBody,
			&m.Read, &m.Starred, &m.Archived, &m.Spam, &m.ReceivedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ListContacts lists contacts belonging to mailboxID.
func (s *PGStore) ListContacts(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Contact, error) {
	var out []Contact
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, mailbox_id, name, email, phone, notes
			 FROM mailbox.openmail_contacts
			 WHERE tenant_id = $1 AND mailbox_id = $2
			 ORDER BY id ASC
			 LIMIT $3 OFFSET $4`,
			tenantID, mailboxID, normalizeLimit(opts.Limit), normalizeOffset(opts.Offset),
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Contact
			if err := rows.Scan(&c.ID, &c.TenantID, &c.MailboxID, &c.Name, &c.Email, &c.Phone, &c.Notes); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// CreateContact creates a new contact in mailboxID.
func (s *PGStore) CreateContact(ctx context.Context, tenantID, mailboxID int64, c Contact) (Contact, error) {
	var out Contact
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO mailbox.openmail_contacts (tenant_id, mailbox_id, name, email, phone, notes)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 RETURNING id, tenant_id, mailbox_id, name, email, phone, notes`,
			tenantID, mailboxID, c.Name, c.Email, c.Phone, c.Notes,
		).Scan(&out.ID, &out.TenantID, &out.MailboxID, &out.Name, &out.Email, &out.Phone, &out.Notes)
	})
	return out, err
}

// ListCalendarEvents lists calendar events belonging to mailboxID.
func (s *PGStore) ListCalendarEvents(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]CalendarEvent, error) {
	var out []CalendarEvent
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, mailbox_id, title, description, location, start_at, end_at, all_day
			 FROM mailbox.openmail_calendar_events
			 WHERE tenant_id = $1 AND mailbox_id = $2
			 ORDER BY start_at ASC, id ASC
			 LIMIT $3 OFFSET $4`,
			tenantID, mailboxID, normalizeLimit(opts.Limit), normalizeOffset(opts.Offset),
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev CalendarEvent
			if err := rows.Scan(&ev.ID, &ev.TenantID, &ev.MailboxID, &ev.Title, &ev.Description, &ev.Location, &ev.StartAt, &ev.EndAt, &ev.AllDay); err != nil {
				return err
			}
			out = append(out, ev)
		}
		return rows.Err()
	})
	return out, err
}

// CreateCalendarEvent creates a new calendar event in mailboxID.
func (s *PGStore) CreateCalendarEvent(ctx context.Context, tenantID, mailboxID int64, ev CalendarEvent) (CalendarEvent, error) {
	var out CalendarEvent
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO mailbox.openmail_calendar_events (tenant_id, mailbox_id, title, description, location, start_at, end_at, all_day)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING id, tenant_id, mailbox_id, title, description, location, start_at, end_at, all_day`,
			tenantID, mailboxID, ev.Title, ev.Description, ev.Location, ev.StartAt, ev.EndAt, ev.AllDay,
		).Scan(&out.ID, &out.TenantID, &out.MailboxID, &out.Title, &out.Description, &out.Location, &out.StartAt, &out.EndAt, &out.AllDay)
	})
	return out, err
}
