package collections

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// 固定的 14 个槽位列顺序（与迁移 0224 一致）。
var allSlotColumns = []string{
	"s_t1", "s_t2", "s_t3", "s_t4",
	"s_n1", "s_n2", "s_n3", "s_n4",
	"s_ts1", "s_ts2", "s_ts3", "s_ts4",
	"s_b1", "s_b2",
}

// slotArgs 按固定列顺序展开槽位值（未映射的列为 nil）。
func slotArgs(vals dc.SlotValues) []any {
	out := make([]any, len(allSlotColumns))
	for i, col := range allSlotColumns {
		out[i] = vals[col]
	}
	return out
}

// 槽位列 SQL 片段（带类型转换的占位符，起始序号由调用方给出）。
func slotInsertPlaceholders(start int) string {
	var b bytes.Buffer
	for i, col := range allSlotColumns {
		st, _ := dc.SlotTypeOf(col)
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "$%d::%s", start+i, slotCast[st])
	}
	return b.String()
}

func slotUpdateSets(start int) string {
	var b bytes.Buffer
	for i, col := range allSlotColumns {
		st, _ := dc.SlotTypeOf(col)
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s = $%d::%s", col, start+i, slotCast[st])
	}
	return b.String()
}

const recordColumns = `id::text, collection, data, version, visibility, scope_kind, scope_ref, owner_mailbox_id, schema_version, size_bytes, created_at, updated_at, deleted_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanRecord(row rowScanner, withData bool) (*Record, error) {
	var (
		r         Record
		data      json.RawMessage
		scopeKind *string
		scopeRef  *int64
		size      int
		deleted   *time.Time
	)
	if err := row.Scan(&r.ID, &r.Collection, &data, &r.Version, &r.Visibility, &scopeKind, &scopeRef, &r.OwnerMailboxID,
		&r.SchemaVersion, &size, &r.CreatedAt, &r.UpdatedAt, &deleted); err != nil {
		return nil, err
	}
	if withData {
		r.Data = data
	}
	if scopeKind != nil && scopeRef != nil {
		r.Scope = &Scope{Kind: dc.ScopeKind(*scopeKind), Ref: *scopeRef}
	}
	r.Deleted = deleted != nil
	return &r, nil
}

func getRecord(ctx context.Context, tx pgx.Tx, tenantID int64, appID, collection, id string, includeDeleted, forUpdate bool) (*Record, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
	}
	q := `SELECT ` + recordColumns + ` FROM integration.collection_records
	       WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND id = $4::uuid`
	if !includeDeleted {
		q += ` AND deleted_at IS NULL`
	}
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rec, err := scanRecord(tx.QueryRow(ctx, q, tenantID, appID, collection, id), true)
	if errors.Is(err, pgx.ErrNoRows) {
		// 不存在与「对调用方不可见」对外不可区分，避免探测他人记录是否存在。
		return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
	}
	if err != nil {
		return nil, mapError(err)
	}
	return rec, nil
}

// ledgerRow 是幂等账本里已存在的请求。
type ledgerRow struct {
	recordID string
}

// claimRequest 在写事务内占用 request_id。replayed 为 true 表示这是重放：调用方应返回已有结果。
// 并发重复请求会在 INSERT 处等待先到者提交 / 回滚，所以同一 request_id 至多执行一次。
func claimRequest(ctx context.Context, tx pgx.Tx, c Caller, requestID, op string, hash []byte, collection, recordID string) (ledgerRow, bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO integration.collection_requests (tenant_id, app_id, mailbox_id, request_id, op, payload_hash, collection, record_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::uuid)
		ON CONFLICT (tenant_id, app_id, mailbox_id, request_id) DO NOTHING`,
		c.TenantID, c.AppID, c.MailboxID, requestID, op, hash, collection, nullableUUID(recordID))
	if err != nil {
		return ledgerRow{}, false, mapError(err)
	}
	if tag.RowsAffected() == 1 {
		return ledgerRow{}, false, nil
	}
	var (
		storedOp   string
		storedHash []byte
		storedRec  *string
	)
	if err = tx.QueryRow(ctx, `
		SELECT op, payload_hash, record_id::text FROM integration.collection_requests
		 WHERE tenant_id = $1 AND app_id = $2 AND mailbox_id = $3 AND request_id = $4`,
		c.TenantID, c.AppID, c.MailboxID, requestID).Scan(&storedOp, &storedHash, &storedRec); err != nil {
		return ledgerRow{}, false, mapError(err)
	}
	if storedOp != op || !bytes.Equal(storedHash, hash) {
		return ledgerRow{}, false, dc.NewError(dc.CodeRequestReused, "request_id was already used for a different request")
	}
	var row ledgerRow
	if storedRec != nil {
		row.recordID = *storedRec
	}
	return row, true, nil
}

func nullableUUID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// compactJSON 去掉多余空白，得到存储用的紧凑 JSON。
func compactJSON(raw json.RawMessage) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, dc.NewError(dc.CodeSchemaViolation, "record is not valid JSON")
	}
	return buf.Bytes(), nil
}

// canonicalValue 把槽位值规整为唯一键哈希里使用的稳定文本。
func canonicalValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

func canonicalNumeric(s string) string {
	if r, ok := new(big.Rat).SetString(s); ok {
		return r.RatString()
	}
	return s
}

// uniqueDomain 是唯一键的作用域：owner 记录在各自所有者内唯一，scoped 在各自范围内唯一，
// app 记录在整个应用内唯一。因此冲突提示只会暴露调用方本来就看得到的范围。
func uniqueDomain(vis dc.Visibility, owner int64, scope *Scope) string {
	switch vis {
	case dc.VisibilityOwner:
		return fmt.Sprintf("o:%d", owner)
	case dc.VisibilityScoped:
		if scope != nil {
			return fmt.Sprintf("s:%s:%d", scope.Kind, scope.Ref)
		}
	}
	return "a"
}

func uniqueKeyHashes(def *Definition, tenantID int64, vals dc.SlotValues, vis dc.Visibility, owner int64, scope *Scope) map[string][]byte {
	out := map[string][]byte{}
	for _, ix := range def.Collection.Indexes {
		if !ix.Unique {
			continue
		}
		parts := make([]string, 0, len(ix.Fields))
		complete := true
		for _, f := range ix.Fields {
			col := def.Slots[f]
			v, ok := vals[col]
			if !ok || v == nil {
				complete = false
				break
			}
			cv := canonicalValue(v)
			if st, _ := dc.SlotTypeOf(col); st == dc.SlotNumeric {
				cv = canonicalNumeric(cv)
			}
			parts = append(parts, cv)
		}
		if !complete {
			continue
		}
		payload, _ := json.Marshal([]any{"urmail.collection.unique.v1", tenantID, def.AppID, def.Name, ix.Name, uniqueDomain(vis, owner, scope), parts})
		sum := sha256.Sum256(payload)
		out[ix.Name] = sum[:]
	}
	return out
}

func writeUniqueKeys(ctx context.Context, tx pgx.Tx, tenantID int64, def *Definition, recordID string, keys map[string][]byte, replace bool) error {
	if replace {
		if _, err := tx.Exec(ctx, `
			DELETE FROM integration.collection_unique_keys
			 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND record_id = $4::uuid`,
			tenantID, def.AppID, def.Name, recordID); err != nil {
			return mapError(err)
		}
	}
	for name, hash := range keys {
		if _, err := tx.Exec(ctx, `
			INSERT INTO integration.collection_unique_keys (tenant_id, app_id, collection, index_name, key_hash, record_id)
			VALUES ($1, $2, $3, $4, $5, $6::uuid)`, tenantID, def.AppID, def.Name, name, hash, recordID); err != nil {
			return mapError(err)
		}
	}
	return nil
}

// InsertInput 是 insert 请求。
type InsertInput struct {
	RequestID  string
	Collection string
	Data       json.RawMessage
	// Visibility 缺省时：集合允许 owner 则用 owner，否则用 app。scoped 必须同时给出 Scope。
	Visibility dc.Visibility
	Scope      *Scope
}

func resolveVisibility(def *Definition, vis dc.Visibility, scope *Scope) (dc.Visibility, *Scope, error) {
	allowed := map[dc.Visibility]bool{}
	for _, v := range def.Collection.Visibility {
		allowed[v] = true
	}
	if vis == "" {
		switch {
		case allowed[dc.VisibilityOwner]:
			vis = dc.VisibilityOwner
		case allowed[dc.VisibilityApp]:
			vis = dc.VisibilityApp
		default:
			return "", nil, dc.NewError(dc.CodeVisibilityNotAllowed, "visibility is required for this collection")
		}
	}
	if !vis.Valid() {
		return "", nil, dc.NewError(dc.CodeInvalidRequest, "unknown visibility %q", vis)
	}
	if !allowed[vis] {
		return "", nil, dc.NewError(dc.CodeVisibilityNotAllowed, "collection %q does not allow %s records", def.Name, vis)
	}
	if vis == dc.VisibilityScoped {
		if scope == nil || !scope.Kind.Valid() || scope.Ref <= 0 {
			return "", nil, dc.NewError(dc.CodeInvalidRequest, "scoped records require scope {kind, ref}")
		}
		return vis, &Scope{Kind: scope.Kind, Ref: scope.Ref}, nil
	}
	if scope != nil {
		return "", nil, dc.NewError(dc.CodeInvalidRequest, "scope is only valid for scoped records")
	}
	return vis, nil, nil
}

// Insert 新建记录。同一 (app, 邮箱, request_id) 只执行一次，重复请求返回首次的结果（Replayed=true）。
func (s *Service) Insert(ctx context.Context, c Caller, in InsertInput) (*Record, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, in.Collection)
	if err != nil {
		return nil, err
	}
	if err = def.requireWritable(); err != nil {
		return nil, err
	}
	vis, scope, err := resolveVisibility(def, in.Visibility, in.Scope)
	if err != nil {
		return nil, err
	}
	data, err := compactJSON(in.Data)
	if err != nil {
		return nil, err
	}
	obj, err := def.Collection.Schema.ValidateRecord(data)
	if err != nil {
		return nil, err
	}
	vals, err := dc.ExtractSlots(def.Collection, def.Slots, obj)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	hash := hashRequest("insert", in.Collection, data, vis, scope)
	replay, replayed, err := claimRequest(ctx, tx, c, in.RequestID, "insert", hash, in.Collection, id)
	if err != nil {
		return nil, err
	}
	if replayed {
		rec, gerr := getRecord(ctx, tx, c.TenantID, c.AppID, in.Collection, replay.recordID, true, false)
		if gerr != nil {
			return nil, gerr
		}
		rec.Replayed = true
		return rec, mapError(tx.Commit(ctx))
	}

	var scopeKind *string
	var scopeRef *int64
	if scope != nil {
		k := string(scope.Kind)
		scopeKind, scopeRef = &k, &scope.Ref
	}
	sArgs := slotArgs(vals)
	args := make([]any, 0, 11+len(sArgs))
	args = append(args, c.TenantID, c.AppID, in.Collection, id, c.MailboxID, string(vis), scopeKind, scopeRef, []byte(data), def.SchemaVersion, len(data))
	args = append(args, sArgs...)
	row := tx.QueryRow(ctx, `
		INSERT INTO integration.collection_records
		    (tenant_id, app_id, collection, id, owner_mailbox_id, visibility, scope_kind, scope_ref, data, schema_version, size_bytes,
		     `+joinColumns(allSlotColumns)+`)
		VALUES ($1, $2, $3, $4::uuid, $5, $6, $7, $8, $9::jsonb, $10, $11, `+slotInsertPlaceholders(12)+`)
		RETURNING `+recordColumns, args...)
	rec, err := scanRecord(row, true)
	if err != nil {
		return nil, mapError(err)
	}
	if err = writeUniqueKeys(ctx, tx, c.TenantID, def, id, uniqueKeyHashes(def, c.TenantID, vals, vis, c.MailboxID, scope), false); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	return rec, nil
}

func joinColumns(cols []string) string {
	var b bytes.Buffer
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(c)
	}
	return b.String()
}

// Get 读取一条记录（只读，受 RLS 约束）。
func (s *Service) Get(ctx context.Context, c Caller, collection, id string) (*Record, error) {
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, collection)
	if err != nil {
		return nil, err
	}
	if err = def.requireReadable(); err != nil {
		return nil, err
	}
	return getRecord(ctx, tx, c.TenantID, c.AppID, collection, id, false, false)
}

// UpdateInput 是 update 请求。默认整体替换 data；Merge=true 时按顶层键合并（值为 null 的键被移除）。
// 记录的可见性与范围创建后不可变。
type UpdateInput struct {
	RequestID  string
	Collection string
	ID         string
	Data       json.RawMessage
	Merge      bool
	// IfVersion 非空时启用乐观并发：版本不一致返回 COLLECTION_VERSION_CONFLICT。
	IfVersion *int
}

// Update 更新记录。
func (s *Service) Update(ctx context.Context, c Caller, in UpdateInput) (*Record, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(in.ID); err != nil {
		return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
	}
	data, err := compactJSON(in.Data)
	if err != nil {
		return nil, err
	}
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, in.Collection)
	if err != nil {
		return nil, err
	}
	if err = def.requireWritable(); err != nil {
		return nil, err
	}
	hash := hashRequest("update", in.Collection, in.ID, data, in.Merge, in.IfVersion)
	_, replayed, err := claimRequest(ctx, tx, c, in.RequestID, "update", hash, in.Collection, in.ID)
	if err != nil {
		return nil, err
	}
	if replayed {
		rec, gerr := getRecord(ctx, tx, c.TenantID, c.AppID, in.Collection, in.ID, true, false)
		if gerr != nil {
			return nil, gerr
		}
		rec.Replayed = true
		return rec, mapError(tx.Commit(ctx))
	}
	cur, err := getRecord(ctx, tx, c.TenantID, c.AppID, in.Collection, in.ID, false, true)
	if err != nil {
		return nil, err
	}
	if in.IfVersion != nil && *in.IfVersion != cur.Version {
		return nil, dc.NewError(dc.CodeVersionConflict, "the record was modified (current version %d)", cur.Version)
	}
	next := data
	if in.Merge {
		if next, err = mergeObjects(cur.Data, data); err != nil {
			return nil, err
		}
	}
	obj, err := def.Collection.Schema.ValidateRecord(next)
	if err != nil {
		return nil, err
	}
	vals, err := dc.ExtractSlots(def.Collection, def.Slots, obj)
	if err != nil {
		return nil, err
	}
	sArgs := slotArgs(vals)
	args := make([]any, 0, 7+len(sArgs))
	args = append(args, c.TenantID, c.AppID, in.Collection, in.ID, []byte(next), def.SchemaVersion, len(next))
	args = append(args, sArgs...)
	row := tx.QueryRow(ctx, `
		UPDATE integration.collection_records
		   SET data = $5::jsonb, schema_version = $6, size_bytes = $7, version = version + 1, updated_at = now(), `+slotUpdateSets(8)+`
		 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND id = $4::uuid AND deleted_at IS NULL
		RETURNING `+recordColumns, args...)
	rec, err := scanRecord(row, true)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
		}
		return nil, mapError(err)
	}
	if err = writeUniqueKeys(ctx, tx, c.TenantID, def, in.ID, uniqueKeyHashes(def, c.TenantID, vals, rec.Visibility, rec.OwnerMailboxID, rec.Scope), true); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	return rec, nil
}

// mergeObjects 按 JSON Merge Patch（仅顶层）合并：patch 中值为 null 的键被移除。
func mergeObjects(base, patch json.RawMessage) (json.RawMessage, error) {
	var b, p map[string]json.RawMessage
	if err := json.Unmarshal(base, &b); err != nil || b == nil {
		return nil, dc.NewError(dc.CodeUnavailable, "the stored record is unreadable")
	}
	if err := json.Unmarshal(patch, &p); err != nil || p == nil {
		return nil, dc.NewError(dc.CodeSchemaViolation, "a merge update must be a JSON object")
	}
	for k, v := range p {
		if string(bytes.TrimSpace(v)) == "null" {
			delete(b, k)
			continue
		}
		b[k] = v
	}
	out, err := json.Marshal(b)
	if err != nil {
		return nil, dc.NewError(dc.CodeSchemaViolation, "record is not valid JSON")
	}
	return out, nil
}

// DeleteInput 是 delete 请求。
type DeleteInput struct {
	RequestID  string
	Collection string
	ID         string
	IfVersion  *int
}

// Delete 软删除记录：立即对所有读取不可见，并在集合的保留期（retention.soft_delete_days）后物理清除。
func (s *Service) Delete(ctx context.Context, c Caller, in DeleteInput) (*Record, error) {
	if err := validateRequestID(in.RequestID); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(in.ID); err != nil {
		return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
	}
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, in.Collection)
	if err != nil {
		return nil, err
	}
	if err = def.requireWritable(); err != nil {
		return nil, err
	}
	hash := hashRequest("delete", in.Collection, in.ID, in.IfVersion)
	_, replayed, err := claimRequest(ctx, tx, c, in.RequestID, "delete", hash, in.Collection, in.ID)
	if err != nil {
		return nil, err
	}
	if replayed {
		rec, gerr := getRecord(ctx, tx, c.TenantID, c.AppID, in.Collection, in.ID, true, false)
		if gerr != nil {
			return nil, gerr
		}
		rec.Data, rec.Replayed = nil, true
		return rec, mapError(tx.Commit(ctx))
	}
	cur, err := getRecord(ctx, tx, c.TenantID, c.AppID, in.Collection, in.ID, false, true)
	if err != nil {
		return nil, err
	}
	if in.IfVersion != nil && *in.IfVersion != cur.Version {
		return nil, dc.NewError(dc.CodeVersionConflict, "the record was modified (current version %d)", cur.Version)
	}
	row := tx.QueryRow(ctx, `
		UPDATE integration.collection_records
		   SET deleted_at = now(), updated_at = now(), version = version + 1
		 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND id = $4::uuid AND deleted_at IS NULL
		RETURNING `+recordColumns, c.TenantID, c.AppID, in.Collection, in.ID)
	rec, err := scanRecord(row, false)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, dc.NewError(dc.CodeRecordNotFound, "record not found")
		}
		return nil, mapError(err)
	}
	// 软删除后释放唯一键，使同一唯一值可以被新记录使用。
	if err = writeUniqueKeys(ctx, tx, c.TenantID, def, in.ID, nil, true); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	return rec, nil
}
