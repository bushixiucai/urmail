package reversemigrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/datamigrate"
)

type tablePresence struct {
	name      string
	populated bool
	allocated int64
}

func inspectSourceTables(ctx context.Context, source *sql.Tx) (map[string]tablePresence, error) {
	if err := validateDatamigrateMeta(ctx, source); err != nil {
		return nil, fmt.Errorf("datamigrate_meta: %w", err)
	}
	rows, err := source.QueryContext(ctx, "SELECT name, type FROM pragma_table_list WHERE schema='main' AND type <> 'view'")
	if err != nil {
		return nil, err
	}
	tables := map[string]tablePresence{}
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if excludedMetadataTables[name] || name == "datamigrate_meta" || name == "sqlite_schema" || name == "sqlite_stat1" || name == "sqlite_stat4" {
			continue
		}
		// Only the archive FTS indexes rebuilt by migrations 0004/0005 are derived.
		derived := false
		for _, index := range []string{"archive_search_fts", "archive_search_bigram_fts"} {
			if (kind == "virtual" && name == index) || (kind == "shadow" && strings.HasPrefix(name, index+"_")) {
				derived = true
			}
		}
		if !derived {
			tables[name] = tablePresence{name: name}
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for name, info := range tables {
		if err := source.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+pgx.Identifier{name}.Sanitize()+")").Scan(&info.populated); err != nil {
			return nil, err
		}
		tables[name] = info
	}
	var hasSequence bool
	if err := source.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='sqlite_sequence')").Scan(&hasSequence); err != nil {
		return nil, err
	}
	if hasSequence {
		seq, err := source.QueryContext(ctx, "SELECT name,seq FROM sqlite_sequence WHERE seq>0")
		if err != nil {
			return nil, err
		}
		defer func() { _ = seq.Close() }()
		for seq.Next() {
			var name string
			var high int64
			if err := seq.Scan(&name, &high); err != nil {
				return nil, err
			}
			if info, ok := tables[name]; ok {
				info.allocated = max(info.allocated, high)
				info.populated = true // The allocator has state even after every row is deleted.
				tables[name] = info
			}
		}
		if err := seq.Err(); err != nil {
			return nil, err
		}
	}
	return tables, nil
}

// Read the current target schema independently of the type map. Partition
// children are represented by their partitioned parent.
func inspectPGTables(ctx context.Context, tx pgx.Tx) (map[string]tablePresence, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname=current_schema() AND c.relkind IN ('r','p') AND NOT c.relispartition`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	tables := make(map[string]tablePresence, len(names))
	for _, name := range names {
		if excludedMetadataTables[name] {
			continue
		}
		info := tablePresence{name: name}
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+pgx.Identifier{name}.Sanitize()+")").Scan(&info.populated); err != nil {
			return nil, err
		}
		tables[name] = info
	}
	return tables, nil
}

// sqliteOnlyDefaultColumnChecks maps documented SQLite-only columns (added in
// migrations_sqlite/0001_init.sql:2053-2055 for the SQLite scheduler) to fixed
// literal queries that verify every row still carries the inert default value.
var sqliteOnlyDefaultColumnChecks = map[string]map[string]string{
	"mailbox_scheduled_sends": {
		"scheduled_at": `SELECT count(*) FROM "mailbox_scheduled_sends" WHERE "scheduled_at" IS NOT NULL`,
		"slot_tz":      `SELECT count(*) FROM "mailbox_scheduled_sends" WHERE "slot_tz" IS NULL OR "slot_tz" <> 'UTC'`,
		"retry_count":  `SELECT count(*) FROM "mailbox_scheduled_sends" WHERE "retry_count" IS NULL OR "retry_count" <> 0`,
	},
}

func validateColumnCoverage(ctx context.Context, source *sql.Tx, table string, targetCols []string, mapping map[string]datamigrate.ColumnMap) error {
	rows, err := source.QueryContext(ctx, "SELECT name FROM pragma_table_xinfo(?)", table)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var sourceCols []string
	var pendingDefaultChecks []struct {
		col   string
		query string
	}
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return err
		}
		sourceCols = append(sourceCols, col)
		if _, ok := mapping[col]; !ok || !slices.Contains(targetCols, col) {
			if q, allowed := sqliteOnlyDefaultColumnChecks[table][col]; allowed {
				pendingDefaultChecks = append(pendingDefaultChecks, struct {
					col   string
					query string
				}{col: col, query: q})
				continue
			}
			return fmt.Errorf("table %s: source column %s lacks a mapped target", table, col)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, chk := range pendingDefaultChecks {
		var nonDefaultCount int
		if err := source.QueryRowContext(ctx, chk.query).Scan(&nonDefaultCount); err != nil {
			return fmt.Errorf("table %s: verify SQLite-only column %s: %w", table, chk.col, err)
		}
		if nonDefaultCount > 0 {
			return fmt.Errorf("table %s: SQLite-only column %s contains %d non-default rows", table, chk.col, nonDefaultCount)
		}
	}
	for _, col := range targetCols {
		if !slices.Contains(sourceCols, col) {
			return fmt.Errorf("table %s: target column %s lacks a source mapping", table, col)
		}
	}
	return nil
}

// verifyCopiedTable reads destination values after all tables and triggers have
// been restored. PostgreSQL decodes the expected parameters in the destination
// column types. JSONB comparison handles NULLs, arrays, JSON and binary values.
func verifyCopiedTable(ctx context.Context, source *sql.Tx, target pgx.Tx, table string, pkCols, cols []string, mapping map[string]datamigrate.ColumnMap) (int, error) {
	return verifyCopiedTableWithExtraRows(ctx, source, target, table, pkCols, cols, mapping, 0)
}

func verifyCopiedTableWithExtraRows(ctx context.Context, source *sql.Tx, target pgx.Tx, table string, pkCols, cols []string, mapping map[string]datamigrate.ColumnMap, extraRows int) (int, error) {
	name := pgx.Identifier{table}.Sanitize()
	var total int
	if err := target.QueryRow(ctx, "SELECT count(*) FROM "+name).Scan(&total); err != nil {
		return 0, err
	}
	var checks []string
	var mapped []string
	var keys []string
	for _, col := range cols {
		if _, ok := mapping[col]; !ok {
			continue
		}
		mapped = append(mapped, col)
		field := pgx.Identifier{col}.Sanitize()
		param := fmt.Sprintf("$%d", len(mapped))
		// The CASE supplies the PG type, including array and domain types.
		checks = append(checks, "to_jsonb("+field+") IS NOT DISTINCT FROM to_jsonb(CASE WHEN false THEN "+field+" ELSE "+param+" END)")
		if slices.Contains(pkCols, col) {
			keys = append(keys, field+" = "+param)
		}
	}
	if len(keys) != len(pkCols) || len(keys) == 0 {
		return 0, fmt.Errorf("table %s: unmapped primary key", table)
	}
	query := "SELECT " + strings.Join(checks, " AND ") + " FROM " + name + " WHERE " + strings.Join(keys, " AND ")
	count, err := eachSourceRow(ctx, source, table, mapped, mapping, func(args []any) error {
		var matches bool
		err := target.QueryRow(ctx, query, args...).Scan(&matches)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !matches) {
			return fmt.Errorf("table %s: stored PostgreSQL row differs from SQLite", table)
		}
		return err
	})
	if err == nil && count+extraRows != total {
		return count, fmt.Errorf("table %s: verified %d source rows plus %d converted rows but target has %d", table, count, extraRows, total)
	}
	return count, err
}

// advancePGSequence preserves the allocation watermark, sign, increment and
// current progression. ALTER SEQUENCE takes a transactional lock. Using the
// existing cache size acquires it before reading last_value and is_called.
func advancePGSequence(ctx context.Context, tx pgx.Tx, table, col string, allocated int64) (bool, error) {
	var schema, sequence string
	var step, cache int64
	err := tx.QueryRow(ctx, `SELECT n.nspname,c.relname,s.seqincrement,s.seqcache FROM pg_sequence s
		JOIN pg_class c ON c.oid=s.seqrelid JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE s.seqrelid=pg_get_serial_sequence(format('%I.%I',current_schema(),$1::text),$2)::regclass`, table, col).Scan(&schema, &sequence, &step, &cache)
	if errors.Is(err, pgx.ErrNoRows) {
		if allocated > 0 {
			return false, errors.New("no PostgreSQL sequence for SQLite AUTOINCREMENT state")
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	seq := pgx.Identifier{schema, sequence}.Sanitize()
	if _, err := tx.Exec(ctx, fmt.Sprintf("ALTER SEQUENCE %s CACHE %d", seq, cache)); err != nil {
		return false, err
	}
	aggregate := "max"
	if step < 0 {
		if allocated > 0 {
			return false, errors.New("descending sequence cannot preserve SQLite AUTOINCREMENT progression")
		}
		aggregate = "min"
	}
	// Use NUMERIC for intermediate arithmetic at the bigint sequence limits.
	stmt := fmt.Sprintf(`WITH s AS (SELECT last_value::numeric + CASE WHEN is_called THEN $1::numeric ELSE 0 END AS n FROM %s),
	t AS (SELECT greatest(%s(%s)::numeric, $2::numeric) AS bound FROM %s)
	SELECT CASE WHEN (bound-n)*sign($1)>=0
		THEN (n+(floor((bound-n)/$1)+1)*$1)::numeric(100,0)::text ELSE '' END FROM s,t`,
		seq, aggregate, pgx.Identifier{col}.Sanitize(), pgx.Identifier{table}.Sanitize())
	var restart string
	var sourceBound any
	if allocated > 0 {
		sourceBound = allocated
	}
	if err := tx.QueryRow(ctx, stmt, step, sourceBound).Scan(&restart); err != nil {
		return false, err
	}
	if restart == "" {
		return false, nil
	}
	_, err = tx.Exec(ctx, "ALTER SEQUENCE "+seq+" RESTART WITH "+restart)
	return err == nil, err
}
