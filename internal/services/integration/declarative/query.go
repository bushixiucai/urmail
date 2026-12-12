package declarative

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/domain/dsl"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
)

// QueryRequest 是数据查询请求。客户端只能点名「哪个视图的哪个数据源」，并提供该视图已声明的 state 键的取值；
// 集合名、过滤、排序、聚合都来自已批准的 DSL 文档。请求体按严格模式解码：出现 collection / filter 等
// 任何未知字段都会被拒绝，而不是被静默忽略。
type QueryRequest struct {
	View   string         `json:"view"`
	Source string         `json:"source"`
	State  map[string]any `json:"state,omitempty"`
	// Ctx 是挂载插槽的上下文（如 contacts.card 的 email、邮件插槽的 folder / uid），对应表达式根 `ctx`。
	// 它与 state 同等不可信：只能作为过滤值使用，且只接受插槽上下文白名单内的标量键（见 sanitizeCtx）。
	Ctx    map[string]any `json:"ctx,omitempty"`
	Cursor string         `json:"cursor,omitempty"`
	Limit  int            `json:"limit,omitempty"`
}

// QueryResponse 对应 DSL 的 data.<source>.items / .value / .count。
type QueryResponse struct {
	Items      []map[string]any `json:"items"`
	Count      int              `json:"count"`
	Value      any              `json:"value,omitempty"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Truncated  bool             `json:"truncated,omitempty"`
}

const (
	defaultSourceLimit = 50
	maxSourceLimit     = dc.MaxPageSize
)

// Query 执行视图数据源。
func (r *Runtime) Query(ctx context.Context, tenantID, mailboxID int64, appID string, req QueryRequest) (*QueryResponse, error) {
	rec, err := r.authorize(ctx, tenantID, mailboxID, appID, "collections:read")
	if err != nil {
		return nil, err
	}
	if err = r.checkRate(mailboxID, appID, false); err != nil {
		return nil, err
	}
	view, ok := rec.Manifest.FindView(req.View)
	if !ok {
		return nil, newErr(http.StatusNotFound, CodeUnknownView)
	}
	doc, derr := parseDoc(view.DSL)
	if derr != nil {
		return nil, newErr(http.StatusInternalServerError, CodeInternal)
	}
	src, ok := doc.source(req.Source)
	if !ok {
		return nil, newErr(http.StatusNotFound, CodeUnknownSource)
	}
	kind, _ := src["kind"].(string)
	switch kind {
	case "static":
		return staticResult(src), nil
	case "collection":
	default:
		// provider / workspace 数据源在声明式应用中被清单校验拒绝；运行时同样拒绝（防御纵深）。
		return nil, newErr(http.StatusBadRequest, CodeUnsupportedAction)
	}

	state, serr := doc.mergeState(req.State)
	if serr != nil {
		return nil, serr
	}
	slotCtx, cerr := sanitizeCtx(appID, req.Ctx)
	if cerr != nil {
		return nil, cerr
	}
	addr, _ := r.memberAddress(ctx, tenantID, mailboxID)
	scope := map[string]any{
		"state": state,
		"user":  map[string]any{"mailbox": addr},
		"ctx":   slotCtx,
	}
	now := r.now()
	collection, _ := src["collection"].(string)
	caller := collectionsvc.Caller{TenantID: tenantID, AppID: appID, MailboxID: mailboxID}

	filters, ferr := buildFilters(src["filter"], scope, now)
	if ferr != nil {
		return nil, ferr
	}
	limit := defaultSourceLimit
	if v, ok := src["limit"].(float64); ok && v >= 1 {
		limit = min(int(v), maxSourceLimit)
	}
	if req.Limit < 0 {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	if req.Limit > 0 && req.Limit < limit { // 客户端只能调小页大小
		limit = req.Limit
	}

	if agg, ok := src["aggregate"].(map[string]any); ok {
		spec, aerr := buildAggregate(agg, filters)
		if aerr != nil {
			return nil, aerr
		}
		res, qerr := r.Collections.Aggregate(ctx, caller, collection, spec)
		if qerr != nil {
			return nil, fromCollections(qerr)
		}
		out := &QueryResponse{Items: make([]map[string]any, 0, len(res.Groups)), Truncated: res.Truncated}
		out.Items = append(out.Items, res.Groups...)
		out.Count = len(out.Items)
		if len(out.Items) > 0 {
			out.Value = out.Items[0]
		}
		return out, nil
	}

	spec := dc.QuerySpec{Filter: filters, Limit: limit, Cursor: req.Cursor}
	if sorts, ok := src["sort"].([]any); ok {
		for _, s := range sorts {
			sm, _ := s.(map[string]any)
			field, _ := sm["field"].(string)
			dir, _ := sm["dir"].(string)
			spec.Sort = append(spec.Sort, dc.SortSpec{Field: field, Dir: dir})
		}
	}
	res, qerr := r.Collections.Query(ctx, caller, collection, spec)
	if qerr != nil {
		return nil, fromCollections(qerr)
	}
	out := &QueryResponse{Items: make([]map[string]any, 0, len(res.Records)), NextCursor: res.NextCursor}
	for _, rc := range res.Records {
		out.Items = append(out.Items, rowOf(rc))
	}
	out.Count = len(out.Items)
	return out, nil
}

// rowOf 把记录展开为 DSL 的 row：数据字段 + id / 系统字段（系统字段以下划线开头，不会与 schema 字段冲突）。
func rowOf(rc collectionsvc.Record) map[string]any {
	row := map[string]any{}
	if len(rc.Data) > 0 {
		_ = json.Unmarshal(rc.Data, &row)
	}
	row["id"] = rc.ID
	row["_version"] = rc.Version
	row["_visibility"] = string(rc.Visibility)
	row["_owner"] = rc.OwnerMailboxID
	row["_created_at"] = rc.CreatedAt.UTC().Format(time.RFC3339)
	row["_updated_at"] = rc.UpdatedAt.UTC().Format(time.RFC3339)
	return row
}

func staticResult(src map[string]any) *QueryResponse {
	out := &QueryResponse{Items: []map[string]any{}}
	if items, ok := src["items"].([]any); ok {
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				out.Items = append(out.Items, m)
			}
		}
	}
	out.Count = len(out.Items)
	out.Value = src["value"]
	return out
}

// buildFilters 把 DSL 数据源的 filter 数组转换为集合查询的过滤条件：
// 值是字面量或 {"$expr": …}，表达式在 state / user / ctx 作用域里求值（数据源声明里不允许 row / data / input）。
func buildFilters(raw any, scope map[string]any, now time.Time) ([]dc.FilterSpec, error) {
	list, _ := raw.([]any)
	out := make([]dc.FilterSpec, 0, len(list))
	for _, f := range list {
		fm, ok := f.(map[string]any)
		if !ok {
			return nil, newErr(http.StatusInternalServerError, CodeInternal)
		}
		spec := dc.FilterSpec{}
		spec.Field, _ = fm["field"].(string)
		spec.Op, _ = fm["op"].(string)
		var err error
		if v, has := fm["value"]; has {
			if spec.Value, err = dynJSON(v, scope, now); err != nil {
				return nil, err
			}
		}
		if vs, has := fm["values"].([]any); has {
			for _, v := range vs {
				raw, derr := dynJSON(v, scope, now)
				if derr != nil {
					return nil, derr
				}
				spec.Values = append(spec.Values, raw)
			}
		}
		for key, dst := range map[string]*json.RawMessage{"gt": &spec.Gt, "gte": &spec.Gte, "lt": &spec.Lt, "lte": &spec.Lte} {
			if v, has := fm[key]; has {
				if *dst, err = dynJSON(v, scope, now); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, spec)
	}
	return out, nil
}

func buildAggregate(agg map[string]any, filters []dc.FilterSpec) (dc.AggregateSpec, error) {
	spec := dc.AggregateSpec{Filter: filters}
	if gs, ok := agg["group_by"].([]any); ok {
		for _, g := range gs {
			if s, ok := g.(string); ok {
				spec.GroupBy = append(spec.GroupBy, s)
			}
		}
	}
	items, _ := agg["aggregates"].([]any)
	for _, it := range items {
		im, ok := it.(map[string]any)
		if !ok {
			return spec, newErr(http.StatusInternalServerError, CodeInternal)
		}
		item := dc.AggregateItem{}
		item.Fn, _ = im["fn"].(string)
		item.Field, _ = im["field"].(string)
		item.As, _ = im["as"].(string)
		spec.Aggregates = append(spec.Aggregates, item)
	}
	return spec, nil
}

// dynJSON 求值一个 Dyn（字面量或 {"$expr": …}）并编码为 JSON。表达式错误一律视为请求无效（状态值不合法）。
func dynJSON(v any, scope map[string]any, now time.Time) (json.RawMessage, error) {
	val, err := evalDyn(v, scope, now)
	if err != nil {
		return nil, err
	}
	raw, merr := json.Marshal(val)
	if merr != nil {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	return raw, nil
}

func evalDyn(v any, scope map[string]any, now time.Time) (any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	expr, has := m["$expr"].(string)
	if !has || len(m) != 1 {
		return nil, newErr(http.StatusInternalServerError, CodeInternal)
	}
	val, err := dsl.EvalExprAt(expr, scope, now)
	if err != nil {
		return nil, newErr(http.StatusBadRequest, CodeInvalidParams)
	}
	return val, nil
}

// memberAddress 读取成员邮箱地址（失败时返回空串，不阻断查询：它只用于 user.mailbox 表达式）。
func (r *Runtime) memberAddress(ctx context.Context, tenantID, mailboxID int64) (string, bool) {
	if r.Directory == nil {
		return "", false
	}
	addr, ok, err := r.Directory.MailboxAddress(ctx, tenantID, mailboxID)
	if err != nil || !ok {
		return "", false
	}
	return strings.TrimSpace(addr), true
}
