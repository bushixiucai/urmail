package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/db/isolation"
)

// errNilPGXRows is returned when the PostgreSQL handle reports success without
// a rows object. Scan cannot describe columns on a nil handle, so this fails
// closed instead of dereferencing it.
var errNilPGXRows = errors.New("store: PostgreSQL dialect received a nil rows handle")

// postgresTimestampArgIndexes maps sqlc query names whose PostgreSQL parameter
// is timestamptz while the Go generated signature uses int64 unix microseconds.
var postgresTimestampArgIndexes = map[string][]int{
	"ListAuditLogsByTenant":                  {5, 6, 8},
	"ExportAuditLogsByTenant":                {5, 6},
	"ConversationReadOlderCount":             {5},
	"ConversationReadWindow":                 {1},
	"CountDeliveryEventsByStatus":            {1},
	"CreateComplianceGrant":                  {3},
	"CreateSession":                          {5},
	"PlatformAdvanceCollectorCheckpoint":     {5},
	"PlatformBindSchedulingEvent":            {5},
	"PlatformBrandHostCertificateTransition": {4},
	"PlatformCreateAnnouncement":             {4, 5},
	"PlatformCreateMailboxAppPassword":       {6},
	"PlatformCreateMailboxScheduledSend":     {5},
	"PlatformFindTLSReportFingerprint":       {4, 5},
	"PlatformInsertBrandHostChallenge":       {3},
	"PlatformInsertEvent":                    {7, 8},
	"PlatformListCalendarEventsPage":         {3, 4},
	"PlatformListEvents":                     {2, 3},
	"PlatformPutDeliveryQueueContext":        {7},
	"PlatformQueueAuthenticatedTenant":       {3},
	"PlatformRecordCollectedDeliveryEvent":   {13},
	"PlatformRecordTLSReport":                {5, 6},
	"PlatformRequeueMailboxScheduledSend":    {0},
	"PlatformRescheduleMailboxScheduledSend": {0},
	"PlatformScheduleCalendarReminder":       {4},
	"PlatformSetBrandHostLifecycle":          {3, 4, 5},
	"PlatformUpdateAnnouncement":             {5, 6},
	"PlatformUpdateEvent":                    {3, 4},
	"PlatformUpdateTLSCertificateStatus":     {2, 3, 6},
	"PlatformUpsertMailboxForwardingTarget":  {3, 5},
	"PlatformUpsertMailboxSnooze":            {5},
	"PlatformVerifyBrandHostProof":           {1},
	"RecordDeliveryEvent":                    {13},
	"SetMailboxImportJob":                    {4},
	"TenantDeliveryOutcomeCounts":            {1, 2},
	"UpdateDomainStatus":                     {3},
	"UpdateTLSCertificateStatus":             {3, 4, 7},
	"UpsertTLSCertificate":                   {8, 9, 13},
}

func adaptPostgresArgs(method string, args []any) []any {
	indexes := postgresTimestampArgIndexes[method]
	if len(indexes) == 0 {
		return args
	}
	out := append([]any(nil), args...)
	for _, index := range indexes {
		if index >= len(out) {
			continue
		}
		switch value := out[index].(type) {
		case int64:
			if value == 0 {
				out[index] = nil
			} else {
				out[index] = time.UnixMicro(value).UTC()
			}
		case sql.NullInt64:
			if value.Valid {
				out[index] = time.UnixMicro(value.Int64).UTC()
			} else {
				out[index] = nil
			}
		}
	}
	return out
}

type postgresDialectMarker interface{ isPostgresDialect() }

// PostgresCompatibleDBTX adapts int64 microsecond timestamp args/scans to native PostgreSQL timestamptz.
func PostgresCompatibleDBTX(tx DBTX) DBTX {
	if tx == nil {
		panic("store.PostgresCompatibleDBTX: nil DBTX")
	}
	if _, ok := tx.(postgresDialectMarker); ok {
		return tx
	}
	return &pgDialectDBTX{inner: tx}
}

// NewCompat constructs *Queries wrapped with PostgresCompatibleDBTX so
// int64 unix-microsecond timestamps adapt cleanly to PostgreSQL timestamptz.
func NewCompat(tx DBTX) *Queries {
	return New(PostgresCompatibleDBTX(tx))
}

type pgDialectDBTX struct{ inner DBTX }

func (*pgDialectDBTX) isPostgresDialect() {}

func sqlcQueryName(query string) (string, bool) {
	const prefix = "-- name: "
	if !strings.HasPrefix(query, prefix) {
		return "", false
	}
	rest := query[len(prefix):]
	idx := strings.IndexAny(rest, " \t\r\n")
	if idx <= 0 {
		return "", false
	}
	return rest[:idx], true
}

// checkQueryScope applies the scope contracts of cross-mailbox workers before
// dispatch to a pooled connection that can have PostgreSQL BYPASSRLS.
func checkQueryScope(ctx context.Context, method string, args []any) error {
	scope, bound := isolation.ScopeFromContext(ctx)
	switch method {
	case "PlatformGetLegacyScheduledCopy", "PlatformHoldUnauthorizedScheduledCopies":
		// Only the scheduled-mail worker is allowed to recover legacy copies.
		if !bound || scope.Scope != isolation.ScopePlatform {
			return isolation.ErrPlatformScopeRequired
		}
	case "PlatformListSieveScripts", "PlatformListDomains", "PlatformGetCollectorCheckpoint":
		// Trusted system callers also invoke these read-only queries without
		// a request scope. A bound caller must have the platform capability.
		if bound && scope.Scope != isolation.ScopePlatform {
			return isolation.ErrPlatformScopeRequired
		}
	case "GetMailboxByID":
		if bound && scope.Scope == isolation.ScopeTenant {
			if scope.TenantID <= 0 {
				return isolation.ErrMissingTenantScope
			}
			if len(args) == 0 || args[0] != scope.TenantID {
				return isolation.ErrCrossTenantAccess
			}
		}
	}
	return nil
}

func (p *pgDialectDBTX) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	method, _ := sqlcQueryName(query)
	if err := checkQueryScope(ctx, method, args); err != nil {
		return pgconn.CommandTag{}, err
	}
	return p.inner.Exec(ctx, query, adaptPostgresArgs(method, args)...)
}

func (p *pgDialectDBTX) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	method, _ := sqlcQueryName(query)
	if err := checkQueryScope(ctx, method, args); err != nil {
		return nil, err
	}
	rows, err := p.inner.Query(ctx, query, adaptPostgresArgs(method, args)...)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errNilPGXRows
	}
	return pgDialectRows{Rows: rows}, nil
}

func (p *pgDialectDBTX) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	method, _ := sqlcQueryName(query)
	if err := checkQueryScope(ctx, method, args); err != nil {
		return pgErrorRow{err: err}
	}
	rows, err := p.inner.Query(ctx, query, adaptPostgresArgs(method, args)...)
	if err != nil {
		return pgErrorRow{err: err}
	}
	if rows == nil {
		return pgErrorRow{err: errNilPGXRows}
	}
	return pgDialectRow{rows: pgDialectRows{Rows: rows}}
}

func (p *pgDialectDBTX) Begin(ctx context.Context) (pgx.Tx, error) {
	beginner, ok := p.inner.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return nil, errors.New("store: underlying PostgreSQL DBTX does not support Begin")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &pgDialectTx{Tx: tx, dbtx: &pgDialectDBTX{inner: tx}}, nil
}

type pgDialectTx struct {
	pgx.Tx
	dbtx *pgDialectDBTX
}

func (*pgDialectTx) isPostgresDialect() {}

func (t *pgDialectTx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return t.dbtx.Exec(ctx, query, args...)
}
func (t *pgDialectTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	return t.dbtx.Query(ctx, query, args...)
}
func (t *pgDialectTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return t.dbtx.QueryRow(ctx, query, args...)
}
func (t *pgDialectTx) Begin(ctx context.Context) (pgx.Tx, error) {
	return t.dbtx.Begin(ctx)
}

type pgDialectRows struct{ pgx.Rows }

func (r pgDialectRows) Scan(dest ...any) error {
	fields := r.FieldDescriptions()
	fixups := make([]func(), 0)
	for i, field := range fields {
		if i >= len(dest) {
			break
		}
		target, ok := dest[i].(*int64)
		if !ok {
			continue
		}
		switch field.DataTypeOID {
		case 1184:
			var value pgtype.Timestamptz
			dest[i] = &value
			fixups = append(fixups, func() {
				if value.Valid {
					*target = value.Time.UnixMicro()
				} else {
					*target = 0
				}
			})
		case 1114:
			var value pgtype.Timestamp
			dest[i] = &value
			fixups = append(fixups, func() {
				if value.Valid {
					*target = value.Time.UnixMicro()
				} else {
					*target = 0
				}
			})
		}
	}
	if err := r.Rows.Scan(dest...); err != nil {
		return err
	}
	for _, fixup := range fixups {
		fixup()
	}
	return nil
}

type pgDialectRow struct{ rows pgDialectRows }
type pgErrorRow struct{ err error }

func (r pgErrorRow) Scan(...any) error { return r.err }
func (r pgDialectRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}
