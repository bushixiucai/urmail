package collections

import (
	"context"
	"encoding/json"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// 到期扫描（声明式提醒，EX-27）。
//
// 提醒要回答的问题是「哪些记录的某个日期字段落在时间窗内」。这是一个由核心定时发起、与具体成员无关的
// 服务端流程，所以走平台事务（BYPASSRLS），并且只返回定位与可见性元数据（记录 ID、所有者、可见性、范围、
// 日期值），**不返回记录内容**。真正向某个成员发出通知之前，调用方必须再用该成员的身份读取一次记录
// （成员事务，RLS 生效），可见性由数据库而不是本函数判定。

// DueRecord 是一条命中到期窗口的记录的定位信息。
type DueRecord struct {
	ID             string
	OwnerMailboxID int64
	Visibility     dc.Visibility
	Scope          *Scope
	// Due 是日期字段的原始取值（date 为 YYYY-MM-DD，date-time 为 RFC 3339）。
	Due string
}

// ListAppTenants 返回在应用名下存在集合定义的租户（用于遍历扫描）。
func (s *Service) ListAppTenants(ctx context.Context, appID string) ([]int64, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	rows, err := tx.Query(ctx, `SELECT DISTINCT tenant_id FROM integration.collection_defs WHERE app_id = $1 AND NOT retired ORDER BY tenant_id`, appID)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, mapError(err)
		}
		out = append(out, id)
	}
	return out, mapError(rows.Err())
}

// ScanDue 返回 dateField 落在 [from, to) 内的未删除记录，按日期升序，最多 limit 条。
// from / to 必须与字段格式一致（date 字段用 YYYY-MM-DD，date-time 字段用 RFC 3339）；
// dateField 必须是集合 indexes[] 里声明的字段（查询规划器强制）。truncated 为 true 表示还有更多记录。
func (s *Service) ScanDue(ctx context.Context, tenantID int64, appID, collection, dateField, from, to string, limit int) ([]DueRecord, bool, error) {
	out, next, err := s.ScanDuePage(ctx, tenantID, appID, collection, dateField, from, to, "", limit)
	return out, next != "", err
}

// ScanDuePage 与 ScanDue 相同，但可从上一页返回的游标继续：窗口内超过一页的记录靠它翻完，
// 而不是每次都只看到最早的 limit 条（否则排在后面的记录会被前面的永久饿死）。
// 返回的 next 非空表示窗口内还有更多记录；游标绑定 from / to / dateField，换了窗口就失效。
func (s *Service) ScanDuePage(ctx context.Context, tenantID int64, appID, collection, dateField, from, to, cursor string, limit int) ([]DueRecord, string, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	rawFrom, _ := json.Marshal(from)
	rawTo, _ := json.Marshal(to)
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, "", err
	}
	defer rollback(ctx, tx)
	if _, err = tx.Exec(ctx, `SET LOCAL statement_timeout = '8000'`); err != nil {
		return nil, "", mapError(err)
	}
	var out []DueRecord
	for {
		page := min(dc.MaxPageSize, limit-len(out))
		res, qerr := s.queryTx(ctx, tx, tenantID, appID, collection, dc.QuerySpec{
			Filter: []dc.FilterSpec{{Field: dateField, Op: "range", Gte: rawFrom, Lt: rawTo}},
			Sort:   []dc.SortSpec{{Field: dateField, Dir: "asc"}},
			Limit:  page,
			Cursor: cursor,
		})
		if qerr != nil {
			return nil, "", qerr
		}
		for _, r := range res.Records {
			var data map[string]any
			_ = json.Unmarshal(r.Data, &data)
			due, _ := data[dateField].(string)
			if due == "" {
				continue
			}
			out = append(out, DueRecord{ID: r.ID, OwnerMailboxID: r.OwnerMailboxID, Visibility: r.Visibility, Scope: r.Scope, Due: due})
		}
		if res.NextCursor == "" {
			return out, "", nil
		}
		cursor = res.NextCursor
		if len(out) >= limit {
			return out, cursor, nil
		}
	}
}
