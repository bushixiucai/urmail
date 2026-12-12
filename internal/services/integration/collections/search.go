package collections

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

const (
	searchStatementTimeout = "600" // 毫秒：统一搜索整体预算为 800ms
	maxSearchTitleRunes    = 120
	maxSearchTerm          = 256
)

// SearchHit 是统一搜索命中的一条记录：只含定位信息与用于显示的标题。
type SearchHit struct {
	AppID      string    `json:"app_id"`
	Collection string    `json:"collection"`
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// SearchAll 在调用方可见的应用里，对 `searchable` 字段做不区分大小写的子串匹配（EX-12）。
//
//   - 可见性完全由 RLS 决定（owner / app / scoped 与应用启用范围）；allowApp 额外用于检查成员对该应用
//     授予了 collections:read 委托 scope，返回 false 的应用整体跳过。
//   - 搜索词只作为绑定参数进入数据库，不会发送给任何插件进程，也不写日志（本包不记录查询内容）。
//   - searchable 字段没有索引：匹配在调用方可见的记录上顺序扫描，受 600ms 语句超时与 limit 约束，
//     适合中小规模集合；大集合应改用 indexes[] 的 prefix 过滤。
func (s *Service) SearchAll(ctx context.Context, tenantID, mailboxID int64, term string, limit int, allowApp func(ctx context.Context, appID string) bool) ([]SearchHit, error) {
	term = strings.TrimSpace(term)
	if term == "" || len(term) > maxSearchTerm || !utf8.ValidString(term) {
		return nil, dc.NewError(dc.CodeInvalidRequest, "search term is required (at most %d bytes)", maxSearchTerm)
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	tx, err := s.scopedMemberTx(ctx, tenantID, mailboxID, searchStatementTimeout)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	rows, err := tx.Query(ctx, `
		SELECT app_id, name FROM integration.collection_defs
		 WHERE tenant_id = $1 AND NOT retired ORDER BY app_id, name`, tenantID)
	if err != nil {
		return nil, mapError(err)
	}
	type target struct{ app, name string }
	var targets []target
	for rows.Next() {
		var t target
		if err = rows.Scan(&t.app, &t.name); err != nil {
			rows.Close()
			return nil, mapError(err)
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	pattern := "%" + escapeLike(term) + "%"
	hits := []SearchHit{}
	allowed := map[string]bool{}
	for _, t := range targets {
		ok, seen := allowed[t.app]
		if !seen {
			ok = allowApp == nil || allowApp(ctx, t.app)
			allowed[t.app] = ok
		}
		if !ok {
			continue
		}
		def, derr := loadDefinition(ctx, tx, tenantID, t.app, t.name)
		if derr != nil || len(def.Collection.Searchable) == 0 {
			continue
		}
		fields := def.Collection.Searchable
		var conds []string
		args := []any{tenantID, t.app, t.name, pattern, limit - len(hits)}
		for _, f := range fields {
			args = append(args, f)
			conds = append(conds, `data ->> $`+strconv.Itoa(len(args))+`::text ILIKE $4 ESCAPE '\'`)
		}
		titleArgs := make([]string, 0, len(fields))
		for _, f := range fields {
			args = append(args, f)
			titleArgs = append(titleArgs, `data ->> $`+strconv.Itoa(len(args))+`::text`)
		}
		rs, qerr := tx.Query(ctx, `
			SELECT id::text, left(coalesce(`+strings.Join(titleArgs, ", ")+`, ''), 480), updated_at
			  FROM integration.collection_records
			 WHERE tenant_id = $1 AND app_id = $2 AND collection = $3 AND deleted_at IS NULL AND (`+strings.Join(conds, " OR ")+`)
			 ORDER BY updated_at DESC, id LIMIT $5`, args...)
		if qerr != nil {
			return nil, mapError(qerr)
		}
		for rs.Next() {
			h := SearchHit{AppID: t.app, Collection: t.name}
			if err = rs.Scan(&h.ID, &h.Title, &h.UpdatedAt); err != nil {
				rs.Close()
				return nil, mapError(err)
			}
			h.Title = truncateRunes(h.Title, maxSearchTitleRunes)
			hits = append(hits, h)
		}
		rs.Close()
		if err = rs.Err(); err != nil {
			return nil, mapError(err)
		}
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
