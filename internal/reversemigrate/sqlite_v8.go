package reversemigrate

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/datamigrate"
)

type sqliteV8Plan struct {
	Receipts      []sendReceiptRow
	Drafts        []draftJobRow
	HandledTables map[string]bool
}

type sendReceiptRow struct {
	TenantID, MailboxID                                               int64
	RequestKey, RequestHash, MessageID                                string
	Status, SentCopyState, RawSecret, SMTPSecret, SMTPPasswordVersion string
	DraftFolder                                                       string
	DraftUID, DraftUIDValidity                                        int64
	DraftReleased                                                     bool
	ClaimToken                                                        int64
	LeaseUntil, CopyPendingSince, AcceptedAt                          *time.Time
	NextAttemptAt                                                     time.Time
	CopyAttempts                                                      int32
	LastError                                                         string
	CreatedAt, UpdatedAt                                              time.Time
	skip                                                              bool
}

type draftJobRow struct {
	TenantID, MailboxID int64
	RequestKey          string
	Payload             json.RawMessage
	CreatedAt           time.Time
	skip                bool
}

func tableExists(ctx context.Context, source *sql.Tx, table string) (bool, error) {
	var exists bool
	err := source.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists)
	return exists, err
}

func validateSQLiteColumns(ctx context.Context, source *sql.Tx, table string, want []string) error {
	rows, err := source.QueryContext(ctx, "SELECT name, hidden FROM pragma_table_xinfo(?) ORDER BY cid", table)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var name string
		var hidden int
		if err := rows.Scan(&name, &hidden); err != nil {
			return err
		}
		if hidden != 0 {
			return fmt.Errorf("unexpected hidden/generated column %s (hidden=%d)", name, hidden)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("unexpected columns %v, want %v", got, want)
	}
	return nil
}

// validateDatamigrateMeta recognizes only the exact marker emitted by the
// forward importer. It is control metadata and is never copied to PostgreSQL.
func validateDatamigrateMeta(ctx context.Context, source *sql.Tx) error {
	exists, err := tableExists(ctx, source, "datamigrate_meta")
	if err != nil || !exists {
		return err
	}
	var ddl string
	if err := source.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='table' AND name='datamigrate_meta'").Scan(&ddl); err != nil {
		return err
	}
	got := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(ddl)), " "))
	got = strings.NewReplacer(" (", "(", "( ", "(", " )", ")", " ,", ",", ", ", ",").Replace(got)
	want := "create table datamigrate_meta(state text not null primary key,finished_at text not null default(cast(strftime('%s','now') as integer)))"
	if got != want {
		return errors.New("datamigrate_meta has an unknown schema")
	}
	rows, err := source.QueryContext(ctx, "SELECT state,finished_at FROM datamigrate_meta")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var state, finished string
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return errors.New("datamigrate_meta must contain exactly one done marker")
	}
	if err := rows.Scan(&state, &finished); err != nil {
		return err
	}
	if state != "done" || strings.TrimSpace(finished) == "" {
		return errors.New("datamigrate_meta has an unknown state")
	}
	if rows.Next() {
		return errors.New("datamigrate_meta must contain exactly one done marker")
	}
	return rows.Err()
}

func prepareSQLiteV8Plan(ctx context.Context, source *sql.Tx, target pgx.Tx, tm datamigrate.TypeMap) (sqliteV8Plan, []string, error) {
	plan := sqliteV8Plan{HandledTables: map[string]bool{}}
	var blockers []string
	if len(tm["mailbox_send_receipts"]) == 0 || len(tm["mailbox_jobs"]) == 0 {
		return plan, nil, nil
	}
	ledgerExists, err := tableExists(ctx, source, "mailbox_send_ledger")
	if err != nil {
		return plan, nil, err
	}
	if ledgerExists {
		want := []string{"id", "tenant_id", "mailbox_id", "request_key", "request_hash", "message_id", "raw_secret", "smtp_secret", "smtp_password_version", "status", "claim_token", "lease_until", "sent_copy_state", "copy_attempts", "copy_pending_since", "accepted_at", "last_error", "draft_folder", "draft_uid", "draft_uidvalidity", "draft_released", "next_attempt_at", "created_at", "updated_at"}
		if err := validateSQLiteColumns(ctx, source, "mailbox_send_ledger", want); err != nil {
			blockers = append(blockers, "mailbox_send_ledger: "+err.Error())
		} else {
			plan.HandledTables["mailbox_send_ledger"] = true
			plan.Receipts, err = readSQLiteSendLedger(ctx, source)
			if err != nil {
				return plan, nil, err
			}
		}
	}
	seenReceipts := map[string]bool{}
	for i, row := range plan.Receipts {
		natural := fmt.Sprintf("%d/%d/%s", row.TenantID, row.MailboxID, row.RequestKey)
		if seenReceipts[natural] {
			blockers = append(blockers, fmt.Sprintf("mailbox_send_ledger has duplicate natural key %q", row.RequestKey))
			continue
		}
		seenReceipts[natural] = true
		if err := validateSendReceipt(row); err != nil {
			blockers = append(blockers, fmt.Sprintf("mailbox_send_ledger key=%q: %v", row.RequestKey, err))
			continue
		}
		mapped, mappedFound, err := findSQLiteMappedReceipt(ctx, source, tm["mailbox_send_receipts"], row.TenantID, row.MailboxID, row.RequestKey)
		if err != nil {
			return plan, nil, err
		}
		if mappedFound && !equalSendReceipt(row, mapped) {
			blockers = append(blockers, fmt.Sprintf("mailbox_send_ledger key=%q conflicts with SQLite mailbox_send_receipts", row.RequestKey))
			continue
		}
		pgRow, pgFound, err := findPGSendReceipt(ctx, target, row.TenantID, row.MailboxID, row.RequestKey)
		if err != nil {
			return plan, nil, err
		}
		if pgFound && !equalSendReceipt(row, pgRow) {
			blockers = append(blockers, fmt.Sprintf("mailbox_send_ledger key=%q conflicts with PostgreSQL mailbox_send_receipts", row.RequestKey))
			continue
		}
		if mappedFound {
			plan.Receipts[i].skip = true
		}
	}

	draftExists, err := tableExists(ctx, source, "mailbox_draft_journal")
	if err != nil {
		return plan, nil, err
	}
	if draftExists {
		want := []string{"id", "tenant_id", "mailbox_id", "request_key", "digest", "message_id", "status", "result_json", "folder", "uid", "uidvalidity", "created_at"}
		if err := validateSQLiteColumns(ctx, source, "mailbox_draft_journal", want); err != nil {
			blockers = append(blockers, "mailbox_draft_journal: "+err.Error())
		} else {
			plan.HandledTables["mailbox_draft_journal"] = true
			plan.Drafts, err = readSQLiteDraftJournal(ctx, source)
			if err != nil {
				blockers = append(blockers, err.Error())
			}
		}
	}
	seenDrafts := map[string]bool{}
	for i, row := range plan.Drafts {
		natural := fmt.Sprintf("%d/%d/%s", row.TenantID, row.MailboxID, row.RequestKey)
		if seenDrafts[natural] {
			blockers = append(blockers, fmt.Sprintf("mailbox_draft_journal has duplicate natural key %q", row.RequestKey))
			continue
		}
		seenDrafts[natural] = true
		mapped, mappedFound, err := findSQLiteMappedDraftJob(ctx, source, row.TenantID, row.MailboxID, row.RequestKey)
		if err != nil {
			return plan, nil, err
		}
		if mappedFound && !equalDraftJob(row, mapped) {
			blockers = append(blockers, fmt.Sprintf("mailbox_draft_journal key=%q conflicts with SQLite mailbox_jobs", row.RequestKey))
			continue
		}
		pgRow, pgFound, err := findPGDraftJob(ctx, target, row.TenantID, row.MailboxID, row.RequestKey)
		if err != nil {
			return plan, nil, err
		}
		if pgFound && !equalDraftJob(row, pgRow) {
			blockers = append(blockers, fmt.Sprintf("mailbox_draft_journal key=%q conflicts with PostgreSQL mailbox_jobs", row.RequestKey))
			continue
		}
		plan.Drafts[i].skip = mappedFound
	}
	return plan, blockers, nil
}

func readSQLiteSendLedger(ctx context.Context, source *sql.Tx) ([]sendReceiptRow, error) {
	rows, err := source.QueryContext(ctx, `SELECT tenant_id,mailbox_id,request_key,request_hash,message_id,raw_secret,smtp_secret,smtp_password_version,status,claim_token,lease_until,sent_copy_state,copy_attempts,copy_pending_since,accepted_at,last_error,draft_folder,draft_uid,draft_uidvalidity,draft_released,next_attempt_at,created_at,updated_at FROM mailbox_send_ledger ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []sendReceiptRow
	for rows.Next() {
		var r sendReceiptRow
		var lease, pending, accepted, next, created, updated int64
		var released int64
		if err := rows.Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &r.RequestHash, &r.MessageID, &r.RawSecret, &r.SMTPSecret, &r.SMTPPasswordVersion, &r.Status, &r.ClaimToken, &lease, &r.SentCopyState, &r.CopyAttempts, &pending, &accepted, &r.LastError, &r.DraftFolder, &r.DraftUID, &r.DraftUIDValidity, &released, &next, &created, &updated); err != nil {
			return nil, err
		}
		r.Status = pgReceiptStatus(r.Status)
		if released != 0 && released != 1 {
			return nil, fmt.Errorf("mailbox_send_ledger key=%q has invalid draft_released=%d", r.RequestKey, released)
		}
		r.DraftReleased = released == 1
		r.LeaseUntil = optionalUnixMicro(lease)
		r.CopyPendingSince = optionalUnixMicro(pending)
		r.AcceptedAt = optionalUnixMicro(accepted)
		r.NextAttemptAt = time.UnixMicro(next).UTC()
		r.CreatedAt = time.UnixMicro(created).UTC()
		r.UpdatedAt = time.UnixMicro(updated).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func optionalUnixMicro(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := time.UnixMicro(v).UTC()
	return &t
}
func pgReceiptStatus(v string) string {
	if v == "created" {
		return "prepared"
	}
	return v
}

func validateSendReceipt(r sendReceiptRow) error {
	if r.TenantID <= 0 || r.MailboxID <= 0 {
		return errors.New("tenant/mailbox id must be positive")
	}
	if len(r.RequestKey) < 16 || len(r.RequestKey) > 128 {
		return errors.New("request key violates PostgreSQL constraints")
	}
	if !validSHA256Hex(r.RequestHash) {
		return errors.New("request_hash must be a 64-character hexadecimal SHA-256")
	}
	if len(r.MessageID) < 3 || len(r.MessageID) > 998 || len(r.RawSecret) > 33554432 {
		return errors.New("message id/raw secret violates PostgreSQL constraints")
	}
	if !slices.Contains([]string{"prepared", "submitting", "accepted", "uncertain", "rejected"}, r.Status) {
		return fmt.Errorf("unsupported status %q", r.Status)
	}
	if !slices.Contains([]string{"none", "pending", "unknown", "complete", "held"}, r.SentCopyState) {
		return fmt.Errorf("unsupported sent-copy state %q", r.SentCopyState)
	}
	if r.DraftUID < 0 || r.DraftUID > 4294967295 || r.DraftUIDValidity < 0 || r.DraftUIDValidity > 4294967295 {
		return errors.New("draft UID violates PostgreSQL constraints")
	}
	return nil
}

func equalSendReceipt(a, b sendReceiptRow) bool {
	return a.TenantID == b.TenantID && a.MailboxID == b.MailboxID && a.RequestKey == b.RequestKey && a.RequestHash == b.RequestHash && a.MessageID == b.MessageID && a.Status == b.Status && a.SentCopyState == b.SentCopyState && a.RawSecret == b.RawSecret && a.SMTPSecret == b.SMTPSecret && a.SMTPPasswordVersion == b.SMTPPasswordVersion && a.DraftFolder == b.DraftFolder && a.DraftUID == b.DraftUID && a.DraftUIDValidity == b.DraftUIDValidity && a.DraftReleased == b.DraftReleased && a.ClaimToken == b.ClaimToken && sameTime(a.LeaseUntil, b.LeaseUntil) && a.NextAttemptAt.Equal(b.NextAttemptAt) && a.CopyAttempts == b.CopyAttempts && sameTime(a.CopyPendingSince, b.CopyPendingSince) && sameTime(a.AcceptedAt, b.AcceptedAt) && a.LastError == b.LastError && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}
func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func findPGSendReceipt(ctx context.Context, tx pgx.Tx, tenant, mailbox int64, key string) (sendReceiptRow, bool, error) {
	var r sendReceiptRow
	var lease, pending, accepted pgtype.Timestamptz
	err := tx.QueryRow(ctx, `SELECT tenant_id,mailbox_id,request_key,request_hash,message_id,status,sent_copy_state,raw_secret,smtp_secret,smtp_password_version,draft_folder,draft_uid,draft_uidvalidity,draft_released,claim_token,lease_until,next_attempt_at,copy_attempts,copy_pending_since,accepted_at,last_error,created_at,updated_at FROM mailbox_send_receipts WHERE tenant_id=$1 AND mailbox_id=$2 AND request_key=$3`, tenant, mailbox, key).Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &r.RequestHash, &r.MessageID, &r.Status, &r.SentCopyState, &r.RawSecret, &r.SMTPSecret, &r.SMTPPasswordVersion, &r.DraftFolder, &r.DraftUID, &r.DraftUIDValidity, &r.DraftReleased, &r.ClaimToken, &lease, &r.NextAttemptAt, &r.CopyAttempts, &pending, &accepted, &r.LastError, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.LeaseUntil = nullableTime(lease)
	r.CopyPendingSince = nullableTime(pending)
	r.AcceptedAt = nullableTime(accepted)
	r.NextAttemptAt = r.NextAttemptAt.UTC()
	r.CreatedAt = r.CreatedAt.UTC()
	r.UpdatedAt = r.UpdatedAt.UTC()
	return r, true, nil
}
func nullableTime(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time.UTC()
	return &t
}

func findSQLiteMappedReceipt(ctx context.Context, source *sql.Tx, tm map[string]datamigrate.ColumnMap, tenant, mailbox int64, key string) (sendReceiptRow, bool, error) {
	var r sendReceiptRow
	exists, err := tableExists(ctx, source, "mailbox_send_receipts")
	if err != nil || !exists {
		return r, false, err
	}
	var lease, pending, accepted sql.NullInt64
	var next, created, updated int64
	var released int64
	err = source.QueryRowContext(ctx, `SELECT tenant_id,mailbox_id,request_key,request_hash,message_id,status,sent_copy_state,raw_secret,smtp_secret,smtp_password_version,draft_folder,draft_uid,draft_uidvalidity,draft_released,claim_token,lease_until,next_attempt_at,copy_attempts,copy_pending_since,accepted_at,last_error,created_at,updated_at FROM mailbox_send_receipts WHERE tenant_id=? AND mailbox_id=? AND request_key=?`, tenant, mailbox, key).Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &r.RequestHash, &r.MessageID, &r.Status, &r.SentCopyState, &r.RawSecret, &r.SMTPSecret, &r.SMTPPasswordVersion, &r.DraftFolder, &r.DraftUID, &r.DraftUIDValidity, &released, &r.ClaimToken, &lease, &next, &r.CopyAttempts, &pending, &accepted, &r.LastError, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.DraftReleased = released == 1
	var decodeErr error
	if r.LeaseUntil, decodeErr = decodedTime(tm["lease_until"], lease); decodeErr != nil {
		return r, false, decodeErr
	}
	if r.CopyPendingSince, decodeErr = decodedTime(tm["copy_pending_since"], pending); decodeErr != nil {
		return r, false, decodeErr
	}
	if r.AcceptedAt, decodeErr = decodedTime(tm["accepted_at"], accepted); decodeErr != nil {
		return r, false, decodeErr
	}
	if r.NextAttemptAt, decodeErr = requiredDecodedTime(tm["next_attempt_at"], next); decodeErr != nil {
		return r, false, decodeErr
	}
	if r.CreatedAt, decodeErr = requiredDecodedTime(tm["created_at"], created); decodeErr != nil {
		return r, false, decodeErr
	}
	if r.UpdatedAt, decodeErr = requiredDecodedTime(tm["updated_at"], updated); decodeErr != nil {
		return r, false, decodeErr
	}
	r.Status = pgReceiptStatus(r.Status)
	return r, true, nil
}
func decodedTime(cm datamigrate.ColumnMap, v sql.NullInt64) (*time.Time, error) { //nolint:nilnil // nil *time.Time represents SQL NULL
	if !v.Valid {
		return nil, nil //nolint:nilnil // nil *time.Time represents SQL NULL
	}
	t, err := DecodeSQLiteValue(cm, v.Int64)
	if err != nil {
		return nil, err
	}
	tt, ok := t.(time.Time)
	if !ok {
		return nil, fmt.Errorf("unexpected time encoding result %T", t)
	}
	return &tt, nil
}
func requiredDecodedTime(cm datamigrate.ColumnMap, v int64) (time.Time, error) {
	t, err := DecodeSQLiteValue(cm, v)
	if err != nil {
		return time.Time{}, err
	}
	tt, ok := t.(time.Time)
	if !ok {
		return time.Time{}, fmt.Errorf("unexpected time encoding result %T", t)
	}
	return tt, nil
}

func readSQLiteDraftJournal(ctx context.Context, source *sql.Tx) ([]draftJobRow, error) {
	rows, err := source.QueryContext(ctx, `SELECT tenant_id,mailbox_id,request_key,digest,message_id,status,result_json,folder,uid,uidvalidity,created_at FROM mailbox_draft_journal ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []draftJobRow
	for rows.Next() {
		var r draftJobRow
		var digest, messageID, status, result, folder string
		var uid, validity, created int64
		if err := rows.Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &digest, &messageID, &status, &result, &folder, &uid, &validity, &created); err != nil {
			return nil, err
		}
		if status != "done" {
			return nil, fmt.Errorf("mailbox_draft_journal key=%q has unresolved status %q", r.RequestKey, status)
		}
		var receipt struct {
			Digest    string `json:"digest"`
			MessageID string `json:"message_id"`
			RawDigest string `json:"raw_digest"`
			Result    struct {
				Folder      string `json:"folder"`
				UID         uint32 `json:"uid"`
				UIDValidity uint32 `json:"uid_validity"`
			} `json:"result"`
		}
		if result == "" || json.Unmarshal([]byte(result), &receipt) != nil {
			return nil, fmt.Errorf("mailbox_draft_journal key=%q has incomplete or inconsistent result_json", r.RequestKey)
		}
		if !validSHA256Hex(digest) || !validSHA256Hex(receipt.Digest) || !validSHA256Hex(receipt.RawDigest) {
			return nil, fmt.Errorf("mailbox_draft_journal key=%q has invalid SHA-256 digest", r.RequestKey)
		}
		if uid <= 0 || uint64(uid) > uint64(^uint32(0)) || validity <= 0 || uint64(validity) > uint64(^uint32(0)) {
			return nil, fmt.Errorf("mailbox_draft_journal key=%q has invalid UID or UIDVALIDITY", r.RequestKey)
		}
		if receipt.Digest != digest || receipt.MessageID != messageID || receipt.Result.Folder != folder || int64(receipt.Result.UID) != uid || int64(receipt.Result.UIDValidity) != validity {
			return nil, fmt.Errorf("mailbox_draft_journal key=%q has incomplete or inconsistent result_json", r.RequestKey)
		}
		r.Payload = json.RawMessage(result)
		r.CreatedAt = time.UnixMicro(created).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func validSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func equalDraftJob(a, b draftJobRow) bool {
	return a.TenantID == b.TenantID && a.MailboxID == b.MailboxID && a.RequestKey == b.RequestKey && canonicalJSON(a.Payload) == canonicalJSON(b.Payload)
}
func canonicalJSON(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func findPGDraftJob(ctx context.Context, tx pgx.Tx, tenant, mailbox int64, key string) (draftJobRow, bool, error) {
	var r draftJobRow
	var payload []byte
	var status string
	err := tx.QueryRow(ctx, `SELECT tenant_id,mailbox_id,idempotency_key,payload,status FROM mailbox_jobs WHERE tenant_id=$1 AND mailbox_id=$2 AND kind='draft_save' AND idempotency_key=$3`, tenant, mailbox, key).Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &payload, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if status != "done" {
		return r, true, fmt.Errorf("PostgreSQL draft_save has non-done status %q", status)
	}
	r.Payload = payload
	return r, true, nil
}
func findSQLiteMappedDraftJob(ctx context.Context, source *sql.Tx, tenant, mailbox int64, key string) (draftJobRow, bool, error) {
	var r draftJobRow
	var payload, status string
	exists, err := tableExists(ctx, source, "mailbox_jobs")
	if err != nil || !exists {
		return r, false, err
	}
	err = source.QueryRowContext(ctx, `SELECT tenant_id,mailbox_id,idempotency_key,payload,status FROM mailbox_jobs WHERE tenant_id=? AND mailbox_id=? AND kind='draft_save' AND idempotency_key=?`, tenant, mailbox, key).Scan(&r.TenantID, &r.MailboxID, &r.RequestKey, &payload, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if status != "done" {
		return r, true, fmt.Errorf("SQLite draft_save has non-done status %q", status)
	}
	r.Payload = json.RawMessage(payload)
	return r, true, nil
}

func applySQLiteV8Plan(ctx context.Context, _ *sql.Tx, target pgx.Tx, plan sqliteV8Plan) (int, int, error) {
	var receiptCount, draftCount int
	for _, r := range plan.Receipts {
		if r.skip {
			continue
		}
		_, err := target.Exec(ctx, `INSERT INTO mailbox_send_receipts(tenant_id,mailbox_id,request_key,request_hash,message_id,status,sent_copy_state,raw_secret,smtp_secret,smtp_password_version,draft_folder,draft_uid,draft_uidvalidity,draft_released,claim_token,lease_until,next_attempt_at,copy_attempts,copy_pending_since,accepted_at,last_error,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23) ON CONFLICT(tenant_id,mailbox_id,request_key) DO NOTHING`, r.TenantID, r.MailboxID, r.RequestKey, r.RequestHash, r.MessageID, r.Status, r.SentCopyState, r.RawSecret, r.SMTPSecret, r.SMTPPasswordVersion, r.DraftFolder, r.DraftUID, r.DraftUIDValidity, r.DraftReleased, r.ClaimToken, r.LeaseUntil, r.NextAttemptAt, r.CopyAttempts, r.CopyPendingSince, r.AcceptedAt, r.LastError, r.CreatedAt, r.UpdatedAt)
		if err != nil {
			return 0, 0, err
		}
		got, ok, err := findPGSendReceipt(ctx, target, r.TenantID, r.MailboxID, r.RequestKey)
		if err != nil {
			return 0, 0, fmt.Errorf("mailbox_send_ledger key=%q PostgreSQL readback: %w", r.RequestKey, err)
		}
		if !ok || !equalSendReceipt(r, got) {
			return 0, 0, fmt.Errorf("mailbox_send_ledger key=%q PostgreSQL readback did not match converted row", r.RequestKey)
		}
		receiptCount++
	}
	for _, r := range plan.Drafts {
		if r.skip {
			continue
		}
		_, err := target.Exec(ctx, `INSERT INTO mailbox_jobs(tenant_id,mailbox_id,kind,idempotency_key,payload,status,created_at,updated_at) VALUES($1,$2,'draft_save',$3,$4::jsonb,'done',$5,$5) ON CONFLICT(tenant_id,mailbox_id,kind,idempotency_key) DO NOTHING`, r.TenantID, r.MailboxID, r.RequestKey, []byte(r.Payload), r.CreatedAt)
		if err != nil {
			return receiptCount, 0, err
		}
		got, ok, err := findPGDraftJob(ctx, target, r.TenantID, r.MailboxID, r.RequestKey)
		if err != nil {
			return receiptCount, 0, fmt.Errorf("mailbox_draft_journal key=%q PostgreSQL readback: %w", r.RequestKey, err)
		}
		if !ok || !equalDraftJob(r, got) {
			return receiptCount, 0, fmt.Errorf("mailbox_draft_journal key=%q PostgreSQL readback did not match converted row", r.RequestKey)
		}
		draftCount++
	}
	return receiptCount, draftCount, nil
}
