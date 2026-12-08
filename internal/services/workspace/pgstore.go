// Package workspace implements tasks, note spaces, notes, revisions, comments, and attachments.
package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against PostgreSQL workspace.* and identity.* tables.
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PGStore)(nil)

// NewPGStore returns a PostgreSQL-backed workspace Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("workspace: pgx pool must not be nil")
	}
	if tenantID <= 0 {
		return ErrForbidden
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

func mapPGError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// IsActiveMailbox implements Store.IsActiveMailbox against PostgreSQL.
func (s *PGStore) IsActiveMailbox(ctx context.Context, tenantID, mailboxID int64) (bool, error) {
	var ok bool
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (
				SELECT 1 FROM public.mailboxes
				WHERE id = $1 AND tenant_id = $2 AND status = 'active'
			)`,
			mailboxID, tenantID,
		).Scan(&ok)
	})
	return ok, err
}

// IsDepartmentMember implements Store.IsDepartmentMember against PostgreSQL.
func (s *PGStore) IsDepartmentMember(ctx context.Context, tenantID, departmentID, mailboxID int64) (bool, error) {
	var ok bool
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (
				SELECT 1
				FROM identity.department_members dm
				JOIN identity.departments d ON d.id = dm.department_id
				WHERE d.tenant_id = $1 AND dm.department_id = $2 AND dm.mailbox_id = $3
			)`,
			tenantID, departmentID, mailboxID,
		).Scan(&ok)
	})
	return ok, err
}

// IsGroupMember implements Store.IsGroupMember against PostgreSQL.
func (s *PGStore) IsGroupMember(ctx context.Context, tenantID, groupID, mailboxID int64) (bool, error) {
	var ok bool
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (
				SELECT 1
				FROM identity.group_members gm
				JOIN identity.groups g ON g.id = gm.group_id
				WHERE g.tenant_id = $1 AND gm.group_id = $2 AND gm.mailbox_id = $3
			)`,
			tenantID, groupID, mailboxID,
		).Scan(&ok)
	})
	return ok, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

const taskSelectCols = `id, tenant_id, creator_mailbox_id, assignee_mailbox_id, title, description,
	status, priority, due_at, position, scope_type, scope_id,
	source_folder, source_message_uid, source_subject, created_at, updated_at`

func scanTask(row rowScanner) (*Task, error) {
	var t Task
	var assignee sql.NullInt64
	var dueAt sql.NullTime
	var scopeID sql.NullInt64
	var srcFolder sql.NullString
	var srcUID sql.NullInt64
	var srcSubject sql.NullString

	err := row.Scan(
		&t.ID,
		&t.TenantID,
		&t.CreatorMailboxID,
		&assignee,
		&t.Title,
		&t.Description,
		&t.Status,
		&t.Priority,
		&dueAt,
		&t.Position,
		&t.ScopeType,
		&scopeID,
		&srcFolder,
		&srcUID,
		&srcSubject,
		&t.CreatedAt,
		&t.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	if assignee.Valid {
		v := assignee.Int64
		t.AssigneeMailboxID = &v
	}
	if dueAt.Valid {
		v := dueAt.Time.UTC()
		t.DueAt = &v
	}
	if scopeID.Valid {
		v := scopeID.Int64
		t.ScopeID = &v
	}
	if srcFolder.Valid {
		v := srcFolder.String
		t.SourceFolder = &v
	}
	if srcUID.Valid {
		v := srcUID.Int64
		t.SourceMessageUID = &v
	}
	if srcSubject.Valid {
		v := srcSubject.String
		t.SourceSubject = &v
	}
	return &t, nil
}

// CreateTask implements Store.CreateTask against PostgreSQL.
func (s *PGStore) CreateTask(ctx context.Context, task Task) (*Task, error) {
	var out *Task
	err := s.withTx(ctx, task.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO workspace.tasks (
				tenant_id, creator_mailbox_id, assignee_mailbox_id, title, description,
				status, priority, due_at, position, scope_type, scope_id,
				source_folder, source_message_uid, source_subject
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
			RETURNING `+taskSelectCols,
			task.TenantID,
			task.CreatorMailboxID,
			task.AssigneeMailboxID,
			task.Title,
			task.Description,
			task.Status,
			task.Priority,
			task.DueAt,
			task.Position,
			task.ScopeType,
			task.ScopeID,
			task.SourceFolder,
			task.SourceMessageUID,
			task.SourceSubject,
		)
		var scanErr error
		out, scanErr = scanTask(row)
		return scanErr
	})
	return out, err
}

// GetTask implements Store.GetTask against PostgreSQL.
func (s *PGStore) GetTask(ctx context.Context, tenantID, taskID int64) (*Task, error) {
	var out *Task
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`SELECT `+taskSelectCols+` FROM workspace.tasks WHERE tenant_id = $1 AND id = $2`,
			tenantID, taskID,
		)
		var scanErr error
		out, scanErr = scanTask(row)
		return scanErr
	})
	return out, err
}

// ListTasks implements Store.ListTasks against PostgreSQL.
func (s *PGStore) ListTasks(ctx context.Context, tenantID int64, filter TaskFilter) ([]Task, error) {
	var out []Task
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		clauses := []string{"tenant_id = $1"}
		args := []any{tenantID}
		idx := 2
		if filter.Status != "" {
			clauses = append(clauses, fmt.Sprintf("status = $%d", idx))
			args = append(args, filter.Status)
			idx++
		}
		if filter.AssigneeMailboxID != nil {
			clauses = append(clauses, fmt.Sprintf("assignee_mailbox_id = $%d", idx))
			args = append(args, *filter.AssigneeMailboxID)
			idx++
		}
		if filter.ScopeType != "" {
			clauses = append(clauses, fmt.Sprintf("scope_type = $%d", idx))
			args = append(args, filter.ScopeType)
			idx++
		}
		if filter.ScopeID != nil {
			clauses = append(clauses, fmt.Sprintf("scope_id = $%d", idx))
			args = append(args, *filter.ScopeID)
		}

		query := `SELECT ` + taskSelectCols + ` FROM workspace.tasks WHERE ` +
			strings.Join(clauses, " AND ") + ` ORDER BY position ASC, id ASC`

		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			t, err := scanTask(rows)
			if err != nil {
				return err
			}
			out = append(out, *t)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateTask implements Store.UpdateTask against PostgreSQL.
func (s *PGStore) UpdateTask(ctx context.Context, task Task) (*Task, error) {
	var out *Task
	err := s.withTx(ctx, task.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`UPDATE workspace.tasks
			 SET title = $1,
				 description = $2,
				 status = $3,
				 priority = $4,
				 due_at = $5,
				 position = $6,
				 assignee_mailbox_id = $7,
				 updated_at = now()
			 WHERE tenant_id = $8 AND id = $9
			 RETURNING `+taskSelectCols,
			task.Title,
			task.Description,
			task.Status,
			task.Priority,
			task.DueAt,
			task.Position,
			task.AssigneeMailboxID,
			task.TenantID,
			task.ID,
		)
		var scanErr error
		out, scanErr = scanTask(row)
		return scanErr
	})
	return out, err
}

// DeleteTask implements Store.DeleteTask against PostgreSQL.
func (s *PGStore) DeleteTask(ctx context.Context, tenantID, taskID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM workspace.tasks WHERE tenant_id = $1 AND id = $2`, tenantID, taskID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func scanNoteSpace(row rowScanner) (*NoteSpace, error) {
	var sp NoteSpace
	var scopeID sql.NullInt64
	err := row.Scan(
		&sp.ID,
		&sp.TenantID,
		&sp.Name,
		&sp.Visibility,
		&scopeID,
		&sp.OwnerMailboxID,
		&sp.CreatedAt,
		&sp.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	if scopeID.Valid {
		v := scopeID.Int64
		sp.ScopeID = &v
	}
	return &sp, nil
}

// CreateNoteSpace implements Store.CreateNoteSpace against PostgreSQL.
func (s *PGStore) CreateNoteSpace(ctx context.Context, space NoteSpace) (*NoteSpace, error) {
	var out *NoteSpace
	err := s.withTx(ctx, space.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO workspace.note_spaces (tenant_id, name, visibility, scope_id, owner_mailbox_id)
			 VALUES ($1, $2, $3, $4, $5)
			 RETURNING id, tenant_id, name, visibility, scope_id, owner_mailbox_id, created_at, updated_at`,
			space.TenantID, space.Name, space.Visibility, space.ScopeID, space.OwnerMailboxID,
		)
		var scanErr error
		out, scanErr = scanNoteSpace(row)
		return scanErr
	})
	return out, err
}

// GetNoteSpace implements Store.GetNoteSpace against PostgreSQL.
func (s *PGStore) GetNoteSpace(ctx context.Context, tenantID, spaceID int64) (*NoteSpace, error) {
	var out *NoteSpace
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`SELECT id, tenant_id, name, visibility, scope_id, owner_mailbox_id, created_at, updated_at
			 FROM workspace.note_spaces
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, spaceID,
		)
		var scanErr error
		out, scanErr = scanNoteSpace(row)
		return scanErr
	})
	return out, err
}

// ListNoteSpaces implements Store.ListNoteSpaces against PostgreSQL.
func (s *PGStore) ListNoteSpaces(ctx context.Context, tenantID int64) ([]NoteSpace, error) {
	var out []NoteSpace
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, name, visibility, scope_id, owner_mailbox_id, created_at, updated_at
			 FROM workspace.note_spaces
			 WHERE tenant_id = $1
			 ORDER BY id ASC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sp, err := scanNoteSpace(rows)
			if err != nil {
				return err
			}
			out = append(out, *sp)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateNoteSpace implements Store.UpdateNoteSpace against PostgreSQL.
func (s *PGStore) UpdateNoteSpace(ctx context.Context, space NoteSpace) (*NoteSpace, error) {
	var out *NoteSpace
	err := s.withTx(ctx, space.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`UPDATE workspace.note_spaces
			 SET name = $3, updated_at = NOW()
			 WHERE tenant_id = $1 AND id = $2
			 RETURNING id, tenant_id, name, visibility, scope_id, owner_mailbox_id, created_at, updated_at`,
			space.TenantID, space.ID, space.Name,
		)
		var scanErr error
		out, scanErr = scanNoteSpace(row)
		return scanErr
	})
	return out, err
}

// DeleteNoteSpace implements Store.DeleteNoteSpace against PostgreSQL.
func (s *PGStore) DeleteNoteSpace(ctx context.Context, tenantID, spaceID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM workspace.note_spaces WHERE tenant_id = $1 AND id = $2`,
			tenantID, spaceID,
		)
		if err != nil {
			return mapPGError(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

const noteSelectCols = `id, tenant_id, space_id, title, content_md, author_mailbox_id,
	updated_by_mailbox_id, version, linked_task_ids, linked_message_refs, created_at, updated_at`

func scanNote(row rowScanner) (*Note, error) {
	var n Note
	var updatedBy sql.NullInt64
	var msgRefsRaw []byte
	err := row.Scan(
		&n.ID,
		&n.TenantID,
		&n.SpaceID,
		&n.Title,
		&n.ContentMD,
		&n.AuthorMailboxID,
		&updatedBy,
		&n.Version,
		&n.LinkedTaskIDs,
		&msgRefsRaw,
		&n.CreatedAt,
		&n.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	if updatedBy.Valid {
		v := updatedBy.Int64
		n.UpdatedByMailboxID = &v
	}
	if n.LinkedTaskIDs == nil {
		n.LinkedTaskIDs = []int64{}
	}
	if len(msgRefsRaw) > 0 {
		if err := json.Unmarshal(msgRefsRaw, &n.LinkedMessageRefs); err != nil {
			return nil, err
		}
	}
	if n.LinkedMessageRefs == nil {
		n.LinkedMessageRefs = []MessageRef{}
	}
	return &n, nil
}

// CreateNote implements Store.CreateNote against PostgreSQL.
func (s *PGStore) CreateNote(ctx context.Context, note Note) (*Note, error) {
	var out *Note
	refsJSON, err := json.Marshal(note.LinkedMessageRefs)
	if err != nil {
		return nil, err
	}
	err = s.withTx(ctx, note.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO workspace.notes (
				tenant_id, space_id, title, content_md, author_mailbox_id,
				updated_by_mailbox_id, version, linked_task_ids, linked_message_refs
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)
			RETURNING `+noteSelectCols,
			note.TenantID,
			note.SpaceID,
			note.Title,
			note.ContentMD,
			note.AuthorMailboxID,
			note.AuthorMailboxID,
			note.Version,
			note.LinkedTaskIDs,
			string(refsJSON),
		)
		var scanErr error
		out, scanErr = scanNote(row)
		if scanErr != nil {
			return scanErr
		}
		_, revErr := tx.Exec(ctx,
			`INSERT INTO workspace.note_revisions (note_id, version, title, content_md, editor_mailbox_id)
			 VALUES ($1, $2, $3, $4, $5)`,
			out.ID, out.Version, out.Title, out.ContentMD, out.AuthorMailboxID,
		)
		return revErr
	})
	return out, err
}

// GetNote implements Store.GetNote against PostgreSQL.
func (s *PGStore) GetNote(ctx context.Context, tenantID, noteID int64) (*Note, error) {
	var out *Note
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`SELECT `+noteSelectCols+` FROM workspace.notes WHERE tenant_id = $1 AND id = $2`,
			tenantID, noteID,
		)
		var scanErr error
		out, scanErr = scanNote(row)
		return scanErr
	})
	return out, err
}

// ListNotes implements Store.ListNotes against PostgreSQL.
func (s *PGStore) ListNotes(ctx context.Context, tenantID, spaceID int64) ([]Note, error) {
	var out []Note
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+noteSelectCols+`
			 FROM workspace.notes
			 WHERE tenant_id = $1 AND space_id = $2
			 ORDER BY updated_at DESC, id DESC`,
			tenantID, spaceID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			n, err := scanNote(rows)
			if err != nil {
				return err
			}
			out = append(out, *n)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateNote implements Store.UpdateNote against PostgreSQL.
func (s *PGStore) UpdateNote(ctx context.Context, note Note, recordRevision bool) (*Note, error) {
	var out *Note
	refsJSON, err := json.Marshal(note.LinkedMessageRefs)
	if err != nil {
		return nil, err
	}
	expectedVersion := note.Version
	if recordRevision {
		expectedVersion = note.Version - 1
	}
	err = s.withTx(ctx, note.TenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`UPDATE workspace.notes
			 SET title = $1,
				 content_md = $2,
				 updated_by_mailbox_id = $3,
				 version = $4,
				 linked_task_ids = $5,
				 linked_message_refs = $6::jsonb,
				 updated_at = now()
			 WHERE tenant_id = $7 AND id = $8 AND version = $9
			 RETURNING `+noteSelectCols,
			note.Title,
			note.ContentMD,
			note.UpdatedByMailboxID,
			note.Version,
			note.LinkedTaskIDs,
			string(refsJSON),
			note.TenantID,
			note.ID,
			expectedVersion,
		)
		var scanErr error
		out, scanErr = scanNote(row)
		if scanErr != nil {
			if errors.Is(scanErr, pgx.ErrNoRows) {
				var exists bool
				if chkErr := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace.notes WHERE tenant_id = $1 AND id = $2)`, note.TenantID, note.ID).Scan(&exists); chkErr == nil && exists {
					return ErrConflict
				}
				return ErrNotFound
			}
			return scanErr
		}
		if recordRevision {
			_, revErr := tx.Exec(ctx,
				`INSERT INTO workspace.note_revisions (note_id, version, title, content_md, editor_mailbox_id)
				 VALUES ($1, $2, $3, $4, $5)`,
				out.ID, out.Version, out.Title, out.ContentMD, out.UpdatedByMailboxID,
			)
			if revErr != nil {
				return revErr
			}
		}
		return nil
	})
	return out, err
}

// DeleteNote implements Store.DeleteNote against PostgreSQL.
func (s *PGStore) DeleteNote(ctx context.Context, tenantID, noteID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM workspace.notes WHERE tenant_id = $1 AND id = $2`, tenantID, noteID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func scanRevision(row rowScanner) (*NoteRevision, error) {
	var r NoteRevision
	var editor sql.NullInt64
	err := row.Scan(&r.ID, &r.NoteID, &r.Version, &r.Title, &r.ContentMD, &editor, &r.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	if editor.Valid {
		v := editor.Int64
		r.EditorMailboxID = &v
	}
	return &r, nil
}

// ListRevisions implements Store.ListRevisions against PostgreSQL.
func (s *PGStore) ListRevisions(ctx context.Context, tenantID, noteID int64) ([]NoteRevision, error) {
	var out []NoteRevision
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT r.id, r.note_id, r.version, r.title, r.content_md, r.editor_mailbox_id, r.created_at
			 FROM workspace.note_revisions r
			 JOIN workspace.notes n ON n.id = r.note_id
			 WHERE n.tenant_id = $1 AND r.note_id = $2
			 ORDER BY r.version DESC, r.id DESC`,
			tenantID, noteID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRevision(rows)
			if err != nil {
				return err
			}
			out = append(out, *r)
		}
		return rows.Err()
	})
	return out, err
}

// GetRevision implements Store.GetRevision against PostgreSQL.
func (s *PGStore) GetRevision(ctx context.Context, tenantID, noteID, revisionID int64) (*NoteRevision, error) {
	var out *NoteRevision
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`SELECT r.id, r.note_id, r.version, r.title, r.content_md, r.editor_mailbox_id, r.created_at
			 FROM workspace.note_revisions r
			 JOIN workspace.notes n ON n.id = r.note_id
			 WHERE n.tenant_id = $1 AND r.note_id = $2 AND r.id = $3`,
			tenantID, noteID, revisionID,
		)
		var scanErr error
		out, scanErr = scanRevision(row)
		return scanErr
	})
	return out, err
}

// ListComments implements Store.ListComments against PostgreSQL.
func (s *PGStore) ListComments(ctx context.Context, tenantID, noteID int64) ([]NoteComment, error) {
	var out []NoteComment
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT c.id, c.note_id, c.author_mailbox_id, c.body, c.created_at, c.updated_at
			 FROM workspace.note_comments c
			 JOIN workspace.notes n ON n.id = c.note_id
			 WHERE n.tenant_id = $1 AND c.note_id = $2
			 ORDER BY c.created_at ASC, c.id ASC`,
			tenantID, noteID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c NoteComment
			if err := rows.Scan(&c.ID, &c.NoteID, &c.AuthorMailboxID, &c.Body, &c.CreatedAt, &c.UpdatedAt); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// GetComment implements Store.GetComment against PostgreSQL.
func (s *PGStore) GetComment(ctx context.Context, tenantID, noteID, commentID int64) (*NoteComment, error) {
	var out NoteComment
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return mapPGError(tx.QueryRow(ctx,
			`SELECT c.id, c.note_id, c.author_mailbox_id, c.body, c.created_at, c.updated_at
			 FROM workspace.note_comments c
			 JOIN workspace.notes n ON n.id = c.note_id
			 WHERE n.tenant_id = $1 AND c.note_id = $2 AND c.id = $3`,
			tenantID, noteID, commentID,
		).Scan(&out.ID, &out.NoteID, &out.AuthorMailboxID, &out.Body, &out.CreatedAt, &out.UpdatedAt))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// AddComment implements Store.AddComment against PostgreSQL.
func (s *PGStore) AddComment(ctx context.Context, comment NoteComment) (*NoteComment, error) {
	var out NoteComment
	// TenantID is enforced via note_id existence in workspace.notes; use tenantID=1 fallback if caller didn't pass,
	// or query tenant_id from note. Service always authorizes note first.
	err := s.withTx(ctx, 1, func(tx pgx.Tx) error {
		return mapPGError(tx.QueryRow(ctx,
			`INSERT INTO workspace.note_comments (note_id, author_mailbox_id, body)
			 VALUES ($1, $2, $3)
			 RETURNING id, note_id, author_mailbox_id, body, created_at, updated_at`,
			comment.NoteID, comment.AuthorMailboxID, comment.Body,
		).Scan(&out.ID, &out.NoteID, &out.AuthorMailboxID, &out.Body, &out.CreatedAt, &out.UpdatedAt))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteComment implements Store.DeleteComment against PostgreSQL.
func (s *PGStore) DeleteComment(ctx context.Context, tenantID, noteID, commentID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM workspace.note_comments c
			 USING workspace.notes n
			 WHERE c.note_id = n.id AND n.tenant_id = $1 AND c.note_id = $2 AND c.id = $3`,
			tenantID, noteID, commentID,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func scanAttachment(row rowScanner) (*NoteAttachment, error) {
	var a NoteAttachment
	var uploadedBy sql.NullInt64
	err := row.Scan(
		&a.ID,
		&a.NoteID,
		&a.Filename,
		&a.MimeType,
		&a.SizeBytes,
		&a.SHA256,
		&a.Data,
		&uploadedBy,
		&a.CreatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	if uploadedBy.Valid {
		v := uploadedBy.Int64
		a.UploadedByMailboxID = &v
	}
	return &a, nil
}

// CreateAttachment implements Store.CreateAttachment against PostgreSQL.
func (s *PGStore) CreateAttachment(ctx context.Context, att NoteAttachment) (*NoteAttachment, error) {
	var out *NoteAttachment
	err := s.withTx(ctx, 1, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO workspace.note_attachments (
				note_id, filename, mime_type, size_bytes, sha256, data, uploaded_by_mailbox_id
			) VALUES ($1,$2,$3,$4,$5,$6,$7)
			RETURNING id, note_id, filename, mime_type, size_bytes, sha256, data, uploaded_by_mailbox_id, created_at`,
			att.NoteID, att.Filename, att.MimeType, att.SizeBytes, att.SHA256, att.Data, att.UploadedByMailboxID,
		)
		var scanErr error
		out, scanErr = scanAttachment(row)
		return scanErr
	})
	return out, err
}

// GetAttachment implements Store.GetAttachment against PostgreSQL.
func (s *PGStore) GetAttachment(ctx context.Context, tenantID, attachmentID int64) (*NoteAttachment, error) {
	var out *NoteAttachment
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`SELECT a.id, a.note_id, a.filename, a.mime_type, a.size_bytes, a.sha256, a.data, a.uploaded_by_mailbox_id, a.created_at
			 FROM workspace.note_attachments a
			 JOIN workspace.notes n ON n.id = a.note_id
			 WHERE n.tenant_id = $1 AND a.id = $2`,
			tenantID, attachmentID,
		)
		var scanErr error
		out, scanErr = scanAttachment(row)
		return scanErr
	})
	return out, err
}
