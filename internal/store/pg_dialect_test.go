package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type dialectProbe struct {
	query string
	args  []any
}

func (p *dialectProbe) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	p.query, p.args = query, append([]any(nil), args...)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}
func (*dialectProbe) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}
func (*dialectProbe) QueryRow(context.Context, string, ...any) pgx.Row {
	return errorProbeRow{err: errors.New("unexpected QueryRow")}
}

type errorProbeRow struct{ err error }

func (r errorProbeRow) Scan(...any) error { return r.err }

func TestPostgresCompatibleDBTXAdaptsTimestampArgs(t *testing.T) {
	ctx := context.Background()
	probe := &dialectProbe{}
	db := PostgresCompatibleDBTX(probe)

	micros := time.Date(2026, time.November, 21, 12, 0, 0, 123000, time.UTC).UnixMicro()
	if _, err := db.Exec(ctx, "-- name: CreateSession :one\nINSERT INTO sessions VALUES($1)", "id", int64(7), "csrf", nil, nil, micros, "host", int64(1), "hash", int64(1)); err != nil {
		t.Fatal(err)
	}
	got, ok := probe.args[5].(time.Time)
	if !ok || !got.Equal(time.UnixMicro(micros).UTC()) {
		t.Fatalf("PG timestamp arg = %#v, want time.Time for %d micros", probe.args[5], micros)
	}
}

type nilRowsProbe struct{ dialectProbe }

func (*nilRowsProbe) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }

func TestPostgresCompatibleDBTXFailsClosedOnNilRowsHandle(t *testing.T) {
	db := PostgresCompatibleDBTX(&nilRowsProbe{})
	ctx := context.Background()
	if _, err := db.Query(ctx, "SELECT 1"); !errors.Is(err, errNilPGXRows) {
		t.Fatalf("Query with nil rows err=%v, want errNilPGXRows", err)
	}
	var value any
	if err := db.QueryRow(ctx, "SELECT 1").Scan(&value); !errors.Is(err, errNilPGXRows) {
		t.Fatalf("QueryRow with nil rows err=%v, want errNilPGXRows", err)
	}
}

type errReachProbe struct {
	dialectProbe
	err error
}

func (p *errReachProbe) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, p.err
}

func TestPGDBTXExecutesDNSWorkflowWithoutManifestError(t *testing.T) {
	sentinel := errors.New("reached inner pg dbtx")
	probe := &errReachProbe{err: sentinel}
	q := New(PostgresCompatibleDBTX(probe))
	_, err := q.ListPlatformDNSCredentials(context.Background(), 1)
	if !errors.Is(err, sentinel) {
		t.Fatalf("ListPlatformDNSCredentials err=%v, want %v", err, sentinel)
	}
}

func TestNewCompatWrapsPostgresDialect(t *testing.T) {
	sentinel := errors.New("reached inner pg dbtx")
	probe := &errReachProbe{err: sentinel}
	q := NewCompat(probe)
	if _, ok := q.db.(postgresDialectMarker); !ok {
		t.Fatalf("NewCompat did not wrap DBTX with postgresDialectMarker: %T", q.db)
	}
	_, err := q.ListPlatformDNSCredentials(context.Background(), 1)
	if !errors.Is(err, sentinel) {
		t.Fatalf("ListPlatformDNSCredentials err=%v, want %v", err, sentinel)
	}
}
