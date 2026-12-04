package reversemigrate

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/datamigrate"
)

type rowKey struct {
	canonical string
	values    []any
}

type compositeKeyPart struct {
	TypeName string `json:"type"`
	Value    string `json:"value"`
}

// canonicalCompositeRowKey produces a typed, length-safe JSON tuple for
// baseline reconciliation. Type tags and JSON escaping keep shared prefixes
// and cross-type values distinct; unsupported or ambiguous source values fail
// closed instead of being stringified permissively.
func canonicalCompositeRowKey(table string, cols []string, values []any, mapping map[string]datamigrate.ColumnMap) (string, error) {
	if len(cols) < 2 || len(values) != len(cols) {
		return "", fmt.Errorf("table %s: invalid composite primary key arity", table)
	}
	parts := make([]compositeKeyPart, len(cols))
	for i, col := range cols {
		cm, ok := mapping[col]
		if !ok {
			return "", fmt.Errorf("table %s: composite primary key column %s is unmapped", table, col)
		}
		if values[i] == nil {
			return "", fmt.Errorf("table %s: composite primary key column %s contains NULL", table, col)
		}
		decoded, err := DecodeSQLiteValue(cm, values[i])
		if err != nil {
			return "", fmt.Errorf("table %s: composite primary key column %s: %w", table, col, err)
		}
		canonical, err := canonicalCompositeKeyValue(cm, decoded)
		if err != nil {
			return "", fmt.Errorf("table %s: composite primary key column %s: %w", table, col, err)
		}
		parts[i] = compositeKeyPart{TypeName: cm.PGType, Value: canonical}
	}
	encoded, err := json.Marshal(parts)
	if err != nil {
		return "", fmt.Errorf("table %s: encode composite primary key: %w", table, err)
	}
	return "pkv1:" + string(encoded), nil
}

func canonicalCompositeKeyValue(cm datamigrate.ColumnMap, value any) (string, error) {
	switch cm.PGType {
	case "boolean":
		v, ok := value.(bool)
		if !ok {
			return "", fmt.Errorf("ambiguous boolean key value %T", value)
		}
		return strconv.FormatBool(v), nil
	case "smallint", "integer", "bigint":
		v, ok := asInt64(value)
		if !ok {
			return "", fmt.Errorf("ambiguous integer key value %T", value)
		}
		return strconv.FormatInt(v, 10), nil
	case "text", "character varying", "varchar", "character", "char", "bpchar", "citext", "pg_type":
		v, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("ambiguous text key value %T", value)
		}
		return v, nil
	case "uuid":
		v, ok := value.(string)
		if !ok || !validCanonicalUUID(v) {
			return "", fmt.Errorf("ambiguous UUID key value %T", value)
		}
		return strings.ToLower(v), nil
	case "bytea":
		v, ok := value.([]byte)
		if !ok {
			return "", fmt.Errorf("ambiguous bytea key value %T", value)
		}
		return base64.RawStdEncoding.EncodeToString(v), nil
	case "numeric", "decimal":
		var text string
		switch v := value.(type) {
		case string:
			text = v
		case int64:
			text = strconv.FormatInt(v, 10)
		case int32:
			text = strconv.FormatInt(int64(v), 10)
		default:
			return "", fmt.Errorf("ambiguous numeric key value %T", value)
		}
		rational, ok := new(big.Rat).SetString(text)
		if !ok {
			return "", fmt.Errorf("ambiguous numeric key value")
		}
		return rational.RatString(), nil
	case "real", "double precision":
		var v float64
		bits := 64
		switch f := value.(type) {
		case float32:
			v, bits = float64(f), 32
		case float64:
			v = f
		default:
			return "", fmt.Errorf("ambiguous floating-point key value %T", value)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", fmt.Errorf("ambiguous floating-point key value %T", value)
		}
		return strconv.FormatFloat(v, 'g', -1, bits), nil
	case "date":
		v, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("ambiguous date key value %T", value)
		}
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", fmt.Errorf("ambiguous date key value")
		}
		return v, nil
	case "timestamp with time zone":
		v, ok := value.(time.Time)
		if !ok {
			if s, ok := value.(string); ok && (s == "infinity" || s == "-infinity") {
				return s, nil
			}
			return "", fmt.Errorf("ambiguous timestamp key value %T", value)
		}
		return v.UTC().Format(time.RFC3339Nano), nil
	case "timestamp without time zone", "timestamp":
		switch v := value.(type) {
		case time.Time:
			return v.Format("2006-01-02T15:04:05.999999999"), nil
		case string:
			parsed, err := time.ParseInLocation("2006-01-02 15:04:05.999999999", v, time.UTC)
			if err != nil {
				return "", fmt.Errorf("ambiguous timestamp key value")
			}
			return parsed.Format("2006-01-02T15:04:05.999999999"), nil
		default:
			return "", fmt.Errorf("ambiguous timestamp key value %T", value)
		}
	case "jsonb":
		v, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("ambiguous JSON key value %T", value)
		}
		canonical, err := datamigrate.ConvertJSONText(v)
		if err != nil {
			return "", err
		}
		s, ok := canonical.(string)
		if !ok {
			return "", fmt.Errorf("ambiguous JSON key value")
		}
		return s, nil
	case "text[]", "bigint[]":
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	case "inet", "cidr":
		v, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("ambiguous network key value %T", value)
		}
		prefix, err := netip.ParsePrefix(v)
		if err != nil {
			addr, addrErr := netip.ParseAddr(v)
			if addrErr != nil {
				return "", fmt.Errorf("ambiguous network key value")
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		return prefix.String(), nil
	default:
		return "", fmt.Errorf("unsupported composite primary key type %q", cm.PGType)
	}
}

func validCanonicalUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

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
	case int16:
		return int64(n), true
	case int8:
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
	tablePKs := make(map[string][]string, len(tables))
	tableCols := make(map[string][]string, len(tables))
	tableAlwaysIdentity := make(map[string]bool, len(tables))
	tableDeletes := make(map[string][]rowKey, len(tables))

	sourceTables, err := inspectSourceTables(ctx, source)
	if err != nil {
		return rep, err
	}
	v8Plan, v8Blockers, err := prepareSQLiteV8Plan(ctx, source, tx, tm)
	if err != nil {
		return rep, fmt.Errorf("prepare SQLite v8 tables: %w", err)
	}
	rep.Blockers = append(rep.Blockers, v8Blockers...)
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
		if v8Plan.HandledTables[info.name] {
			continue
		}
		if info.populated && len(tm[info.name]) == 0 {
			rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: populated SQLite table has no mapping", info.name))
		}
	}
	for _, tbl := range tables {
		info, exists := sourceTables[tbl]
		pkCols, cols, hasAlwaysIdentity, pgSet, err := readPGTableMetaAndPKs(ctx, tx, tbl, tm[tbl])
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
		missingPKMap := false
		for _, pkCol := range pkCols {
			if _, ok := tm[tbl][pkCol]; !ok {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: primary key column %s is unmapped", tbl, pkCol))
				missingPKMap = true
			}
		}
		if missingPKMap {
			continue
		}
		sqlitePKCols, err := readSQLitePKColumns(ctx, source, tbl)
		if err != nil {
			return rep, err
		}
		if !sameColumnSet(pkCols, sqlitePKCols) {
			rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: source and target primary key columns do not match", tbl))
			continue
		}
		// readSQLitePKSet selects these columns in PostgreSQL PK order, so an
		// equivalent SQLite key declared in a different order canonicalizes identically.
		sqliteSet, err := readSQLitePKSet(ctx, source, tbl, pkCols, tm[tbl])
		if err != nil {
			return rep, err
		}
		tablePKs[tbl] = pkCols
		tableCols[tbl] = cols
		tableAlwaysIdentity[tbl] = hasAlwaysIdentity

		var baseSet map[string]bool
		if baselinePKs != nil {
			baseSet = baselinePKs[tbl]
		}
		delKeys, err := ReconcileTableDelta(tbl, baseSet, rowKeySet(pgSet), rowKeySet(sqliteSet))
		if err != nil {
			return rep, err
		}
		if len(delKeys) > 0 {
			if baseSet == nil {
				rep.Blockers = append(rep.Blockers, fmt.Sprintf("table %s: refusing to delete PostgreSQL-only rows without a pre-cutover primary-key baseline before apply", tbl))
			}
			for _, key := range delKeys {
				tableDeletes[tbl] = append(tableDeletes[tbl], pgSet[key])
			}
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
		pkCols := tablePKs[tbl]
		for _, k := range delKeys {
			conditions := make([]string, len(pkCols))
			args := make([]any, len(pkCols))
			if len(pkCols) == 1 {
				conditions[0] = pgx.Identifier{pkCols[0]}.Sanitize() + `::text = $1`
				args[0] = k.canonical
			} else {
				for i, col := range pkCols {
					conditions[i] = pgx.Identifier{col}.Sanitize() + fmt.Sprintf(" = $%d", i+1)
					args[i] = k.values[i]
				}
			}
			stmt := "DELETE FROM " + pgx.Identifier{tbl}.Sanitize() + " WHERE " + strings.Join(conditions, " AND ")
			if _, err := tx.Exec(ctx, stmt, args...); err != nil {
				return rep, fmt.Errorf("delete %s primary key %s: %w", tbl, k.canonical, err)
			}
			rep.RowsDeleted++
		}
	}

	// 2. Upsert all SQLite rows into PG.
	for _, tbl := range tables {
		pkCols := tablePKs[tbl]
		if len(pkCols) == 0 {
			continue
		}
		cols := tableCols[tbl]
		upserted, err := upsertTableFromSQLite(ctx, source, tx, tbl, pkCols, cols, tableAlwaysIdentity[tbl], tm[tbl])
		if err != nil {
			return rep, fmt.Errorf("upsert %s: %w", tbl, err)
		}
		rep.RowsUpserted += upserted
		rep.TablesProcessed++

		advanced, err := advancePGSequence(ctx, tx, tbl, pkCols[0], sourceTables[tbl].allocated)
		if err != nil {
			return rep, fmt.Errorf("sequence for %s: %w", tbl, err)
		}
		if advanced {
			rep.SequencesReset++
		}
	}

	convertedReceipts, convertedDrafts, err := applySQLiteV8Plan(ctx, source, tx, v8Plan)
	if err != nil {
		return rep, fmt.Errorf("migrate SQLite v8 auxiliary tables: %w", err)
	}
	rep.RowsUpserted += convertedReceipts + convertedDrafts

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
		if len(tablePKs[tbl]) == 0 {
			continue
		}
		extraRows := 0
		if tbl == "mailbox_send_receipts" {
			for _, row := range v8Plan.Receipts {
				if !row.skip {
					extraRows++
				}
			}
		}
		if tbl == "mailbox_jobs" {
			for _, row := range v8Plan.Drafts {
				if !row.skip {
					extraRows++
				}
			}
		}
		verified, err := verifyCopiedTableWithExtraRows(ctx, source, tx, tbl, tablePKs[tbl], tableCols[tbl], tm[tbl], extraRows)
		if err != nil {
			return rep, err
		}
		rep.RowsVerified += verified
	}
	rep.RowsVerified += convertedReceipts + convertedDrafts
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

func readPGTableMetaAndPKs(ctx context.Context, tx pgx.Tx, tbl string, mapping map[string]datamigrate.ColumnMap) ([]string, []string, bool, map[string]rowKey, error) {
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

	selectPK := make([]string, len(pkCols))
	for i, col := range pkCols {
		selectPK[i] = pgx.Identifier{col}.Sanitize()
	}
	query := "SELECT " + strings.Join(selectPK, ", ") + " FROM " + pgx.Identifier{tbl}.Sanitize()
	if len(pkCols) == 1 {
		query = "SELECT " + selectPK[0] + "::text FROM " + pgx.Identifier{tbl}.Sanitize()
	}
	pkRows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, nil, false, nil, err
	}
	pkSet := map[string]rowKey{}
	for pkRows.Next() {
		var key string
		var values []any
		if len(pkCols) == 1 {
			if err := pkRows.Scan(&key); err != nil {
				pkRows.Close()
				return nil, nil, false, nil, err
			}
		} else {
			var err error
			values, err = pkRows.Values()
			if err != nil {
				pkRows.Close()
				return nil, nil, false, nil, err
			}
			key, err = canonicalPGCompositeRowKey(tbl, pkCols, values, mapping)
			if err != nil {
				pkRows.Close()
				return nil, nil, false, nil, err
			}
		}
		pkSet[key] = rowKey{canonical: key, values: values}
	}
	rowsErr := pkRows.Err()
	pkRows.Close()
	return pkCols, cols, hasAlwaysIdentity, pkSet, rowsErr
}

func canonicalPGCompositeRowKey(table string, cols []string, values []any, mapping map[string]datamigrate.ColumnMap) (string, error) {
	if len(cols) != len(values) {
		return "", fmt.Errorf("table %s: invalid PostgreSQL composite primary key arity", table)
	}
	normalized := make([]any, len(values))
	for i, col := range cols {
		cm, ok := mapping[col]
		if !ok {
			return "", fmt.Errorf("table %s: composite primary key column %s is unmapped", table, col)
		}
		sqliteValue, err := datamigrate.ConvertValue(cm, values[i])
		if err != nil {
			return "", fmt.Errorf("table %s: normalize PostgreSQL key column %s: %w", table, col, err)
		}
		normalized[i] = sqliteValue
	}
	return canonicalCompositeRowKey(table, cols, normalized, mapping)
}

func rowKeySet(keys map[string]rowKey) map[string]bool {
	set := make(map[string]bool, len(keys))
	for key := range keys {
		set[key] = true
	}
	return set
}

func readSQLitePKColumns(ctx context.Context, db *sql.Tx, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, err
		}
		cols = append(cols, col)
	}
	return cols, rows.Err()
}

func sameColumnSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]bool, len(left))
	for _, col := range left {
		seen[col] = true
	}
	for _, col := range right {
		if !seen[col] {
			return false
		}
	}
	return true
}

func readSQLitePKSet(ctx context.Context, db *sql.Tx, tbl string, pkCols []string, mappings map[string]datamigrate.ColumnMap) (map[string]rowKey, error) {
	cols := make([]string, len(pkCols))
	for i, pkCol := range pkCols {
		cols[i] = pgx.Identifier{pkCol}.Sanitize()
	}
	query := "SELECT " + strings.Join(cols, ", ") + " FROM " + pgx.Identifier{tbl}.Sanitize() // #nosec G202 -- sanitized identifiers
	if len(pkCols) == 1 {
		col := cols[0]
		key := "CAST(" + col + " AS TEXT)"
		if mappings[pkCols[0]].PGType == "boolean" {
			key = "CASE " + col + " WHEN 1 THEN 'true' WHEN 0 THEN 'false' END"
		}
		query = "SELECT " + key + " FROM " + pgx.Identifier{tbl}.Sanitize()
	}
	rows, err := db.QueryContext(ctx, query) // #nosec G202,G701 -- validated type-map identifiers
	if err != nil {
		return nil, fmt.Errorf("read sqlite pks %s: %w", tbl, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]rowKey{}
	for rows.Next() {
		if len(pkCols) == 1 {
			var key string
			if err := rows.Scan(&key); err != nil {
				return nil, err
			}
			out[key] = rowKey{canonical: key}
			continue
		}
		values := make([]any, len(pkCols))
		ptrs := make([]any, len(pkCols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		key, err := canonicalCompositeRowKey(tbl, pkCols, values, mappings)
		if err != nil {
			return nil, err
		}
		out[key] = rowKey{canonical: key}
	}
	return out, rows.Err()
}

func upsertTableFromSQLite(ctx context.Context, sqliteDB *sql.Tx, tx pgx.Tx, tbl string, pkCols, cols []string, alwaysIdentity bool, cm map[string]datamigrate.ColumnMap) (int, error) {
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
		if !slices.Contains(pkCols, c) {
			updates = append(updates, fmt.Sprintf(`"%s" = EXCLUDED."%s"`, c, c))
		}
	}
	// Tables with GENERATED ALWAYS AS IDENTITY columns (e.g. mailbox_scheduled_sends.id)
	// reject explicit ID inserts with SQLSTATE 428C9 unless OVERRIDING SYSTEM VALUE is set.
	overridingClause := ""
	if alwaysIdentity {
		overridingClause = " OVERRIDING SYSTEM VALUE"
	}
	quotedPK := make([]string, len(pkCols))
	for i, col := range pkCols {
		quotedPK[i] = pgx.Identifier{col}.Sanitize()
	}
	upsertSQL := fmt.Sprintf(`INSERT INTO %s (%s)%s VALUES (%s) ON CONFLICT (%s) DO `,
		pgx.Identifier{tbl}.Sanitize(), strings.Join(quoted, ", "), overridingClause, strings.Join(placeholders, ", "), strings.Join(quotedPK, ", "))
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
	// #nosec G202 -- sanitized identifiers from PG schema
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
	for _, required := range []struct {
		name, table string
		columns     []string
		markers     []string
	}{
		{"mailbox_password_version_guard", "mailboxes", []string{"id", "password_hash", "password_version", "password_revoke_pending"}, []string{"password_hash", "password_version", "password_revoke_pending"}},
		{"alias_sender_logins_guard", "mailbox_aliases", []string{"id", "tenant_id", "sender_logins"}, []string{"sender_logins"}},
	} {
		exists, columns, err := pgTableGuardColumns(ctx, tx, required.table)
		if err != nil {
			return fmt.Errorf("inspect %s guard schema: %w", required.name, err)
		}
		if !exists {
			continue
		}
		isGuardSchema := false
		for _, marker := range required.markers {
			if _, ok := columns[marker]; ok {
				isGuardSchema = true
				break
			}
		}
		if !isGuardSchema {
			continue
		}
		var missing []string
		for _, column := range required.columns {
			if _, ok := columns[column]; !ok {
				missing = append(missing, column)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("incomplete PostgreSQL guard schema for %s: missing columns %s", required.table, strings.Join(missing, ", "))
		}
		if !hasTrig[required.name] {
			return fmt.Errorf("required PostgreSQL guard trigger %s is missing", required.name)
		}
	}

	var probeErrors []error
	if hasTrig["mailbox_password_version_guard"] {
		if probeErr := probeMailboxGuard(ctx, tx); probeErr != nil {
			probeErrors = append(probeErrors, probeErr)
		}
	}
	if hasTrig["alias_sender_logins_guard"] {
		var probeID int64
		var colType string
		err := queryPGTriggerProbeRow(ctx, tx, `SELECT id, pg_typeof(sender_logins)::text FROM mailbox_aliases LIMIT 1`, &probeID, &colType)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if probeErr := probeEmptyAliasGuard(ctx, tx); probeErr != nil {
				probeErrors = append(probeErrors, probeErr)
			}
		case err != nil:
			probeErrors = append(probeErrors, fmt.Errorf("load alias_sender_logins_guard probe row: %w", err))
		default:
			probeSQL := `UPDATE mailbox_aliases SET sender_logins = ARRAY['__e7_probe_invalid__']::text[] WHERE id = $1`
			if colType == "jsonb" {
				probeSQL = `UPDATE mailbox_aliases SET sender_logins = '["__e7_probe_invalid__"]'::jsonb WHERE id = $1`
			}
			if probeErr := probePGTriggerRejects(ctx, tx, "alias_sender_logins_guard", "23514", "ALIAS_SENDER_LOGIN_NOT_TENANT_MAILBOX", func() error {
				_, err := tx.Exec(ctx, probeSQL, probeID)
				if err != nil {
					return err
				}
				return nil
			}); probeErr != nil {
				probeErrors = append(probeErrors, probeErr)
			}
		}
	}
	return errors.Join(probeErrors...)
}

func pgTableGuardColumns(ctx context.Context, tx pgx.Tx, table string) (bool, map[string]bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname=$1 AND c.relkind IN ('r','p'))`, table).Scan(&exists)
	if err != nil {
		return false, nil, err
	}
	columns := map[string]bool{}
	if !exists {
		return false, columns, nil
	}
	rows, err := tx.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1`, table)
	if err != nil {
		return false, nil, err
	}
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			rows.Close()
			return false, nil, err
		}
		columns[column] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, nil, err
	}
	rows.Close()
	return true, columns, nil
}

func probeMailboxGuard(ctx context.Context, tx pgx.Tx) error {
	var existingID int64
	err := queryPGTriggerProbeRow(ctx, tx, `SELECT id FROM mailboxes ORDER BY id LIMIT 1`, &existingID)
	if err == nil {
		return probePGTriggerRejects(ctx, tx, "mailbox_password_version_guard", "42501", "MAILBOX_PASSWORD_VERSION_IMMUTABLE", func() error {
			_, execErr := tx.Exec(ctx, `UPDATE mailboxes SET password_version = CASE WHEN password_version = 0 THEN 1 ELSE 0 END WHERE id = $1`, existingID)
			return execErr
		})
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load mailbox_password_version_guard probe row: %w", err)
	}
	return probePGTriggerRejects(ctx, tx, "mailbox_password_version_guard", "23514", "MAILBOX_PASSWORD_VERSION_EXHAUSTED", func() error {
		var domainID, tenantID int64
		var fqdn string
		_, domainCols, colErr := pgTableGuardColumns(ctx, tx, "domains")
		if colErr != nil {
			return fmt.Errorf("inspect domains schema for mailbox guard probe: %w", colErr)
		}
		if domainCols["fqdn"] {
			if err := tx.QueryRow(ctx, `SELECT id, tenant_id, fqdn FROM domains ORDER BY id LIMIT 1`).Scan(&domainID, &tenantID, &fqdn); err != nil {
				return fmt.Errorf("find domain fixture for mailbox guard probe: %w", err)
			}
		} else {
			if err := tx.QueryRow(ctx, `SELECT id, tenant_id FROM domains ORDER BY id LIMIT 1`).Scan(&domainID, &tenantID); err != nil {
				return fmt.Errorf("find domain fixture for mailbox guard probe: %w", err)
			}
			fqdn = "invalid.example"
		}
		var probeID int64
		if err := tx.QueryRow(ctx, `SELECT candidate FROM generate_series(-9223372036854775807::bigint,-9223372036854775800::bigint) AS s(candidate)
			WHERE NOT EXISTS (SELECT 1 FROM mailboxes m WHERE m.id=s.candidate) ORDER BY candidate LIMIT 1`).Scan(&probeID); err != nil {
			return fmt.Errorf("find unused mailbox id for guard probe: %w", err)
		}
		localPart := fmt.Sprintf("__e7_guard_probe_%d", probeID)
		address := localPart + "@" + fqdn
		if _, err := tx.Exec(ctx, `INSERT INTO mailboxes(id,tenant_id,domain_id,local_part,address,password_hash,password_version,password_revoke_pending)
			OVERRIDING SYSTEM VALUE VALUES($1,$2,$3,$4,$5,'probe',$6,false)`, probeID, tenantID, domainID, localPart, address, int64(math.MaxInt64)); err != nil {
			return fmt.Errorf("insert mailbox guard probe fixture: %w", err)
		}
		_, err := tx.Exec(ctx, `UPDATE mailboxes SET password_hash='probe-updated' WHERE id=$1`, probeID)
		return err
	})
}

func probeEmptyAliasGuard(ctx context.Context, tx pgx.Tx) error {
	var senderLoginsType string
	if err := tx.QueryRow(ctx, `SELECT format_type(a.atttypid,a.atttypmod) FROM pg_attribute a
		WHERE a.attrelid=to_regclass('mailbox_aliases') AND a.attname='sender_logins' AND a.attnum>0 AND NOT a.attisdropped`).Scan(&senderLoginsType); err != nil {
		return fmt.Errorf("read sender_logins type for empty alias probe: %w", err)
	}
	return probePGTriggerRejects(ctx, tx, "alias_sender_logins_guard", "23514", "ALIAS_SENDER_LOGIN_NOT_TENANT_MAILBOX", func() error {
		var domainID, tenantID int64
		if err := tx.QueryRow(ctx, `SELECT id, tenant_id FROM domains ORDER BY id LIMIT 1`).Scan(&domainID, &tenantID); err != nil {
			return fmt.Errorf("find domain fixture for empty alias probe: %w", err)
		}
		var insertSQL string
		switch senderLoginsType {
		case "jsonb":
			insertSQL = `INSERT INTO mailbox_aliases(id,tenant_id,domain_id,local_part,target,kind,sender_logins)
				OVERRIDING SYSTEM VALUE VALUES(0,$1,$2,'__e7_guard_probe__','__e7_guard_probe__@invalid.example','alias','["__e7_probe_invalid__"]'::jsonb)`
		case "text[]":
			insertSQL = `INSERT INTO mailbox_aliases(id,tenant_id,domain_id,local_part,target,kind,sender_logins)
				OVERRIDING SYSTEM VALUE VALUES(0,$1,$2,'__e7_guard_probe__','__e7_guard_probe__@invalid.example','alias',ARRAY['__e7_probe_invalid__']::text[])`
		default:
			return fmt.Errorf("unsupported sender_logins type %q for empty alias guard probe", senderLoginsType)
		}
		_, err := tx.Exec(ctx, insertSQL, tenantID, domainID)
		return err
	})
}

// queryPGTriggerProbeRow isolates lookup errors so a failing guard lookup does
// not prevent the other restored guards from being checked.
func queryPGTriggerProbeRow(ctx context.Context, tx pgx.Tx, query string, dest ...any) error {
	if _, err := tx.Exec(ctx, `SAVEPOINT e7_pg_trigger_lookup`); err != nil {
		return fmt.Errorf("create trigger lookup savepoint: %w", err)
	}
	err := tx.QueryRow(ctx, query).Scan(dest...)
	if _, rbErr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT e7_pg_trigger_lookup`); rbErr != nil {
		return fmt.Errorf("rollback trigger lookup savepoint: %w", rbErr)
	}
	if _, relErr := tx.Exec(ctx, `RELEASE SAVEPOINT e7_pg_trigger_lookup`); relErr != nil {
		return fmt.Errorf("release trigger lookup savepoint: %w", relErr)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("PostgreSQL lookup failed (SQLSTATE %s)", pgErr.Code)
	}
	return err
}

func probePGTriggerRejects(ctx context.Context, tx pgx.Tx, trigName, wantSQLState, wantMessage string, operation func() error) error {
	if _, err := tx.Exec(ctx, `SAVEPOINT e7_pg_trigger_probe`); err != nil {
		return fmt.Errorf("create trigger probe savepoint: %w", err)
	}
	probeErr := operation()
	if _, rbErr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT e7_pg_trigger_probe`); rbErr != nil {
		return fmt.Errorf("rollback trigger probe savepoint: %w", rbErr)
	}
	if _, relErr := tx.Exec(ctx, `RELEASE SAVEPOINT e7_pg_trigger_probe`); relErr != nil {
		return fmt.Errorf("release trigger probe savepoint: %w", relErr)
	}
	if probeErr == nil {
		return fmt.Errorf("post-restore trigger liveness probe failed: %s did not fire", trigName)
	}
	var pgErr *pgconn.PgError
	if !errors.As(probeErr, &pgErr) {
		return fmt.Errorf("post-restore trigger liveness probe could not be verified: %s returned a non-PostgreSQL error (%T)", trigName, probeErr)
	}
	if pgErr.Code != wantSQLState || pgErr.Message != wantMessage {
		return fmt.Errorf("post-restore trigger liveness probe failed: %s returned SQLSTATE %s; expected SQLSTATE %s and expected guard message", trigName, pgErr.Code, wantSQLState)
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
