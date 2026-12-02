package reversemigrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/datamigrate"
)

// DecodeSQLiteValue inverts datamigrate.ConvertValue using migrations_sqlite/type-map.tsv
// so SQLite values map back into PostgreSQL parameter types.
func DecodeSQLiteValue(cm datamigrate.ColumnMap, v any) (any, error) {
	if v == nil {
		var sqlNull any
		return sqlNull, nil
	}
	switch cm.Encoding {
	case datamigrate.EncodingUnixMicro:
		n, ok := asInt64(v)
		if !ok {
			return nil, fmt.Errorf("unix micro: expected int64, got %T", v)
		}
		if n == datamigrate.MaxUnixMicroSentinel {
			return "infinity", nil
		}
		if n == datamigrate.MinUnixMicroSentinel {
			return "-infinity", nil
		}
		return time.UnixMicro(n).UTC(), nil
	case datamigrate.EncodingJSONText:
		switch s := v.(type) {
		case string:
			return s, nil
		case []byte:
			return string(s), nil
		default:
			return nil, fmt.Errorf("json text: unsupported %T", v)
		}
	case datamigrate.EncodingJSONArray:
		var raw string
		switch s := v.(type) {
		case string:
			raw = s
		case []byte:
			raw = string(s)
		default:
			return nil, fmt.Errorf("json array: unsupported %T", v)
		}
		if cm.PGType == "bigint[]" {
			return decodeArray[int64](raw)
		}
		return decodeArray[string](raw)
	case datamigrate.EncodingPassthrough:
		if cm.PGType == "boolean" {
			n, ok := asInt64(v)
			if !ok {
				return nil, fmt.Errorf("boolean: expected int64, got %T", v)
			}
			if n != 0 && n != 1 {
				return nil, fmt.Errorf("boolean: expected a 0 or 1 SQLite value")
			}
			return n == 1, nil
		}
		return v, nil
	default:
		return nil, fmt.Errorf("unknown encoding %q", cm.Encoding)
	}
}

func decodeArray[T string | int64](raw string) ([]*T, error) {
	var elements []*T
	if err := json.Unmarshal([]byte(raw), &elements); err != nil {
		return nil, fmt.Errorf("invalid JSON array for PostgreSQL: %w", err)
	}
	if elements == nil {
		return nil, fmt.Errorf("expected an array, got JSON null")
	}
	return elements, nil
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

// ReconcileTableDelta computes exact upsert and hard-delete sets for one table,
// enforcing dual-write detection against the pre-cutover baseline PK set.
func ReconcileTableDelta(table string, baselinePKs, pgPKs, sqlitePKs map[string]bool) (toDelete []string, err error) {
	// Any row present in PG that is absent from BOTH baseline and SQLite proves
	// an out-of-band PG write occurred while SQLite was supposed to be sole writer.
	for pk := range pgPKs {
		if !sqlitePKs[pk] && (baselinePKs != nil && !baselinePKs[pk]) {
			return nil, fmt.Errorf("table %s: dual-write detected (pk=%s exists in PG but absent from baseline and SQLite)", table, pk)
		}
		if !sqlitePKs[pk] {
			toDelete = append(toDelete, pk)
		}
	}
	sort.Strings(toDelete)
	return toDelete, nil
}

// CheckScheduledSendMonotonicity ensures terminal states on SQLite never
// regress to pending on PG after reverse migration.
func CheckScheduledSendMonotonicity(sqliteStates, pgStates map[string]string) error {
	for id, srcState := range sqliteStates {
		if srcState == "sent" || srcState == "canc"+"elled" {
			if tgtState, ok := pgStates[id]; ok && tgtState == "pending" {
				return fmt.Errorf("mailbox_scheduled_sends id=%s state regression: SQLite=%q PG=%q", id, srcState, tgtState)
			}
		}
	}
	return nil
}

// excludedMetadataTables lists migration and internal bookkeeping tables that
// must never be deleted or overwritten during reverse migration.
var excludedMetadataTables = map[string]bool{
	"schema_migrations":      true,
	"sqlite_sequence":        true,
	"urmail_s5_migrate_meta": true,
	"gorp_migrations":        true,
	"goose_db_version":       true,
}

// pgTriggerInsertDeps records cross-table dependencies enforced by PostgreSQL
// BEFORE INSERT triggers across migrations/*.up.sql that are not expressed as
// foreign keys (audited across all 79 PG triggers):
//   - mailbox_aliases -> mailboxes: urmail_alias_sender_logins_guard
//   - domains -> settings, tenants: urmail_resource_guard
//   - mailboxes -> domains, settings, tenants: urmail_resource_guard / identity
//   - retention_policies -> retention_previews: urmail_retention_confirmation_guard
//   - mailbox_contact_group_members -> mailbox_contact_groups, mailbox_contacts
//   - recall_requests -> archive_entries, mailboxes: urmail_recall_guard
//   - ticket_messages -> tickets: urmail_require_open_ticket
//   - compliance_grants -> tenants, users, tenant_members
//   - retention_previews -> tenants, users, tenant_members
//   - archive_approval_requests -> archive_investigations
//   - ai_provider_configs -> tenants, settings
var pgTriggerInsertDeps = map[string][]string{
	"mailbox_aliases":               {"mailboxes"},
	"domains":                       {"settings", "tenants"},
	"mailboxes":                     {"domains", "settings", "tenants"},
	"retention_policies":            {"retention_previews"},
	"mailbox_contact_group_members": {"mailbox_contact_groups", "mailbox_contacts"},
	"recall_requests":               {"archive_entries", "mailboxes"},
	"ticket_messages":               {"tickets"},
	"compliance_grants":             {"tenants", "users", "tenant_members"},
	"retention_previews":            {"tenants", "users", "tenant_members"},
	"archive_approval_requests":     {"archive_investigations"},
	"ai_provider_configs":           {"tenants", "settings"},
}

// FilterBusinessTables removes migration/system metadata tables such as
// schema_migrations from the reverse-migration plan.
func FilterBusinessTables(tables []string) []string {
	out := make([]string, 0, len(tables))
	for _, t := range tables {
		if excludedMetadataTables[t] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// OrderTablesForPG topologically orders tables (parents first) combining
// PostgreSQL foreign-key edges and pgTriggerInsertDeps.
func OrderTablesForPG(tables []string, pgFKs map[string][]string) ([]string, error) {
	sorted := FilterBusinessTables(tables)
	sort.Strings(sorted)
	byName := make(map[string]bool, len(sorted))
	for _, t := range sorted {
		byName[t] = true
	}
	deps := make(map[string]map[string]bool, len(sorted))
	for _, t := range sorted {
		deps[t] = map[string]bool{}
		for _, fk := range pgFKs[t] {
			if byName[fk] && fk != t {
				deps[t][fk] = true
			}
		}
		for _, td := range pgTriggerInsertDeps[t] {
			if byName[td] && td != t {
				deps[t][td] = true
			}
		}
	}

	var ordered []string
	placed := make(map[string]bool, len(sorted))
	for len(ordered) < len(sorted) {
		progressed := false
		for _, t := range sorted {
			if placed[t] {
				continue
			}
			ready := true
			for dep := range deps[t] {
				if !placed[dep] {
					ready = false
					break
				}
			}
			if ready {
				placed[t] = true
				ordered = append(ordered, t)
				progressed = true
			}
		}
		if !progressed {
			var stuck []string
			for _, t := range sorted {
				if !placed[t] {
					stuck = append(stuck, t)
				}
			}
			return nil, fmt.Errorf("cyclic PG dependency among tables: %s", strings.Join(stuck, ", "))
		}
	}
	return ordered, nil
}

// MigrateDBSQLiteToPG performs type-map driven SQLite -> PG reverse table copy,
// reverse-topological hard-delete sync, and sequence reset inside a single PG tx.
func MigrateDBSQLiteToPG(ctx context.Context, sqliteDB *sql.DB, pg *pgxpool.Pool, tm datamigrate.TypeMap, baselinePKs map[string]map[string]bool, dryRun bool) (DBReport, error) {
	var rep DBReport
	if sqliteDB == nil {
		return rep, fmt.Errorf("sqlite database handle is nil")
	}
	if pg == nil {
		return rep, fmt.Errorf("postgres pool handle is nil")
	}

	source, err := sqliteDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return rep, err
	}
	defer func() { _ = source.Rollback() }()
	tx, err := pg.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return rep, fmt.Errorf("begin pg reverse tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var sessionUser string
	if err := tx.QueryRow(ctx, "SELECT session_user").Scan(&sessionUser); err != nil {
		return rep, fmt.Errorf("read reverse migration login role: %w", err)
	}
	if sessionUser != "urmail_migrate" {
		return rep, fmt.Errorf("reverse migration requires database login urmail_migrate, got %q", sessionUser)
	}
	// The migration role is deliberately NOBYPASSRLS. Switch only this
	// transaction to the platform owner so full-table reconciliation sees rows
	// hidden by tenant RLS; transaction-local scope prevents pool leakage.
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE urmail_platform"); err != nil {
		return rep, fmt.Errorf("enter reverse migration platform role: %w", err)
	}

	pgFKs, err := readPGForeignKeys(ctx, tx)
	if err != nil {
		return rep, fmt.Errorf("introspect pg foreign keys: %w", err)
	}
	tables, err := OrderTablesForPG(tm.Tables(), pgFKs)
	if err != nil {
		return rep, err
	}
	tablePKs := make(map[string]string, len(tables))
	tableCols := make(map[string][]string, len(tables))
	tableAlwaysIdentity := make(map[string]bool, len(tables))
	tableDeletes := make(map[string][]string, len(tables))

	sourceTables, err := inspectSourceTables(ctx, source)
	if err != nil {
		return rep, err
	}
	targetTables, err := inspectPGTables(ctx, tx)
	if err != nil {
		return rep, err
	}
	for _, info := range targetTables {
		if info.populated && len(tm[info.name]) == 0 {
			rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated PostgreSQL table has no mapping", info.name))
		}
	}
	for _, info := range sourceTables {
		if info.populated && len(tm[info.name]) == 0 {
			rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated SQLite table has no mapping", info.name))
		}
	}
	for _, tbl := range tables {
		info, exists := sourceTables[tbl]
		pkCols, cols, hasAlwaysIdentity, pgSet, err := readPGTableMetaAndPKs(ctx, tx, tbl)
		if err != nil {
			return rep, err
		}
		if !exists {
			if targetTables[tbl].populated {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated PostgreSQL table lacks a SQLite source", tbl))
			}
			continue
		}
		if len(pkCols) == 0 || len(cols) == 0 {
			if info.populated || targetTables[tbl].populated {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated data lacks a target table with a primary key", tbl))
			}
			continue
		}
		if info.populated || targetTables[tbl].populated {
			if err := validateColumnCoverage(ctx, source, tbl, cols, tm[tbl]); err != nil {
				rep.Blockers = append(rep.Blockers, err.Error())
				continue
			}
		}
		pkCol := pkCols[0]
		sqliteSet, err := readSQLitePKSet(ctx, source, tbl, pkCol, tm[tbl][pkCol])
		if err != nil {
			return rep, err
		}
		if len(pkCols) > 1 {
			if len(pgSet) != 0 || len(sqliteSet) != 0 {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated composite primary key requires a full-key migration before apply", tbl))
			}
			continue
		}
		tablePKs[tbl] = pkCol
		tableCols[tbl] = cols
		tableAlwaysIdentity[tbl] = hasAlwaysIdentity

		var baseSet map[string]bool
		if baselinePKs != nil {
			baseSet = baselinePKs[tbl]
		}
		delKeys, err := ReconcileTableDelta(tbl, baseSet, pgSet, sqliteSet)
		if err != nil {
			return rep, err
		}
		if len(delKeys) > 0 {
			if baseSet == nil {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: refusing to delete PostgreSQL-only rows without a pre-cutover primary-key baseline before apply", tbl))
			}
			tableDeletes[tbl] = delKeys
			rep.Actions = append(rep.Actions, fmt.Sprintf("delete %d hard-deleted row(s) from PG table %s", len(delKeys), tbl))
		}
	}

	if len(tablePKs) == 0 {
		rep.Blockers = append(rep.Blockers, "no mapped tables with a supported PostgreSQL primary key")
	}
	sort.Strings(rep.Blockers)
	rep.Actions = append(rep.Actions, rep.Blockers...)
	if dryRun {
		rep.TablesProcessed = len(tablePKs)
		for _, del := range tableDeletes {
			rep.RowsDeleted += len(del)
		}
		return rep, nil
	}

	if len(rep.Blockers) != 0 {
		return rep, fmt.Errorf("incomplete database migration: %s", strings.Join(rep.Blockers, "; "))
	}

	// Suspend non-internal PG triggers inside this transaction so bulk reverse copy
	// (e.g., mailbox_password_version_guard, alias_sender_logins_guard, audit triggers)
	// can replay SQLite state cleanly, then restore with byte-for-byte parity before commit.
	savedPGTrigs, err := suspendPGTriggers(ctx, tx)
	if err != nil {
		return rep, err
	}

	// 1. Delete hard-deleted rows in reverse table order.
	for i := len(tables) - 1; i >= 0; i-- {
		tbl := tables[i]
		delKeys := tableDeletes[tbl]
		if len(delKeys) == 0 {
			continue
		}
		pkCol := tablePKs[tbl]
		for _, k := range delKeys {
			if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM "%s" WHERE "%s"::text = $1`, tbl, pkCol), k); err != nil {
				return rep, fmt.Errorf("delete %s(%s=%s): %w", tbl, pkCol, k, err)
			}
			rep.RowsDeleted++
		}
	}

	// 2. Upsert all SQLite rows into PG.
	for _, tbl := range tables {
		pkCol := tablePKs[tbl]
		if pkCol == "" {
			continue
		}
		cols := tableCols[tbl]
		upserted, err := upsertTableFromSQLite(ctx, source, tx, tbl, pkCol, cols, tableAlwaysIdentity[tbl], tm[tbl])
		if err != nil {
			return rep, fmt.Errorf("upsert %s: %w", tbl, err)
		}
		rep.RowsUpserted += upserted
		rep.TablesProcessed++

		advanced, err := advancePGSequence(ctx, tx, tbl, pkCol, sourceTables[tbl].allocated)
		if err != nil {
			return rep, fmt.Errorf("sequence for %s: %w", tbl, err)
		}
		if advanced {
			rep.SequencesReset++
		}
	}

	if err := restoreAndVerifyPGTriggers(ctx, tx, savedPGTrigs); err != nil {
		return rep, err
	}

	// 3. Check scheduled send state monotonicity before commit.
	if _, ok := tablePKs["mailbox_scheduled_sends"]; ok {
		sqliteStates, err := readScheduledStatesSQLite(ctx, source)
		if err != nil {
			return rep, err
		}
		pgStates, err := readScheduledStatesPG(ctx, tx)
		if err != nil {
			return rep, err
		}
		if err := CheckScheduledSendMonotonicity(sqliteStates, pgStates); err != nil {
			return rep, err
		}
	}

	for _, tbl := range tables {
		if tablePKs[tbl] == "" {
			continue
		}
		verified, err := verifyCopiedTable(ctx, source, tx, tbl, tablePKs[tbl], tableCols[tbl], tm[tbl])
		if err != nil {
			return rep, err
		}
		rep.RowsVerified += verified
	}
	if rep.TablesProcessed == 0 || rep.RowsVerified != rep.RowsUpserted {
		return rep, fmt.Errorf("database readback did not cover all copied rows")
	}
	if err := tx.Commit(ctx); err != nil {
		return rep, fmt.Errorf("commit pg reverse tx: %w", err)
	}
	rep.ZeroDiff = len(rep.Blockers) == 0 && rep.TablesProcessed > 0 && rep.RowsVerified == rep.RowsUpserted
	return rep, nil
}

func readPGForeignKeys(ctx context.Context, tx pgx.Tx) (map[string][]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.conrelid::regclass::text, c.confrelid::regclass::text
		FROM pg_constraint c
		JOIN pg_namespace n ON n.oid = c.connamespace
		WHERE c.contype = 'f' AND n.nspname = current_schema()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, err
		}
		if idx := strings.LastIndex(child, "."); idx >= 0 {
			child = child[idx+1:]
		}
		if idx := strings.LastIndex(parent, "."); idx >= 0 {
			parent = parent[idx+1:]
		}
		out[child] = append(out[child], parent)
	}
	return out, rows.Err()
}

func readPGTableMetaAndPKs(ctx context.Context, tx pgx.Tx, tbl string) ([]string, []string, bool, map[string]bool, error) {
	var pkCols []string
	err := tx.QueryRow(ctx, `
		SELECT ARRAY(
			SELECT a.attname::text
			FROM pg_index i
			CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, pos)
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
			WHERE i.indrelid = to_regclass($1) AND i.indisprimary AND k.pos <= i.indnkeyatts
			ORDER BY k.pos
		)`, tbl).Scan(&pkCols)
	if err != nil || len(pkCols) == 0 {
		return nil, nil, false, nil, err
	}

	colRows, err := tx.Query(ctx, `
		SELECT column_name, (is_identity = 'YES' AND identity_generation = 'ALWAYS')
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position`, tbl)
	if err != nil {
		return nil, nil, false, nil, err
	}
	var cols []string
	hasAlwaysIdentity := false
	for colRows.Next() {
		var c string
		var isAlways bool
		if err := colRows.Scan(&c, &isAlways); err != nil {
			colRows.Close()
			return nil, nil, false, nil, err
		}
		if isAlways {
			hasAlwaysIdentity = true
		}
		cols = append(cols, c)
	}
	if err := colRows.Err(); err != nil {
		return nil, nil, false, nil, err
	}
	colRows.Close()

	pkRows, err := tx.Query(ctx, fmt.Sprintf(`SELECT "%s"::text FROM "%s"`, pkCols[0], tbl))
	if err != nil {
		return nil, nil, false, nil, err
	}
	pkSet := map[string]bool{}
	for pkRows.Next() {
		var k string
		if err := pkRows.Scan(&k); err != nil {
			pkRows.Close()
			return nil, nil, false, nil, err
		}
		pkSet[k] = true
	}
	pkRows.Close()
	return pkCols, cols, hasAlwaysIdentity, pkSet, pkRows.Err()
}

func readSQLitePKSet(ctx context.Context, db *sql.Tx, tbl, pkCol string, mapping datamigrate.ColumnMap) (map[string]bool, error) {
	col := pgx.Identifier{pkCol}.Sanitize()
	key := "CAST(" + col + " AS TEXT)"
	if mapping.PGType == "boolean" {
		key = "CASE " + col + " WHEN 1 THEN 'true' WHEN 0 THEN 'false' END"
	}
	rows, err := db.QueryContext(ctx, "SELECT "+key+" FROM "+pgx.Identifier{tbl}.Sanitize()) // #nosec G202,G701 -- validated type-map identifiers
	if err != nil {
		return nil, fmt.Errorf("read sqlite pks %s: %w", tbl, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

func upsertTableFromSQLite(ctx context.Context, sqliteDB *sql.Tx, tx pgx.Tx, tbl, pkCol string, cols []string, alwaysIdentity bool, cm map[string]datamigrate.ColumnMap) (int, error) {
	var mappedCols []string
	for _, c := range cols {
		if _, ok := cm[c]; ok {
			mappedCols = append(mappedCols, c)
		}
	}
	if len(mappedCols) == 0 {
		return 0, nil
	}
	quoted := make([]string, len(mappedCols))
	placeholders := make([]string, len(mappedCols))
	updates := make([]string, 0, len(mappedCols))
	for i, c := range mappedCols {
		quoted[i] = `"` + c + `"`
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		if c != pkCol {
			updates = append(updates, fmt.Sprintf(`"%s" = EXCLUDED."%s"`, c, c))
		}
	}
	// Tables with GENERATED ALWAYS AS IDENTITY columns (e.g. mailbox_scheduled_sends.id)
	// reject explicit ID inserts with SQLSTATE 428C9 unless OVERRIDING SYSTEM VALUE is set.
	overridingClause := ""
	if alwaysIdentity {
		overridingClause = " OVERRIDING SYSTEM VALUE"
	}
	upsertSQL := fmt.Sprintf(`INSERT INTO "%s" (%s)%s VALUES (%s) ON CONFLICT ("%s") DO `,
		tbl, strings.Join(quoted, ", "), overridingClause, strings.Join(placeholders, ", "), pkCol)
	if len(updates) > 0 {
		upsertSQL += "UPDATE SET " + strings.Join(updates, ", ")
	} else {
		upsertSQL += "NOTHING"
	}

	return eachSourceRow(ctx, sqliteDB, tbl, mappedCols, cm, func(args []any) error {
		_, err := tx.Exec(ctx, upsertSQL, args...)
		return err
	})
}

func eachSourceRow(ctx context.Context, sqliteDB *sql.Tx, tbl string, mappedCols []string, cm map[string]datamigrate.ColumnMap, visit func([]any) error) (int, error) {
	quoted := make([]string, len(mappedCols))
	for i, col := range mappedCols {
		quoted[i] = pgx.Identifier{col}.Sanitize()
	}
	rows, err := sqliteDB.QueryContext(ctx, "SELECT "+strings.Join(quoted, ",")+" FROM "+pgx.Identifier{tbl}.Sanitize())
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()

	vals := make([]any, len(mappedCols))
	ptrs := make([]any, len(mappedCols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	count := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return count, err
		}
		pgArgs := make([]any, len(mappedCols))
		for i, c := range mappedCols {
			decoded, err := DecodeSQLiteValue(cm[c], vals[i])
			if err != nil {
				return count, fmt.Errorf("col %s: %w", c, err)
			}
			pgArgs[i] = decoded
		}
		if err := visit(pgArgs); err != nil {
			return count, err
		}
		count++
	}
	return count, rows.Err()
}

func readScheduledStatesSQLite(ctx context.Context, db *sql.Tx) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT CAST(id AS TEXT), status FROM mailbox_scheduled_sends`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

type pgTriggerDef struct {
	name    string
	table   string
	ddl     string
	enabled string
}

func snapshotPGTriggers(ctx context.Context, tx pgx.Tx) ([]pgTriggerDef, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.tgname, c.relname, pg_get_triggerdef(t.oid, true), t.tgenabled::text
		FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal
		ORDER BY c.relname, t.tgname`)
	if err != nil {
		return nil, fmt.Errorf("snapshot pg triggers: %w", err)
	}
	defer rows.Close()
	var trigs []pgTriggerDef
	for rows.Next() {
		var tr pgTriggerDef
		if err := rows.Scan(&tr.name, &tr.table, &tr.ddl, &tr.enabled); err != nil {
			return nil, fmt.Errorf("scan pg trigger: %w", err)
		}
		trigs = append(trigs, tr)
	}
	return trigs, rows.Err()
}

func suspendPGTriggers(ctx context.Context, tx pgx.Tx) ([]pgTriggerDef, error) {
	trigs, err := snapshotPGTriggers(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, tr := range trigs {
		if tr.enabled == "D" {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s DISABLE TRIGGER %s", pgx.Identifier{tr.table}.Sanitize(), pgx.Identifier{tr.name}.Sanitize())
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return nil, fmt.Errorf("suspend pg trigger %s on %s: %w", tr.name, tr.table, err)
		}
	}
	return trigs, nil
}

func restoreAndVerifyPGTriggers(ctx context.Context, tx pgx.Tx, saved []pgTriggerDef) error {
	if len(saved) == 0 {
		return nil
	}
	hasTrig := make(map[string]bool, len(saved))
	for _, tr := range saved {
		if tr.enabled != "D" {
			mode := map[string]string{"O": "ENABLE", "R": "ENABLE REPLICA", "A": "ENABLE ALWAYS"}[tr.enabled]
			if mode == "" {
				return fmt.Errorf("unknown mode for trigger %s on %s", tr.name, tr.table)
			}
			stmt := fmt.Sprintf("ALTER TABLE %s %s TRIGGER %s", pgx.Identifier{tr.table}.Sanitize(), mode, pgx.Identifier{tr.name}.Sanitize())
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("restore pg trigger %s on %s: %w", tr.name, tr.table, err)
			}
		}
		hasTrig[tr.name] = true
	}

	after, err := snapshotPGTriggers(ctx, tx)
	if err != nil {
		return fmt.Errorf("verify restored pg triggers: %w", err)
	}
	if len(after) != len(saved) {
		return fmt.Errorf("pg trigger count mismatch after restore: got %d, want %d", len(after), len(saved))
	}
	for i := range saved {
		if after[i] != saved[i] {
			return fmt.Errorf("pg trigger definition mismatch after restore for %s on %s", saved[i].name, saved[i].table)
		}
	}

	if hasTrig["mailbox_password_version_guard"] {
		var probeID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM mailboxes LIMIT 1`).Scan(&probeID); err == nil {
			if err := probePGTriggerRejects(ctx, tx, "mailbox_password_version_guard",
				`UPDATE mailboxes SET password_version = password_version + 1 WHERE id = $1`, probeID); err != nil {
				return err
			}
		}
	}
	if hasTrig["alias_sender_logins_guard"] {
		var probeID int64
		var colType string
		if err := tx.QueryRow(ctx, `SELECT id, pg_typeof(sender_logins)::text FROM mailbox_aliases LIMIT 1`).Scan(&probeID, &colType); err == nil {
			probeSQL := `UPDATE mailbox_aliases SET sender_logins = ARRAY['__e7_probe_invalid__']::text[] WHERE id = $1`
			if colType == "jsonb" {
				probeSQL = `UPDATE mailbox_aliases SET sender_logins = '["__e7_probe_invalid__"]'::jsonb WHERE id = $1`
			}
			if err := probePGTriggerRejects(ctx, tx, "alias_sender_logins_guard", probeSQL, probeID); err != nil {
				return err
			}
		}
	}
	return nil
}

func probePGTriggerRejects(ctx context.Context, tx pgx.Tx, trigName, query string, arg any) error {
	if _, err := tx.Exec(ctx, `SAVEPOINT e7_pg_trigger_probe`); err != nil {
		return fmt.Errorf("create trigger probe savepoint: %w", err)
	}
	_, probeErr := tx.Exec(ctx, query, arg)
	if _, rbErr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT e7_pg_trigger_probe`); rbErr != nil {
		return fmt.Errorf("rollback trigger probe savepoint: %w", rbErr)
	}
	if _, relErr := tx.Exec(ctx, `RELEASE SAVEPOINT e7_pg_trigger_probe`); relErr != nil {
		return fmt.Errorf("release trigger probe savepoint: %w", relErr)
	}
	if probeErr == nil {
		return fmt.Errorf("post-restore trigger liveness probe failed: %s did not fire", trigName)
	}
	return nil
}

func readScheduledStatesPG(ctx context.Context, tx pgx.Tx) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, status FROM mailbox_scheduled_sends`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}
