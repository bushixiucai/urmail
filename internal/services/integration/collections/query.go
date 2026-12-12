package collections

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// sqlBuilder 累积参数并生成带类型转换的占位符；所有列名来自受校验的字段解析结果（槽位映射 / 系统字段），
// 用户输入只会作为绑定参数出现，绝不拼进 SQL 文本。
type sqlBuilder struct {
	args []any
}

func (b *sqlBuilder) add(v any, cast string) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d::%s", len(b.args), cast)
}

func castFor(ref dc.FieldRef) string {
	if ref.System && ref.Name == dc.FieldOwner {
		return "bigint"
	}
	return slotCast[ref.Type]
}

// escapeLike 转义 LIKE 通配符。
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (b *sqlBuilder) cond(c dc.Cond) string {
	col := c.Ref.Column
	cast := castFor(c.Ref)
	switch c.Op {
	case dc.OpEq:
		return fmt.Sprintf("%s = %s", col, b.add(c.Args[0], cast))
	case dc.OpIn:
		switch c.Ref.Type {
		case dc.SlotNumeric:
			if c.Ref.System { // _owner：整数
				return fmt.Sprintf("%s = ANY(%s)", col, b.add(c.Args, "bigint[]"))
			}
			strs := make([]string, len(c.Args))
			for i, a := range c.Args {
				strs[i] = fmt.Sprint(a)
			}
			return fmt.Sprintf("%s = ANY(%s::numeric[])", col, b.add(strs, "text[]"))
		case dc.SlotTimestamp:
			times := make([]time.Time, len(c.Args))
			for i, a := range c.Args {
				times[i] = a.(time.Time)
			}
			return fmt.Sprintf("%s = ANY(%s)", col, b.add(times, "timestamptz[]"))
		default:
			strs := make([]string, len(c.Args))
			for i, a := range c.Args {
				strs[i] = a.(string)
			}
			return fmt.Sprintf("%s = ANY(%s)", col, b.add(strs, "text[]"))
		}
	case dc.OpRange:
		parts := make([]string, 0, len(c.Bounds))
		for _, bd := range c.Bounds {
			op := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[bd.Op]
			parts = append(parts, fmt.Sprintf("%s %s %s", col, op, b.add(bd.Val, cast)))
		}
		return strings.Join(parts, " AND ")
	case dc.OpPrefix:
		return fmt.Sprintf(`%s LIKE %s ESCAPE '\'`, col, b.add(escapeLike(c.Args[0].(string))+"%", "text"))
	case dc.OpContains:
		return fmt.Sprintf("strpos(%s, %s) > 0", col, b.add(c.Args[0], "text"))
	}
	return "false"
}

// where 生成过滤谓词：租户 / 应用 / 集合 / 未删除 + 用户过滤。
// 记录可见性不在这里表达——它由 RLS 策略强制（成员事务已降权到 urmail_app）。
func (b *sqlBuilder) where(tenantID int64, appID, collection string, conds []dc.Cond, extra []string) string {
	parts := make([]string, 0, 4+len(conds)+len(extra))
	parts = append(parts,
		"tenant_id = "+b.add(tenantID, "bigint"),
		"app_id = "+b.add(appID, "text"),
		"collection = "+b.add(collection, "text"),
		"deleted_at IS NULL",
	)
	for _, c := range conds {
		parts = append(parts, "("+b.cond(c)+")")
	}
	parts = append(parts, extra...)
	return strings.Join(parts, " AND ")
}

// cursorPredicate 生成 keyset 分页谓词（支持每个排序键各自的方向）：
//
//	(k1 ⊳ v1) OR (k1 = v1 AND k2 ⊳ v2) OR ... OR (k1 = v1 AND ... AND id ⊳ id0)
func (b *sqlBuilder) cursorPredicate(q *dc.Query) (string, error) {
	cur := q.Cursor
	vals := make([]any, len(q.Sort))
	for i, k := range q.Sort {
		v, err := dc.ParseCursorValue(k.Ref, cur.Values[i])
		if err != nil {
			return "", err
		}
		vals[i] = v
	}
	var alts []string
	var eq []string
	for i, k := range q.Sort {
		op := ">"
		if k.Desc {
			op = "<"
		}
		alts = append(alts, "("+strings.Join(append(append([]string{}, eq...), fmt.Sprintf("%s %s %s", k.Ref.Column, op, b.add(vals[i], castFor(k.Ref)))), " AND ")+")")
		eq = append(eq, fmt.Sprintf("%s = %s", k.Ref.Column, b.add(vals[i], castFor(k.Ref))))
	}
	idOp := ">"
	if q.IDDesc {
		idOp = "<"
	}
	alts = append(alts, "("+strings.Join(append(append([]string{}, eq...), fmt.Sprintf("id %s %s", idOp, b.add(cur.ID, "uuid"))), " AND ")+")")
	return "(" + strings.Join(alts, " OR ") + ")", nil
}

// QueryResult 是 query 的结果页。
type QueryResult struct {
	Records []Record `json:"records"`
	// NextCursor 非空表示还有下一页。
	NextCursor string `json:"next_cursor,omitempty"`
}

// Query 按过滤 / 排序 / 游标分页读取记录。只允许 indexes[] 里声明的字段（及系统字段）。
func (s *Service) Query(ctx context.Context, c Caller, collection string, spec dc.QuerySpec) (*QueryResult, error) {
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	return s.queryTx(ctx, tx, c.TenantID, c.AppID, collection, spec)
}

// queryTx 在给定事务内执行查询。成员路径传入降权后的事务（RLS 生效）；
// 平台路径（到期扫描）传入平台事务，调用方负责只在服务端受控流程里使用。
func (s *Service) queryTx(ctx context.Context, tx pgx.Tx, tenantID int64, appID, collection string, spec dc.QuerySpec) (*QueryResult, error) {
	def, err := loadDefinition(ctx, tx, tenantID, appID, collection)
	if err != nil {
		return nil, err
	}
	if err = def.requireReadable(); err != nil {
		return nil, err
	}
	q, err := def.resolver().PlanQuery(spec)
	if err != nil {
		return nil, err
	}
	b := &sqlBuilder{}
	var extra []string
	for _, k := range q.Sort {
		if !k.Ref.System { // 槽位索引是部分索引（槽位非空）：按槽位排序时缺失该字段的记录不参与。
			extra = append(extra, k.Ref.Column+" IS NOT NULL")
		}
	}
	if q.Cursor != nil {
		pred, perr := b.cursorPredicate(q)
		if perr != nil {
			return nil, perr
		}
		extra = append(extra, pred)
	}
	where := b.where(tenantID, appID, collection, q.Conds, extra)
	order := make([]string, 0, len(q.Sort)+1)
	sortSelect := make([]string, 0, len(q.Sort))
	for i, k := range q.Sort {
		dir := "ASC"
		if k.Desc {
			dir = "DESC"
		}
		order = append(order, k.Ref.Column+" "+dir)
		if k.Ref.Type == dc.SlotTimestamp {
			sortSelect = append(sortSelect, fmt.Sprintf("%s AS sk%d", k.Ref.Column, i))
		} else {
			sortSelect = append(sortSelect, fmt.Sprintf("%s::text AS sk%d", k.Ref.Column, i))
		}
	}
	idDir := "ASC"
	if q.IDDesc {
		idDir = "DESC"
	}
	order = append(order, "id "+idDir)
	sql := "SELECT " + recordColumns + ", " + strings.Join(sortSelect, ", ") +
		" FROM integration.collection_records WHERE " + where +
		" ORDER BY " + strings.Join(order, ", ") + " LIMIT " + strconv.Itoa(q.Limit+1)
	rows, err := tx.Query(ctx, sql, b.args...)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	res := &QueryResult{Records: []Record{}}
	var lastKeys []string
	hasNext := false
	for rows.Next() {
		var (
			r         Record
			data      json.RawMessage
			scopeKind *string
			scopeRef  *int64
			size      int
			deleted   *time.Time
		)
		keyTimes := make([]time.Time, len(q.Sort))
		keyStrs := make([]*string, len(q.Sort))
		dest := []any{&r.ID, &r.Collection, &data, &r.Version, &r.Visibility, &scopeKind, &scopeRef, &r.OwnerMailboxID,
			&r.SchemaVersion, &size, &r.CreatedAt, &r.UpdatedAt, &deleted}
		for i, k := range q.Sort {
			if k.Ref.Type == dc.SlotTimestamp {
				dest = append(dest, &keyTimes[i])
			} else {
				dest = append(dest, &keyStrs[i])
			}
		}
		if err = rows.Scan(dest...); err != nil {
			return nil, mapError(err)
		}
		if len(res.Records) == q.Limit { // 多取的一行只用于判断是否有下一页
			hasNext = true
			break
		}
		r.Data = data
		if scopeKind != nil && scopeRef != nil {
			r.Scope = &Scope{Kind: dc.ScopeKind(*scopeKind), Ref: *scopeRef}
		}
		lastKeys = lastKeys[:0]
		for i, k := range q.Sort {
			switch {
			case k.Ref.Type == dc.SlotTimestamp:
				lastKeys = append(lastKeys, dc.FormatCursorValue(k.Ref, keyTimes[i]))
			case keyStrs[i] != nil:
				lastKeys = append(lastKeys, *keyStrs[i])
			default:
				lastKeys = append(lastKeys, "")
			}
		}
		res.Records = append(res.Records, r)
	}
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	if hasNext && len(res.Records) > 0 {
		last := res.Records[len(res.Records)-1]
		res.NextCursor = dc.EncodeCursor(dc.Cursor{Fingerprint: q.Fingerprint, Values: append([]string(nil), lastKeys...), ID: last.ID})
	}
	return res, nil
}

// Count 统计满足过滤条件的记录数。
func (s *Service) Count(ctx context.Context, c Caller, collection string, filter []dc.FilterSpec) (int64, error) {
	tx, err := s.memberTx(ctx, c)
	if err != nil {
		return 0, err
	}
	defer rollback(ctx, tx)
	def, err := loadDefinition(ctx, tx, c.TenantID, c.AppID, collection)
	if err != nil {
		return 0, err
	}
	if err = def.requireReadable(); err != nil {
		return 0, err
	}
	conds, err := def.resolver().PlanFilters(filter)
	if err != nil {
		return 0, err
	}
	b := &sqlBuilder{}
	where := b.where(c.TenantID, c.AppID, collection, conds, nil)
	var n int64
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM integration.collection_records WHERE "+where, b.args...).Scan(&n); err != nil {
		return 0, mapError(err)
	}
	return n, nil
}

// AggregateResult 是 aggregate 的结果。
type AggregateResult struct {
	Groups    []map[string]any `json:"groups"`
	Truncated bool             `json:"truncated,omitempty"`
}

// Aggregate 计算聚合：count / sum / min / max / avg，最多按 2 个被索引字段分组。
func (s *Service) Aggregate(ctx context.Context, c Caller, collection string, spec dc.AggregateSpec) (*AggregateResult, error) {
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
	plan, err := def.resolver().PlanAggregate(spec)
	if err != nil {
		return nil, err
	}
	b := &sqlBuilder{}
	where := b.where(c.TenantID, c.AppID, collection, plan.Conds, nil)
	var selects, groupCols []string
	for i, g := range plan.Groups {
		selects = append(selects, textExpr(g, g.Column)+fmt.Sprintf(" AS g%d", i))
		groupCols = append(groupCols, g.Column)
	}
	for i, it := range plan.Items {
		expr := "count(*)"
		switch {
		case it.Fn == dc.AggCount && it.Ref != nil:
			expr = "count(" + it.Ref.Column + ")"
		case it.Fn != dc.AggCount:
			expr = fmt.Sprintf("%s(%s)", it.Fn, it.Ref.Column)
		}
		if it.Fn == dc.AggCount {
			selects = append(selects, fmt.Sprintf("(%s)::text AS a%d", expr, i))
			continue
		}
		selects = append(selects, textExpr(*it.Ref, expr)+fmt.Sprintf(" AS a%d", i))
	}
	sql := "SELECT " + strings.Join(selects, ", ") + " FROM integration.collection_records WHERE " + where
	if len(groupCols) > 0 {
		sql += " GROUP BY " + strings.Join(groupCols, ", ") + " ORDER BY " + strings.Join(groupCols, ", ")
	}
	sql += " LIMIT " + strconv.Itoa(dc.MaxGroups+1)
	rows, err := tx.Query(ctx, sql, b.args...)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	res := &AggregateResult{Groups: []map[string]any{}}
	for rows.Next() {
		vals := make([]*string, len(plan.Groups)+len(plan.Items))
		dest := make([]any, len(vals))
		for i := range vals {
			dest[i] = &vals[i]
		}
		if err = rows.Scan(dest...); err != nil {
			return nil, mapError(err)
		}
		if len(res.Groups) == dc.MaxGroups {
			res.Truncated = true
			break
		}
		row := map[string]any{}
		for i, g := range plan.Groups {
			row[g.Name] = typedValue(g, vals[i])
		}
		for i, it := range plan.Items {
			v := vals[len(plan.Groups)+i]
			switch it.Fn {
			case dc.AggCount:
				n, _ := strconv.ParseInt(deref(v), 10, 64)
				row[it.As] = n
			case dc.AggAvg, dc.AggSum:
				if v == nil {
					row[it.As] = nil
				} else {
					row[it.As] = json.Number(*v)
				}
			default:
				row[it.As] = typedValue(*it.Ref, v)
			}
		}
		res.Groups = append(res.Groups, row)
	}
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	return res, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// textExpr 把表达式转成文本输出：时间戳输出 ISO-8601（UTC），其余用 ::text。
func textExpr(ref dc.FieldRef, expr string) string {
	if ref.Type == dc.SlotTimestamp {
		return fmt.Sprintf(`to_char((%s) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`, expr)
	}
	return fmt.Sprintf("(%s)::text", expr)
}

func typedValue(ref dc.FieldRef, v *string) any {
	if v == nil {
		return nil
	}
	switch ref.Type {
	case dc.SlotNumeric:
		return json.Number(*v)
	case dc.SlotBoolean:
		return *v == "true" || *v == "t"
	}
	return *v
}
