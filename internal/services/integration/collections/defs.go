package collections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// ReconcileResult 是一次 reconcile 的结果摘要（供安装 / 升级流程写审计与告警）。
type ReconcileResult struct {
	Created  []string `json:"created,omitempty"`
	Updated  []string `json:"updated,omitempty"`
	Retired  []string `json:"retired,omitempty"`
	ReadOnly []string `json:"read_only,omitempty"`
	// Warnings 是面向运维的告警文案（如降级只读）；不含集合内容。
	Warnings []string `json:"warnings,omitempty"`
}

const backfillBatch = 500

// Reconcile 把应用清单里的 collections[] 与数据库中的定义对齐（安装 / 启用 / 升级时调用，幂等）。
//
//   - 新集合：写入定义、槽位映射与配额用量。
//   - 已有集合：必须是纯增量演进（dc.CheckEvolution），否则整体拒绝（错误码 COLLECTION_BREAKING_CHANGE），
//     数据库不留下任何半成品；新增被索引字段会分配槽位并对存量记录回填，回填完成前该字段不可查询。
//   - 降级（声明的 schema_version 低于库里的）：集合变为只读并告警，数据与既有定义原样保留。
//   - 新版本不再声明的集合：标记 retired（数据保留，应用不可访问；重新声明后恢复）。
//
// decls 可以为空（应用没有集合）：此时其全部已有集合被标记为 retired。
func (s *Service) Reconcile(ctx context.Context, tenantID int64, appID, appVersion string, decls []*dc.Collection) (*ReconcileResult, error) {
	return s.reconcile(ctx, tenantID, appID, appVersion, decls, false)
}

// ValidateReconcile runs the exact same compatibility and slot checks as
// Reconcile inside a rolled-back transaction so failed package installs or
// concurrent activations never mutate existing collection definitions.
func (s *Service) ValidateReconcile(ctx context.Context, tenantID int64, appID, appVersion string, decls []*dc.Collection) error {
	_, err := s.reconcile(ctx, tenantID, appID, appVersion, decls, true)
	return err
}

func (s *Service) reconcile(ctx context.Context, tenantID int64, appID, appVersion string, decls []*dc.Collection, dryRun bool) (*ReconcileResult, error) {
	if tenantID <= 0 || appID == "" {
		return nil, dc.NewError(dc.CodeInvalidRequest, "tenant and app are required")
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	if len(decls) == 0 {
		// 快速路径：没有声明、也没有尚未退役的集合（绝大多数应用）时不加锁、不写入。
		var has bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.collection_defs WHERE tenant_id = $1 AND app_id = $2 AND NOT retired)`, tenantID, appID).Scan(&has); err != nil {
			return nil, mapError(err)
		}
		if !has {
			return &ReconcileResult{}, nil
		}
	}
	// 同一应用的 reconcile 串行化（安装 / 启用 / 升级可能并发到达）。
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('urmail.collections.reconcile:' || $1 || ':' || $2, 0))`, fmt.Sprint(tenantID), appID); err != nil {
		return nil, mapError(err)
	}
	res := &ReconcileResult{}
	declared := make([]string, 0, len(decls))
	var needBackfill []string
	for _, next := range decls {
		declared = append(declared, next.Name)
		backfill, rerr := s.reconcileOne(ctx, tx, tenantID, appID, appVersion, next, res)
		if rerr != nil {
			return nil, rerr
		}
		if backfill {
			needBackfill = append(needBackfill, next.Name)
		}
	}
	rows, err := tx.Query(ctx, `
		UPDATE integration.collection_defs SET retired = true, updated_at = now()
		 WHERE tenant_id = $1 AND app_id = $2 AND NOT retired AND name <> ALL($3::text[])
		RETURNING name`, tenantID, appID, declared)
	if err != nil {
		return nil, mapError(err)
	}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return nil, mapError(err)
		}
		res.Retired = append(res.Retired, name)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	if dryRun {
		sort.Strings(res.Retired)
		return res, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	sort.Strings(res.Retired)
	for _, name := range needBackfill {
		if err = s.Backfill(ctx, tenantID, appID, name); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (s *Service) reconcileOne(ctx context.Context, tx pgx.Tx, tenantID int64, appID, appVersion string, next *dc.Collection, res *ReconcileResult) (needBackfill bool, err error) {
	var (
		storedVersion int
		declaration   json.RawMessage
		slotMapRaw    json.RawMessage
		pending       []string
	)
	err = tx.QueryRow(ctx, `
		SELECT schema_version, declaration, slot_map, pending_fields
		  FROM integration.collection_defs
		 WHERE tenant_id = $1 AND app_id = $2 AND name = $3
		 FOR UPDATE`, tenantID, appID, next.Name).
		Scan(&storedVersion, &declaration, &slotMapRaw, &pending)
	if errors.Is(err, pgx.ErrNoRows) {
		slots, _, aerr := dc.AllocateSlots(next, nil)
		if aerr != nil {
			return false, aerr
		}
		slotJSON, _ := json.Marshal(slots)
		if _, err = tx.Exec(ctx, `
			INSERT INTO integration.collection_defs
			    (tenant_id, app_id, name, schema_version, declaration, slot_map, pending_fields, visibility_modes, soft_delete_days, app_version)
			VALUES ($1, $2, $3, $4, $5, $6, '{}', $7, $8, $9)`,
			tenantID, appID, next.Name, next.SchemaVersion, next.MarshalCanonical(), slotJSON, visibilityStrings(next.Visibility), next.SoftDeleteDays, appVersion); err != nil {
			return false, mapError(err)
		}
		if _, err = tx.Exec(ctx, `
			INSERT INTO integration.collection_usage
			    (tenant_id, app_id, collection, max_records, max_bytes, declared_max_records, declared_max_bytes)
			VALUES ($1, $2, $3, $4, $5, $4, $5)`, tenantID, appID, next.Name, next.MaxRecords, next.MaxBytes); err != nil {
			return false, mapError(err)
		}
		res.Created = append(res.Created, next.Name)
		return false, nil
	}
	if err != nil {
		return false, mapError(err)
	}

	if storedVersion > next.SchemaVersion {
		// 降级：库里已有更高 schema_version 的定义（和可能的数据）。保留既有定义，集合转只读。
		reason := fmt.Sprintf("app declares schema_version %d but the stored schema_version is %d (downgrade)", next.SchemaVersion, storedVersion)
		if _, err = tx.Exec(ctx, `
			UPDATE integration.collection_defs
			   SET read_only = true, read_only_reason = $4, retired = false, app_version = $5, updated_at = now()
			 WHERE tenant_id = $1 AND app_id = $2 AND name = $3`, tenantID, appID, next.Name, reason, appVersion); err != nil {
			return false, mapError(err)
		}
		res.ReadOnly = append(res.ReadOnly, next.Name)
		res.Warnings = append(res.Warnings, fmt.Sprintf("collection %s is read-only: %s", next.Name, reason))
		return false, nil
	}

	prev, perr := dc.ParseCanonical(declaration)
	if perr != nil {
		return false, dc.NewError(dc.CodeUnavailable, "the stored declaration of collection %s is unreadable", next.Name)
	}
	if err = dc.CheckEvolution(prev, next); err != nil {
		return false, err
	}
	prevSlots := dc.SlotMap{}
	if err = json.Unmarshal(slotMapRaw, &prevSlots); err != nil {
		return false, dc.NewError(dc.CodeUnavailable, "the stored slot map of collection %s is unreadable", next.Name)
	}
	slots, added, err := dc.AllocateSlots(next, prevSlots)
	if err != nil {
		return false, err
	}
	// 之前未完成回填的字段若槽位未变继续保持 pending；新分配的字段（存量记录需回填）加入 pending。
	pendingSet := map[string]bool{}
	for _, f := range pending {
		if slots[f] != "" && slots[f] == prevSlots[f] {
			pendingSet[f] = true
		}
	}
	for _, f := range added {
		pendingSet[f] = true
	}
	if len(pendingSet) > 0 {
		var hasRows bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.collection_records WHERE tenant_id = $1 AND app_id = $2 AND collection = $3)`,
			tenantID, appID, next.Name).Scan(&hasRows); err != nil {
			return false, mapError(err)
		}
		if !hasRows {
			pendingSet = map[string]bool{}
		}
	}
	newPending := make([]string, 0, len(pendingSet))
	for f := range pendingSet {
		newPending = append(newPending, f)
	}
	sort.Strings(newPending)
	slotJSON, _ := json.Marshal(slots)
	if _, err = tx.Exec(ctx, `
		UPDATE integration.collection_defs
		   SET schema_version = $4, declaration = $5, slot_map = $6, pending_fields = $7, visibility_modes = $8,
		       soft_delete_days = $9, read_only = false, read_only_reason = '', retired = false, app_version = $10, updated_at = now()
		 WHERE tenant_id = $1 AND app_id = $2 AND name = $3`,
		tenantID, appID, next.Name, next.SchemaVersion, next.MarshalCanonical(), slotJSON, newPending,
		visibilityStrings(next.Visibility), next.SoftDeleteDays, appVersion); err != nil {
		return false, mapError(err)
	}
	if _, err = tx.Exec(ctx, `
		UPDATE integration.collection_usage
		   SET declared_max_records = $4, declared_max_bytes = $5,
		       max_records = CASE WHEN quota_overridden THEN max_records ELSE $4 END,
		       max_bytes = CASE WHEN quota_overridden THEN max_bytes ELSE $5 END,
		       updated_at = now()
		 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3`, tenantID, appID, next.Name, next.MaxRecords, next.MaxBytes); err != nil {
		return false, mapError(err)
	}
	res.Updated = append(res.Updated, next.Name)
	return len(newPending) > 0, nil
}

func visibilityStrings(v []dc.Visibility) []string {
	out := make([]string, len(v))
	for i, x := range v {
		out[i] = string(x)
	}
	return out
}

// Backfill 为 pending 字段回填存量记录的槽位列并清除 pending 标记。可重复调用（崩溃后续跑）。
func (s *Service) Backfill(ctx context.Context, tenantID int64, appID, name string) error {
	var last string
	for {
		done, next, err := s.backfillBatch(ctx, tenantID, appID, name, last)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		last = next
	}
}

func (s *Service) backfillBatch(ctx context.Context, tenantID int64, appID, name, after string) (done bool, last string, err error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return false, "", err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, tenantID, appID, name)
	if err != nil {
		return false, "", err
	}
	if len(def.Pending) == 0 {
		return true, "", nil
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, data FROM integration.collection_records
		 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND ($4 = '' OR id > $4::uuid)
		 ORDER BY id LIMIT $5 FOR UPDATE`, tenantID, appID, name, after, backfillBatch)
	if err != nil {
		return false, "", mapError(err)
	}
	type item struct {
		id   string
		data json.RawMessage
	}
	var batch []item
	for rows.Next() {
		var it item
		if err = rows.Scan(&it.id, &it.data); err != nil {
			rows.Close()
			return false, "", mapError(err)
		}
		batch = append(batch, it)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, "", mapError(err)
	}
	if len(batch) == 0 {
		if _, err = tx.Exec(ctx, `
			UPDATE integration.collection_defs SET pending_fields = '{}', updated_at = now()
			 WHERE tenant_id = $1 AND app_id = $2 AND name = $3`, tenantID, appID, name); err != nil {
			return false, "", mapError(err)
		}
		return true, "", tx.Commit(ctx)
	}
	columns := make([]string, 0, len(def.Slots))
	for _, col := range def.Slots {
		columns = append(columns, col)
	}
	sort.Strings(columns)
	batchReq := &pgx.Batch{}
	for _, it := range batch {
		vals := safeSlots(def, it.data)
		sql, args := buildSlotUpdate(columns, vals, tenantID, appID, name, it.id)
		batchReq.Queue(sql, args...)
	}
	br := tx.SendBatch(ctx, batchReq)
	for range batch {
		if _, err = br.Exec(); err != nil {
			_ = br.Close()
			return false, "", mapError(err)
		}
	}
	if err = br.Close(); err != nil {
		return false, "", mapError(err)
	}
	last = batch[len(batch)-1].id
	if err = tx.Commit(ctx); err != nil {
		return false, "", mapError(err)
	}
	return false, last, nil
}

// safeSlots 从存量数据提取槽位值；个别记录无法解析时对应槽位置空，而不是让整个回填失败。
func safeSlots(def *Definition, data json.RawMessage) dc.SlotValues {
	obj, err := def.Collection.Schema.ValidateRecordLenient(data)
	if err != nil {
		return dc.SlotValues{}
	}
	out := make(dc.SlotValues, len(def.Slots))
	for field, col := range def.Slots {
		single := dc.SlotMap{field: col}
		vals, err := dc.ExtractSlots(def.Collection, single, obj)
		if err != nil {
			out[col] = nil
			continue
		}
		out[col] = vals[col]
	}
	return out
}

var slotCast = map[dc.SlotType]string{
	dc.SlotText: "text", dc.SlotNumeric: "numeric", dc.SlotTimestamp: "timestamptz", dc.SlotBoolean: "boolean",
}

// buildSlotUpdate 生成「只改槽位列」的 UPDATE（列名来自受校验的槽位映射，不拼接用户输入）。
func buildSlotUpdate(columns []string, vals dc.SlotValues, tenantID int64, appID, name, id string) (string, []any) {
	args := make([]any, 0, 4+len(columns))
	args = append(args, tenantID, appID, name, id)
	sets := make([]string, 0, len(columns))
	for _, col := range columns {
		st, _ := dc.SlotTypeOf(col)
		args = append(args, vals[col])
		sets = append(sets, fmt.Sprintf("%s = $%d::%s", col, len(args), slotCast[st]))
	}
	sql := "UPDATE integration.collection_records SET " + strings.Join(sets, ", ") +
		" WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND id = $4::uuid"
	return sql, args
}

// ResumePending 对所有仍有 pending 字段的集合续跑回填（进程在回填中途退出后调用，如网关启动时）。
func (s *Service) ResumePending(ctx context.Context) error {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT tenant_id, app_id, name FROM integration.collection_defs WHERE cardinality(pending_fields) > 0`)
	if err != nil {
		rollback(ctx, tx)
		return mapError(err)
	}
	type key struct {
		tenant    int64
		app, name string
	}
	var todo []key
	for rows.Next() {
		var k key
		if err = rows.Scan(&k.tenant, &k.app, &k.name); err != nil {
			rows.Close()
			rollback(ctx, tx)
			return mapError(err)
		}
		todo = append(todo, k)
	}
	rows.Close()
	rollback(ctx, tx)
	for _, k := range todo {
		if err = s.Backfill(ctx, k.tenant, k.app, k.name); err != nil {
			return err
		}
	}
	return nil
}

// Usage 是集合的配额与用量。
type Usage struct {
	RecordCount    int64 `json:"record_count"`
	ByteCount      int64 `json:"byte_count"`
	MaxRecords     int64 `json:"max_records"`
	MaxBytes       int64 `json:"max_bytes"`
	QuotaOverriden bool  `json:"quota_overridden"`
}

// CollectionInfo 是 describe 返回的集合摘要（不含任何记录内容）。
type CollectionInfo struct {
	Name           string          `json:"name"`
	SchemaVersion  int             `json:"schema_version"`
	Schema         json.RawMessage `json:"schema"`
	IndexedFields  []string        `json:"indexed_fields"`
	Indexes        []dc.IndexDecl  `json:"indexes"`
	Visibility     []dc.Visibility `json:"visibility"`
	SoftDeleteDays int             `json:"soft_delete_days"`
	Searchable     []string        `json:"searchable,omitempty"`
	PendingFields  []string        `json:"pending_fields,omitempty"`
	ReadOnly       bool            `json:"read_only"`
	ReadOnlyReason string          `json:"read_only_reason,omitempty"`
	Retired        bool            `json:"retired"`
	Usage          Usage           `json:"usage"`
}

// Describe 列出调用方可见应用的集合声明与用量（受 RLS 约束）。
func (s *Service) Describe(ctx context.Context, c Caller) ([]CollectionInfo, error) {
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	rows, err := tx.Query(ctx, `
		SELECT d.name FROM integration.collection_defs d
		 WHERE d.tenant_id = $1 AND d.app_id = $2 ORDER BY d.name`, c.TenantID, c.AppID)
	if err != nil {
		return nil, mapError(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return nil, mapError(err)
		}
		names = append(names, n)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	out := make([]CollectionInfo, 0, len(names))
	for _, n := range names {
		def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, n)
		if err != nil {
			return nil, err
		}
		info := CollectionInfo{
			Name: n, SchemaVersion: def.SchemaVersion, Schema: def.Collection.Schema.Canonical(),
			IndexedFields: def.Collection.IndexedFields, Indexes: def.Collection.Indexes,
			Visibility: def.Collection.Visibility, SoftDeleteDays: def.Collection.SoftDeleteDays,
			Searchable: def.Collection.Searchable, PendingFields: def.Pending,
			ReadOnly: def.ReadOnly, ReadOnlyReason: def.ReadOnlyReason, Retired: def.Retired,
		}
		if err = tx.QueryRow(ctx, `
			SELECT record_count, byte_count, max_records, max_bytes, quota_overridden FROM integration.collection_usage
			 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3`, c.TenantID, c.AppID, n).
			Scan(&info.Usage.RecordCount, &info.Usage.ByteCount, &info.Usage.MaxRecords, &info.Usage.MaxBytes, &info.Usage.QuotaOverriden); err != nil {
			return nil, mapError(err)
		}
		out = append(out, info)
	}
	return out, nil
}

// SetQuotaOverride 由管理员调整某集合的生效配额（高于或低于声明值均可，不受声明上限约束）；
// maxRecords / maxBytes 为 0 表示恢复声明值。已有数据超出新配额时不会被删除，只是后续写入被拒绝。
func (s *Service) SetQuotaOverride(ctx context.Context, tenantID int64, appID, collection string, maxRecords, maxBytes int64) error {
	if maxRecords < 0 || maxBytes < 0 {
		return dc.NewError(dc.CodeInvalidRequest, "quota values must not be negative")
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)
	tag, err := tx.Exec(ctx, `
		UPDATE integration.collection_usage SET
		    max_records = CASE WHEN $4 > 0 THEN $4 ELSE declared_max_records END,
		    max_bytes = CASE WHEN $5 > 0 THEN $5 ELSE declared_max_bytes END,
		    quota_overridden = ($4 > 0 OR $5 > 0),
		    updated_at = now()
		 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3`, tenantID, appID, collection, maxRecords, maxBytes)
	if err != nil {
		return mapError(err)
	}
	if tag.RowsAffected() == 0 {
		return dc.NewError(dc.CodeCollectionNotFound, "collection %q is not declared", collection)
	}
	return mapError(tx.Commit(ctx))
}
