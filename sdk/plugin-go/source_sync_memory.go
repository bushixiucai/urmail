package plugingo

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MemorySourceSync 是 source.*.sync@1 的**参考实现**：一个按邮箱隔离的内存来源，
// 通过 SourceSyncHandler 暴露，可以直接交给 HandleSourceSync。它同时是一致性套件
// （urmailctl provider conformance）的基准——每一条一致性要求都在这里有一份最小实现：
//
//   - upsert / delete 对 request_id 幂等（重放返回首次结果，不会重复创建、重复删除）；
//   - 条件写：if_match / if_none_match 不满足返回 PRECONDITION_FAILED；
//   - changes 的游标：首次（空游标）全量下发，之后增量；游标不是自己发的（例如进程重启后）
//     返回 cursor_reset=true，让核心丢弃游标重新全量对账；
//   - 全量分页期间 full_complete 只在最后一页为 true（分页中的列表不得被当成完整列表去推导删除）；
//   - 单条 / 键 / 游标 / 单次项数都不超过契约上限，超限在**写入口**就拒绝（TOO_LARGE / REJECTED）。
//
// 它不发送任何通知：schedule_results 恒为空（调度类行为由真实来源后端负责，见 SourceSyncScheduling）。
// 这是演示与测试用的实现，数据只在进程内存里，不是生产存储。并发安全。
type MemorySourceSync struct {
	cfg MemorySourceSyncConfig

	mu    sync.Mutex
	epoch string
	boxes map[int64]*memoryBox
}

// MemorySourceSyncConfig 配置 MemorySourceSync。零值是一个可写、特性齐全、分页 200 的来源。
type MemorySourceSyncConfig struct {
	// ReadOnly 为 true 时 describe 返回 can_write=false，且所有写操作返回 WRITE_FORBIDDEN。
	ReadOnly bool
	// Features 缺省为全部四项（changes / etag / delete / multiget）。
	Features []string
	// MaxItemBytes 缺省 SourceSyncMaxItemBytes（256 KiB）。
	MaxItemBytes int
	// PageSize 是 changes 单页项数上限，缺省 / 超限取 SourceSyncMaxChangesLimit。
	PageSize int
	// InlineContent 为 true 时 changes 直接带 content（否则核心用 fetch 取）。
	InlineContent bool
	// AccountHint 仅展示。
	AccountHint string
	// Scheduling 非空时随 describe 返回（仅日历有意义）。
	Scheduling *SourceSyncScheduling
	// Now 注入时钟（modified_at），缺省 time.Now。
	Now func() time.Time
}

type memoryItem struct {
	etag     string
	content  string
	modified time.Time
}

type memoryChange struct {
	seq int64
	key string
}

type memoryBox struct {
	items map[string]memoryItem
	seq   int64
	log   []memoryChange // seq 升序；只保留最近 memoryLogCap 条
	floor int64          // 低于它的游标已无法增量回答
	next  int64
	idem  map[string][]byte
	order []string
}

const (
	memoryLogCap  = 10000
	memoryIdemCap = 4096
)

// NewMemorySourceSync 创建参考来源。
func NewMemorySourceSync(cfg MemorySourceSyncConfig) *MemorySourceSync {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if len(cfg.Features) == 0 {
		cfg.Features = []string{SourceSyncFeatureChanges, SourceSyncFeatureETag, SourceSyncFeatureDelete, SourceSyncFeatureMultiget}
	}
	if cfg.MaxItemBytes <= 0 || cfg.MaxItemBytes > SourceSyncMaxItemBytes {
		cfg.MaxItemBytes = SourceSyncMaxItemBytes
	}
	if cfg.PageSize <= 0 || cfg.PageSize > SourceSyncMaxChangesLimit {
		cfg.PageSize = SourceSyncMaxChangesLimit
	}
	return &MemorySourceSync{cfg: cfg, epoch: strconv.FormatInt(cfg.Now().UnixNano(), 36), boxes: map[int64]*memoryBox{}}
}

var _ SourceSyncHandler = (*MemorySourceSync)(nil)

func (m *MemorySourceSync) box(mailboxID int64) *memoryBox {
	b := m.boxes[mailboxID]
	if b == nil {
		b = &memoryBox{items: map[string]memoryItem{}, idem: map[string][]byte{}}
		m.boxes[mailboxID] = b
	}
	return b
}

// MemoryETag 返回参考实现使用的强 ETag（内容 SHA-256 前 8 字节）。
func MemoryETag(content string) string {
	sum := sha256.Sum256([]byte(content))
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func validKey(key string) bool {
	if key == "" || len(key) > SourceSyncMaxKeyBytes || !utf8.ValidString(key) {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validContent(content string) bool { return !strings.ContainsRune(content, 0) }

// Seed 直接写入一条（绕过幂等与条件检查，模拟来源侧自己的变化），返回新 ETag。
func (m *MemorySourceSync) Seed(mailboxID int64, key, content string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.put(m.box(mailboxID), key, content)
}

// Remove 直接删除一条（模拟来源侧自己的删除）。
func (m *MemorySourceSync) Remove(mailboxID int64, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	if _, ok := b.items[key]; ok {
		delete(b.items, key)
		m.record(b, key)
	}
}

// Content 返回某条当前内容（测试断言用）。
func (m *MemorySourceSync) Content(mailboxID int64, key string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.box(mailboxID).items[key]
	return it.content, ok
}

// Len 返回某邮箱当前条目数。
func (m *MemorySourceSync) Len(mailboxID int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.box(mailboxID).items)
}

// Snapshot 返回某邮箱的全部条目（按键排序，含内容）。示例提供方用它实现只读镜像契约 source.calendar@1 / source.contacts@1
// 的 snapshot（可写来源的 source_id 同时引用一个只读来源声明）。
func (m *MemorySourceSync) Snapshot(mailboxID int64) []SourceSyncItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	keys := make([]string, 0, len(b.items))
	for k := range b.items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]SourceSyncItem, 0, len(keys))
	for _, k := range keys {
		out = append(out, m.toItem(k, b.items[k], true))
	}
	return out
}

// ResetCursors 让此前发出的所有游标失效（模拟来源侧的游标重置 / 进程重启）。
func (m *MemorySourceSync) ResetCursors() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.epoch = strconv.FormatInt(m.cfg.Now().UnixNano(), 36) + "r"
}

func (m *MemorySourceSync) put(b *memoryBox, key, content string) string {
	etag := MemoryETag(content)
	b.items[key] = memoryItem{etag: etag, content: content, modified: m.cfg.Now().UTC()}
	m.record(b, key)
	return etag
}

func (m *MemorySourceSync) record(b *memoryBox, key string) {
	b.seq++
	b.log = append(b.log, memoryChange{seq: b.seq, key: key})
	if len(b.log) > memoryLogCap {
		drop := len(b.log) - memoryLogCap
		b.floor = b.log[drop-1].seq
		b.log = append([]memoryChange(nil), b.log[drop:]...)
	}
}

// Describe 实现 SourceSyncHandler。
func (m *MemorySourceSync) Describe(int64) (SourceSyncDescribeResult, error) {
	sched := m.cfg.Scheduling
	return SourceSyncDescribeResult{
		CanWrite: !m.cfg.ReadOnly, Features: append([]string(nil), m.cfg.Features...),
		AccountHint: m.cfg.AccountHint, MaxItemBytes: m.cfg.MaxItemBytes, Scheduling: sched,
	}, nil
}

func (m *MemorySourceSync) toItem(key string, it memoryItem, withContent bool) SourceSyncItem {
	out := SourceSyncItem{Key: key, ETag: it.etag, ModifiedAt: it.modified.Format(time.RFC3339)}
	if withContent {
		out.Content = it.content
	}
	return out
}

// Changes 实现 SourceSyncHandler。游标形态：
//
//	""                         首次：全量
//	f1.<epoch>.<seq>.<lastKey>  全量分页中（lastKey 为 base64url，下一页取大于它的键）
//	c1.<epoch>.<seq>           已同步到 seq，之后取增量
func (m *MemorySourceSync) Changes(mailboxID int64, req SourceSyncChangesRequest) (SourceSyncChangesResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	limit := req.Limit
	if limit <= 0 || limit > m.cfg.PageSize {
		limit = m.cfg.PageSize
	}
	if req.Cursor == "" {
		return m.fullPage(b, b.seq, "", limit), nil
	}
	kind, epoch, seq, last, ok := parseMemoryCursor(req.Cursor)
	if !ok || epoch != m.epoch || seq > b.seq {
		return SourceSyncChangesResult{Mode: "full", CursorReset: true}, nil
	}
	if kind == "f1" {
		return m.fullPage(b, seq, last, limit), nil
	}
	if seq < b.floor {
		return SourceSyncChangesResult{Mode: "full", CursorReset: true}, nil
	}
	return m.deltaPage(b, seq, limit), nil
}

func (m *MemorySourceSync) fullPage(b *memoryBox, seq int64, after string, limit int) SourceSyncChangesResult {
	keys := make([]string, 0, len(b.items))
	for k := range b.items {
		if k > after {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	res := SourceSyncChangesResult{Mode: "full"}
	more := len(keys) > limit
	if more {
		keys = keys[:limit]
	}
	for _, k := range keys {
		res.Items = append(res.Items, m.toItem(k, b.items[k], m.cfg.InlineContent))
	}
	if more {
		res.HasMore = true
		res.NextCursor = fmt.Sprintf("f1.%s.%d.%s", m.epoch, seq, base64.RawURLEncoding.EncodeToString([]byte(keys[len(keys)-1])))
		return res
	}
	res.FullComplete = true
	res.NextCursor = fmt.Sprintf("c1.%s.%d", m.epoch, seq)
	return res
}

func (m *MemorySourceSync) deltaPage(b *memoryBox, since int64, limit int) SourceSyncChangesResult {
	latest := map[string]int64{}
	for _, c := range b.log {
		if c.seq > since {
			latest[c.key] = c.seq
		}
	}
	type kv struct {
		key string
		seq int64
	}
	pending := make([]kv, 0, len(latest))
	for k, s := range latest {
		pending = append(pending, kv{k, s})
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].seq < pending[j].seq })
	res := SourceSyncChangesResult{Mode: "delta"}
	cursorSeq := since
	if len(pending) > limit {
		pending, res.HasMore = pending[:limit], true
	}
	for _, p := range pending {
		cursorSeq = p.seq
		if it, ok := b.items[p.key]; ok {
			res.Items = append(res.Items, m.toItem(p.key, it, m.cfg.InlineContent))
		} else {
			res.Removed = append(res.Removed, p.key)
		}
	}
	if !res.HasMore {
		cursorSeq = b.seq
	}
	res.NextCursor = fmt.Sprintf("c1.%s.%d", m.epoch, cursorSeq)
	return res
}

func parseMemoryCursor(cursor string) (kind, epoch string, seq int64, last string, ok bool) {
	parts := strings.SplitN(cursor, ".", 4)
	if len(parts) < 3 || (parts[0] != "c1" && parts[0] != "f1") {
		return "", "", 0, "", false
	}
	n, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || n < 0 {
		return "", "", 0, "", false
	}
	if parts[0] == "f1" {
		if len(parts) != 4 {
			return "", "", 0, "", false
		}
		raw, err := base64.RawURLEncoding.DecodeString(parts[3])
		if err != nil {
			return "", "", 0, "", false
		}
		last = string(raw)
	} else if len(parts) != 3 {
		return "", "", 0, "", false
	}
	return parts[0], parts[1], n, last, true
}

// Fetch 实现 SourceSyncHandler：只返回存在的键（缺失的键不出现在结果里）。
func (m *MemorySourceSync) Fetch(mailboxID int64, req SourceSyncFetchRequest) (SourceSyncFetchResult, error) {
	if len(req.Keys) > SourceSyncMaxFetchKeys {
		return SourceSyncFetchResult{}, &SourceSyncError{Code: SourceSyncErrRejected}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	out := SourceSyncFetchResult{Items: []SourceSyncItem{}}
	seen := map[string]bool{}
	for _, k := range req.Keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		if it, ok := b.items[k]; ok {
			out.Items = append(out.Items, m.toItem(k, it, true))
		}
	}
	return out, nil
}

func (m *MemorySourceSync) remember(b *memoryBox, id string, result any) {
	raw, err := json.Marshal(result)
	if err != nil {
		return
	}
	if _, ok := b.idem[id]; !ok {
		b.order = append(b.order, id)
		if len(b.order) > memoryIdemCap {
			delete(b.idem, b.order[0])
			b.order = b.order[1:]
		}
	}
	b.idem[id] = raw
}

// Upsert 实现 SourceSyncHandler。
func (m *MemorySourceSync) Upsert(mailboxID int64, req SourceSyncUpsertRequest) (SourceSyncUpsertResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	idemID := "upsert|" + req.RequestID
	if raw, ok := b.idem[idemID]; ok {
		var prior SourceSyncUpsertResult
		if json.Unmarshal(raw, &prior) == nil {
			return prior, nil
		}
	}
	if m.cfg.ReadOnly {
		return SourceSyncUpsertResult{}, &SourceSyncError{Code: SourceSyncErrWriteForbidden}
	}
	if req.Content == "" || !validContent(req.Content) || (req.Key != "" && !validKey(req.Key)) {
		return SourceSyncUpsertResult{}, &SourceSyncError{Code: SourceSyncErrRejected}
	}
	if len(req.Content) > m.cfg.MaxItemBytes {
		return SourceSyncUpsertResult{}, &SourceSyncError{Code: SourceSyncErrTooLarge}
	}
	key := req.Key
	if key == "" {
		b.next++
		key = fmt.Sprintf("ref-%s-%d", m.epoch, b.next)
	}
	cur, exists := b.items[key]
	switch {
	case exists && req.IfNoneMatch:
		return SourceSyncUpsertResult{}, &SourceSyncError{Code: SourceSyncErrPreconditionFailed}
	case req.IfMatch != "" && (!exists || cur.etag != req.IfMatch):
		return SourceSyncUpsertResult{}, &SourceSyncError{Code: SourceSyncErrPreconditionFailed}
	}
	status := "created"
	if exists {
		status = "updated"
	}
	etag := cur.etag
	if exists && cur.content == req.Content {
		status = "unchanged"
	} else {
		etag = m.put(b, key, req.Content)
	}
	res := SourceSyncUpsertResult{Key: key, ETag: etag, Content: req.Content, Status: status}
	m.remember(b, idemID, res)
	return res, nil
}

// Delete 实现 SourceSyncHandler：不存在的键视为已删除（幂等）。
func (m *MemorySourceSync) Delete(mailboxID int64, req SourceSyncDeleteRequest) (SourceSyncDeleteResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(mailboxID)
	idemID := "delete|" + req.RequestID
	if raw, ok := b.idem[idemID]; ok {
		var prior SourceSyncDeleteResult
		if json.Unmarshal(raw, &prior) == nil {
			return prior, nil
		}
	}
	if m.cfg.ReadOnly {
		return SourceSyncDeleteResult{}, &SourceSyncError{Code: SourceSyncErrWriteForbidden}
	}
	if !validKey(req.Key) {
		return SourceSyncDeleteResult{}, &SourceSyncError{Code: SourceSyncErrRejected}
	}
	cur, exists := b.items[req.Key]
	if exists && req.IfMatch != "" && cur.etag != req.IfMatch {
		return SourceSyncDeleteResult{}, &SourceSyncError{Code: SourceSyncErrPreconditionFailed}
	}
	status := "already_deleted"
	if exists {
		delete(b.items, req.Key)
		m.record(b, req.Key)
		status = "deleted"
	}
	res := SourceSyncDeleteResult{Status: status}
	m.remember(b, idemID, res)
	return res, nil
}
