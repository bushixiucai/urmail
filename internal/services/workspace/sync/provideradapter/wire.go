package provideradapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 线上限制（设计 §11.3「宿主 / 引擎侧限制」；任一违反整批拒收，不部分应用）。
const (
	maxResponseBytes = plugingo.SourceSyncMaxResponseBytes
	maxItemBytes     = plugingo.SourceSyncMaxItemBytes
	maxKeyBytes      = plugingo.SourceSyncMaxKeyBytes
	maxETagBytes     = plugingo.SourceSyncMaxETagBytes
	maxCursorBytes   = plugingo.SourceSyncMaxCursorBytes
	maxResponseItems = plugingo.SourceSyncMaxChangesLimit
	maxFetchKeys     = plugingo.SourceSyncMaxFetchKeys
	maxSelfAddresses = plugingo.SourceSyncMaxSelfAddresses
	maxAccountHint   = 128
	maxAddressBytes  = 320
	maxScheduleRes   = 100 // 每次写响应里的投递结果条数（参会人上限的 5 倍，防放大）
)

// 校验失败的原因（只用于 Cause，不含内容、键、地址）。
var (
	errTooManyItems   = errors.New("provideradapter: response has too many entries")
	errTooLargeItem   = errors.New("provideradapter: item exceeds the size limit")
	errTooLargeBody   = errors.New("provideradapter: response exceeds the size limit")
	errBadKey         = errors.New("provideradapter: invalid item key")
	errDuplicateKey   = errors.New("provideradapter: duplicate item key")
	errUnexpectedKey  = errors.New("provideradapter: response references a key that was not requested")
	errBadETag        = errors.New("provideradapter: invalid etag")
	errBadCursor      = errors.New("provideradapter: invalid cursor")
	errBadMode        = errors.New("provideradapter: invalid changes mode")
	errBadContent     = errors.New("provideradapter: invalid item content")
	errBadTimestamp   = errors.New("provideradapter: invalid modified_at")
	errBadStatus      = errors.New("provideradapter: invalid status")
	errBadBody        = errors.New("provideradapter: malformed response body")
	errStalledCursor  = errors.New("provideradapter: has_more without a usable next_cursor")
	errFullRemoved    = errors.New("provideradapter: full listing carries removed keys")
	errKeyMoved       = errors.New("provideradapter: provider changed the key of an existing item")
	errBadDescribe    = errors.New("provideradapter: invalid describe result")
	errConfirmMissing = errors.New("provideradapter: scheduling write without a confirmation id")
	errNoScheduling   = errors.New("provideradapter: scheduling intent on a non-calendar source")
)

func adapterErr(code synctypes.ErrorCode, cause error) *synctypes.AdapterError {
	return &synctypes.AdapterError{Code: code, Cause: cause}
}

// 形状违规（不可信的畸形数据）→ INCOMPLETE：与 TF 夹具「校验模式」一致，整批拒收且不得据此推导任何删除。
func incomplete(cause error) *synctypes.AdapterError {
	return adapterErr(synctypes.ErrIncomplete, cause)
}

// 体积 / 条数违规 → TOO_LARGE。
func tooLarge(cause error) *synctypes.AdapterError { return adapterErr(synctypes.ErrTooLarge, cause) }

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validKey(key string) bool {
	return key != "" && len(key) <= maxKeyBytes && utf8.ValidString(key) && !hasControl(key)
}

func validETag(etag string) bool {
	return len(etag) <= maxETagBytes && utf8.ValidString(etag) && !hasControl(etag)
}

func validCursor(cursor string) bool {
	return len(cursor) <= maxCursorBytes && utf8.ValidString(cursor) && !hasControl(cursor)
}

// decodeData 严格解码响应 data（未知字段忽略以便前向兼容；类型不符 / 尾随数据 / 空 data 一律拒收）。
func decodeData(data json.RawMessage, dst any) *synctypes.AdapterError {
	if len(data) == 0 {
		return incomplete(errBadBody)
	}
	if len(data) > maxResponseBytes {
		return tooLarge(errTooLargeBody)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(dst); err != nil {
		return incomplete(errBadBody)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return incomplete(errBadBody)
	}
	return nil
}

// checkContent 校验一条内容：限长、可入库（无 NUL）。
func checkContent(content string, limit int) *synctypes.AdapterError {
	if len(content) > limit {
		return tooLarge(errTooLargeItem)
	}
	if strings.ContainsRune(content, 0) {
		return incomplete(errBadContent)
	}
	return nil
}

func parseModified(s string) (*time.Time, *synctypes.AdapterError) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, incomplete(errBadTimestamp)
	}
	t = t.UTC()
	return &t, nil
}

// convertItem 把线上条目转成 RemoteItem（含全部逐条校验）。needContent=true 时内容必须存在。
func convertItem(it plugingo.SourceSyncItem, limit int, needContent bool) (synctypes.RemoteItem, *synctypes.AdapterError) {
	if !validKey(it.Key) {
		return synctypes.RemoteItem{}, incomplete(errBadKey)
	}
	if !validETag(it.ETag) {
		return synctypes.RemoteItem{}, incomplete(errBadETag)
	}
	if aerr := checkContent(it.Content, limit); aerr != nil {
		return synctypes.RemoteItem{}, aerr
	}
	if needContent && it.Content == "" {
		return synctypes.RemoteItem{}, incomplete(errBadContent)
	}
	mod, aerr := parseModified(it.ModifiedAt)
	if aerr != nil {
		return synctypes.RemoteItem{}, aerr
	}
	out := synctypes.RemoteItem{Key: it.Key, ETag: it.ETag, ModifiedAt: mod}
	if it.Content != "" {
		out.Content = []byte(it.Content)
	}
	return out, nil
}

// convertChanges 校验并转换 changes 响应。
func convertChanges(r plugingo.SourceSyncChangesResult, limit int) (synctypes.Delta, *synctypes.AdapterError) {
	if r.CursorReset {
		// 游标失效：丢弃随带的一切数据（不可信），让引擎清游标并全量对账；对账期间不得推导删除。
		return synctypes.Delta{Mode: "full", CursorReset: true}, nil
	}
	if r.Mode != "delta" && r.Mode != "full" {
		return synctypes.Delta{}, incomplete(errBadMode)
	}
	if len(r.Items) > maxResponseItems || len(r.Removed) > maxResponseItems {
		return synctypes.Delta{}, tooLarge(errTooManyItems)
	}
	if !validCursor(r.NextCursor) {
		return synctypes.Delta{}, incomplete(errBadCursor)
	}
	if r.HasMore && r.NextCursor == "" {
		return synctypes.Delta{}, incomplete(errStalledCursor)
	}
	if r.Mode == "full" && len(r.Removed) > 0 {
		return synctypes.Delta{}, incomplete(errFullRemoved)
	}
	d := synctypes.Delta{Mode: r.Mode, NextCursor: r.NextCursor, HasMore: r.HasMore}
	// 分页中的全量列表不是完整列表：只有最后一页才可能 full_complete=true（保守取值，宁可不推导删除）。
	d.FullComplete = r.Mode == "full" && r.FullComplete && !r.HasMore
	seen := make(map[string]struct{}, len(r.Items)+len(r.Removed))
	for _, it := range r.Items {
		ri, aerr := convertItem(it, limit, false)
		if aerr != nil {
			return synctypes.Delta{}, aerr
		}
		if _, dup := seen[ri.Key]; dup {
			return synctypes.Delta{}, incomplete(errDuplicateKey)
		}
		seen[ri.Key] = struct{}{}
		d.Items = append(d.Items, ri)
	}
	for _, k := range r.Removed {
		if !validKey(k) {
			return synctypes.Delta{}, incomplete(errBadKey)
		}
		if _, dup := seen[k]; dup {
			return synctypes.Delta{}, incomplete(errDuplicateKey)
		}
		seen[k] = struct{}{}
		d.Removed = append(d.Removed, k)
	}
	return d, nil
}

// convertFetch 校验并转换 fetch 响应：只能返回被请求的键，不得重复、必须带内容。
func convertFetch(r plugingo.SourceSyncFetchResult, asked map[string]struct{}, limit int) ([]synctypes.RemoteItem, *synctypes.AdapterError) {
	if len(r.Items) > maxResponseItems || len(r.Items) > len(asked) {
		return nil, tooLarge(errTooManyItems)
	}
	seen := make(map[string]struct{}, len(r.Items))
	out := make([]synctypes.RemoteItem, 0, len(r.Items))
	for _, it := range r.Items {
		ri, aerr := convertItem(it, limit, true)
		if aerr != nil {
			return nil, aerr
		}
		if _, ok := asked[ri.Key]; !ok {
			return nil, incomplete(errUnexpectedKey)
		}
		if _, dup := seen[ri.Key]; dup {
			return nil, incomplete(errDuplicateKey)
		}
		seen[ri.Key] = struct{}{}
		out = append(out, ri)
	}
	return out, nil
}

// normAddress 与 sched.HashAddress / davfixture.AddressHash 同一规范化：去空白、去 mailto:、转小写。
func normAddress(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		s = s[7:]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// convertDescribe 校验并转换 describe 响应；声明（decl）之外的能力一律不予承认。
func convertDescribe(r plugingo.SourceSyncDescribeResult, b Binding) (synctypes.Capabilities, *synctypes.AdapterError) {
	if r.MaxItemBytes < 0 {
		return synctypes.Capabilities{}, incomplete(errBadDescribe)
	}
	caps := synctypes.Capabilities{CanWrite: r.CanWrite, CursorKind: "provider", MaxItemBytes: min(nonZero(r.MaxItemBytes, maxItemBytes), declItemBytes(b.Decl))}
	caps.MaxBatch = declBatch(b.Decl)
	caps.MaxOpsPerMinute = declOps(b.Decl)
	for _, f := range r.Features {
		if isFeature(f) && slices.Contains(b.Decl.Features, f) && !slices.Contains(caps.Features, f) {
			caps.Features = append(caps.Features, f)
		}
	}
	caps.AccountHint = sanitizeHint(r.AccountHint)
	if b.Kind != synctypes.KindCalendar || r.Scheduling == nil {
		caps.Scheduling.Upstream = "none"
		return caps, nil
	}
	s := r.Scheduling
	switch s.Mode {
	case "server":
		caps.Scheduling.Upstream = "server"
	case "", "none":
		caps.Scheduling.Upstream = "none"
	default:
		return synctypes.Capabilities{}, incomplete(errBadDescribe)
	}
	if len(s.SelfAddresses) > maxSelfAddresses {
		return synctypes.Capabilities{}, tooLarge(errTooManyItems)
	}
	for _, a := range s.SelfAddresses {
		n := normAddress(a)
		if n == "" {
			continue
		}
		if len(n) > maxAddressBytes || hasControl(n) || !utf8.ValidString(n) {
			return synctypes.Capabilities{}, incomplete(errBadDescribe)
		}
		if !slices.Contains(caps.Scheduling.SelfAddresses, n) {
			caps.Scheduling.SelfAddresses = append(caps.Scheduling.SelfAddresses, n)
		}
	}
	caps.Scheduling.ScheduleStatusInContent = s.ScheduleStatusInContent
	// suppress 只有在来源后端自己调度时才有含义；其它情形一律不承认（核心自发通知的路径不接受提供方的「不通知」声明）。
	caps.Scheduling.SuppressNotifications = s.SuppressNotifications && caps.Scheduling.Upstream == "server"
	return caps, nil
}

func isFeature(f string) bool {
	switch f {
	case plugingo.SourceSyncFeatureChanges, plugingo.SourceSyncFeatureETag, plugingo.SourceSyncFeatureDelete, plugingo.SourceSyncFeatureMultiget:
		return true
	}
	return false
}

func nonZero(v, def int) int {
	if v <= 0 {
		return def
	}
	return min(v, def)
}

func declItemBytes(d plugingo.SourceSyncDecl) int { return nonZero(d.ItemMaxBytes, maxItemBytes) }
func declBatch(d plugingo.SourceSyncDecl) int {
	return nonZero(d.MaxBatch, plugingo.SourceSyncMaxBatch)
}

// 核心对每条链路另有 120 次/分的上限（设计 §9.6）；声明更低则取声明。
const defaultOpsPerMinute = 120

func declOps(d plugingo.SourceSyncDecl) int { return nonZero(d.MaxOpsPerMinute, defaultOpsPerMinute) }

func sanitizeHint(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			continue
		}
		if n++; n > maxAccountHint {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// scheduleStatus 把线上投递结果折算成 iTIP SCHEDULE-STATUS 码（gate 只认 1.x / 2.x 为成功、其它为失败，
// 空 = 未知）。delivered → "1.2"（已投递），failed → "5.1"（无法投递）；unknown 不产生条目（无证据）。
func scheduleStatus(s string) (string, bool) {
	switch s {
	case "delivered":
		return "1.2", true
	case "failed":
		return "5.1", true
	case "unknown":
		return "", true
	}
	return "", false
}
