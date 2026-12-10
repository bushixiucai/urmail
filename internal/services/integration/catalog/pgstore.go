package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against PostgreSQL integration.catalog_sources.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed catalog Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

var _ Store = (*PGStore)(nil)

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return errors.New("catalog: nil postgres pool")
	}
	return nil
}

const sourceSelectColumns = `id, name, index_url, publisher, public_key_b64, enabled, cached_index, last_synced_at, last_error, created_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSourceRecord(row rowScanner) (SourceRecord, error) {
	var rec SourceRecord
	var cached []byte
	err := row.Scan(
		&rec.ID,
		&rec.Name,
		&rec.IndexURL,
		&rec.Publisher,
		&rec.PublicKeyB64,
		&rec.Enabled,
		&cached,
		&rec.LastSyncedAt,
		&rec.LastError,
		&rec.CreatedAt,
	)
	if err != nil {
		return SourceRecord{}, err
	}
	if len(cached) > 0 {
		rec.CachedIndex = json.RawMessage(cached)
	}
	return rec, nil
}

// AddSource inserts a new catalog source record.
func (s *PGStore) AddSource(ctx context.Context, src SourceRecord) (SourceRecord, error) {
	if err := s.checkPool(); err != nil {
		return SourceRecord{}, err
	}
	row := s.pool.QueryRow(ctx, `
		INSERT INTO integration.catalog_sources (name, index_url, publisher, public_key_b64, enabled)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+sourceSelectColumns,
		src.Name, src.IndexURL, src.Publisher, src.PublicKeyB64, src.Enabled,
	)
	return scanSourceRecord(row)
}

// GetSource retrieves a catalog source by ID.
func (s *PGStore) GetSource(ctx context.Context, id int64) (SourceRecord, error) {
	if err := s.checkPool(); err != nil {
		return SourceRecord{}, err
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+sourceSelectColumns+`
		FROM integration.catalog_sources
		WHERE id = $1`, id,
	)
	rec, err := scanSourceRecord(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return SourceRecord{}, ErrSourceNotFound
	}
	return rec, err
}

// ListSources returns all catalog sources ordered by ID.
func (s *PGStore) ListSources(ctx context.Context) ([]SourceRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+sourceSelectColumns+`
		FROM integration.catalog_sources
		ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SourceRecord
	for rows.Next() {
		rec, err := scanSourceRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteSource deletes a catalog source by ID.
func (s *PGStore) DeleteSource(ctx context.Context, id int64) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM integration.catalog_sources WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSourceNotFound
	}
	return nil
}

// UpdateSourceSync updates cached_index, last_synced_at, and last_error for a source.
func (s *PGStore) UpdateSourceSync(ctx context.Context, id int64, cachedIndex json.RawMessage, syncedAt *time.Time, lastError string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	var cachedParam []byte
	if len(cachedIndex) > 0 {
		cachedParam = cachedIndex
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE integration.catalog_sources
		SET cached_index = COALESCE($2, cached_index),
		    last_synced_at = COALESCE($3, last_synced_at),
		    last_error = $4
		WHERE id = $1`,
		id, cachedParam, syncedAt, lastError,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSourceNotFound
	}
	return nil
}

var _ RatchetStore = (*PGStore)(nil)

// GetIndexRatchet returns the persisted ratchet for indexURL (zero value when none).
func (s *PGStore) GetIndexRatchet(ctx context.Context, indexURL string) (IndexRatchet, error) {
	if err := s.checkPool(); err != nil {
		return IndexRatchet{}, err
	}
	var rat IndexRatchet
	err := s.pool.QueryRow(ctx, `
		SELECT max_sequence, content_digest
		FROM integration.catalog_index_ratchet
		WHERE index_url = $1`, indexURL,
	).Scan(&rat.MaxSequence, &rat.ContentDigest)
	if errors.Is(err, pgx.ErrNoRows) {
		return IndexRatchet{}, nil
	}
	return rat, err
}

// AdvanceIndexRatchet raises the ratchet atomically: a lower sequence never wins,
// and at an equal sequence only an unknown (empty) digest may be filled in.
func (s *PGStore) AdvanceIndexRatchet(ctx context.Context, indexURL string, sequence int64, contentDigest string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO integration.catalog_index_ratchet AS r (index_url, max_sequence, content_digest)
		VALUES ($1, $2, $3)
		ON CONFLICT (index_url) DO UPDATE
		   SET max_sequence   = EXCLUDED.max_sequence,
		       content_digest = EXCLUDED.content_digest,
		       updated_at     = now()
		 WHERE r.max_sequence < EXCLUDED.max_sequence
		    OR (r.max_sequence = EXCLUDED.max_sequence AND r.content_digest = '')`,
		indexURL, sequence, contentDigest,
	)
	return err
}
