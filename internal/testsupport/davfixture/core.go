package davfixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opCode 是存储层操作失败的原因，HTTP 与提供方两条路径各自映射。
type opCode int

const (
	opNotFound      opCode = iota + 1 // 404
	opPrecondition                    // 412
	opNeedPriv                        // 403 need-privileges
	opInvalidData                     // 403 valid-*-data
	opTooLarge                        // 403 max-resource-size
	opQuota                           // 507
	opUIDConflict                     // 403 no-uid-conflict
	opAttendeeEdit                    // 403 allowed-attendee-scheduling-object-change
	opBadKey                          // 400
	opCursorInvalid                   // 403 valid-sync-token
	opUnsupported                     // 403 supported-report
)

type opError struct {
	code   opCode
	detail string
}

func (e *opError) Error() string { return fmt.Sprintf("davfixture op %d: %s", e.code, e.detail) }

type entry struct {
	key        string
	raw        []byte
	rev        int
	etag       string
	validETags map[string]bool
	modified   time.Time
	readOnly   bool
	seq        int64
	uid        string
}

type tomb struct {
	key string
	seq int64
}

type collection struct {
	kind     string
	items    map[string]*entry
	tombs    []tomb
	seq      int64
	epoch    int64
	ctag     int64
	readOnly bool
}

// itemView 是条目的只读快照。
type itemView struct {
	key      string
	raw      []byte
	etag     string
	modified time.Time
	readOnly bool
	seq      int64
	rev      int
}

type core struct {
	cfg    config
	faults *Faults

	mu       sync.Mutex
	rng      *rand.Rand
	cols     map[string]*collection
	now      time.Time
	etagSeq  int
	itip     []ITIPMessage
	itipSeq  int
	rewrites int
	idem     map[string]idemRecord
}

type idemRecord struct {
	put putRes
	del bool
}

func newCore(cfg config) *core {
	c := &core{
		cfg:    cfg,
		faults: newFaults(cfg.seed),
		rng:    rand.New(rand.NewSource(cfg.seed)), //nolint:gosec // 确定性测试夹具，非安全用途
		now:    cfg.clockStart,
		cols:   map[string]*collection{},
		idem:   map[string]idemRecord{},
	}
	for _, kind := range []string{KindCalendar, KindContacts} {
		c.cols[kind] = &collection{kind: kind, items: map[string]*entry{}, epoch: 1, ctag: 1, readOnly: cfg.readOnlyColl}
	}
	c.faults.reset = c.resetCursors
	return c
}

func (c *core) hash(address string) [32]byte { return AddressHash(c.cfg.salt, address) }

// clockLocked 返回带偏移的服务器时钟（调用者持锁）。
func (c *core) clockLocked() time.Time { return c.now.Add(c.faults.Skew()) }

func (c *core) clock() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clockLocked()
}

// AdvanceClock 推进逻辑时钟。
func (c *core) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *core) newETagLocked() string {
	c.etagSeq++
	sum := sha256.Sum256([]byte(fmt.Sprintf("etag|%d|%d", c.cfg.seed, c.etagSeq)))
	tag := hex.EncodeToString(sum[:8])
	if c.cfg.etag == Weak {
		return `W/"` + tag + `"`
	}
	return `"` + tag + `"`
}

func (c *core) resetCursors() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, col := range c.cols {
		col.epoch++
		col.ctag++
	}
}

func (c *core) autoKeyLocked(kind string) string {
	ext := ".ics"
	if kind == KindContacts {
		ext = ".vcf"
	}
	return fmt.Sprintf("fx-%016x%s", c.rng.Uint64(), ext)
}

func validKey(key string) bool {
	if key == "" || len(key) > 255 || key == "." || key == ".." {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("@._~+- ", r), r > 127:
		default:
			return false
		}
	}
	return true
}

func view(e *entry) itemView {
	return itemView{key: e.key, raw: append([]byte(nil), e.raw...), etag: e.etag, modified: e.modified,
		readOnly: e.readOnly, seq: e.seq, rev: e.rev}
}

// touchLocked 登记一次集合变更。
func (c *core) touchLocked(col *collection) int64 {
	col.seq++
	col.ctag++
	return col.seq
}

func (c *core) setEntryLocked(col *collection, key string, raw []byte, modified time.Time, readOnly bool) *entry {
	e := col.items[key]
	if e == nil {
		e = &entry{key: key}
		col.items[key] = e
	}
	e.raw = append([]byte(nil), raw...)
	e.rev++
	e.etag = c.newETagLocked()
	e.validETags = map[string]bool{e.etag: true}
	e.modified = modified
	e.readOnly = readOnly
	e.uid = docUID(col.kind, raw)
	e.seq = c.touchLocked(col)
	return e
}

// seed 写入初始数据（不触发调度 / 改写）。
func (c *core) seed(kind string, items []Item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	if col == nil {
		panic("davfixture: unknown kind " + kind)
	}
	for _, it := range items {
		key := normalizeKey(it.Key)
		if !validKey(key) {
			panic("davfixture: invalid key " + strconv.Quote(it.Key))
		}
		mod := it.ModifiedAt
		if mod.IsZero() {
			c.now = c.now.Add(time.Second)
			mod = c.clockLocked()
		}
		c.setEntryLocked(col, key, it.Raw, mod.UTC(), it.ReadOnly || c.cfg.readOnlyKeys[key])
	}
}

func (c *core) items(kind string) []Item {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	out := make([]Item, 0, len(col.items))
	for _, e := range col.items {
		out = append(out, Item{Key: e.key, Raw: append([]byte(nil), e.raw...), ETag: e.etag, ModifiedAt: e.modified, ReadOnly: e.readOnly})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (c *core) get(kind, key string) (itemView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.cols[kind].items[key]
	if e == nil {
		return itemView{}, false
	}
	return view(e), true
}

// reportETagLocked 返回列表 / 查询里该条目展示的 ETag；Churning 档位每次展示都会换一个。
func (c *core) reportETagLocked(e *entry) string {
	if c.cfg.etag != Churning {
		return e.etag
	}
	e.etag = c.newETagLocked()
	e.validETags[e.etag] = true
	return e.etag
}

// list 返回按键排序的全部条目（展示用 ETag 已按档位处理）。
func (c *core) list(kind string) []itemView {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	keys := make([]string, 0, len(col.items))
	for k := range col.items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]itemView, 0, len(keys))
	for _, k := range keys {
		e := col.items[k]
		c.reportETagLocked(e)
		out = append(out, view(e))
	}
	return out
}

// getReported 返回展示 ETag（Churning 会翻新）的单个条目。
func (c *core) getReported(kind, key string) (itemView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.cols[kind].items[key]
	if e == nil {
		return itemView{}, false
	}
	c.reportETagLocked(e)
	return view(e), true
}

func (c *core) ctag(kind string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	return fmt.Sprintf("ctag-%d-%d", col.epoch, col.ctag)
}

func (c *core) syncToken(kind string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	return tokenFor(col.epoch, col.seq)
}

func tokenFor(epoch, seq int64) string {
	return fmt.Sprintf("urn:urmail-fixture:sync:%d:%d", epoch, seq)
}

func parseToken(token string) (epoch, seq int64, ok bool) {
	rest, found := strings.CutPrefix(token, "urn:urmail-fixture:sync:")
	if !found {
		return 0, 0, false
	}
	e, s, found := strings.Cut(rest, ":")
	if !found {
		return 0, 0, false
	}
	var err1, err2 error
	epoch, err1 = strconv.ParseInt(e, 10, 64)
	seq, err2 = strconv.ParseInt(s, 10, 64)
	return epoch, seq, err1 == nil && err2 == nil && epoch > 0 && seq >= 0
}

// changeSet 是 sync-collection 的结果。
type changeSet struct {
	changed   []itemView
	removed   []string
	token     string
	truncated bool
	initial   bool
}

// changesSince 实现 RFC 6578 语义：token 为空 = 初始同步（全部条目、无删除）；
// token 的纪元不符或格式非法 = opCursorInvalid。limit>0 时截断并返回对应的新 token。
func (c *core) changesSince(kind, token string, limit int) (changeSet, *opError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	var cs changeSet
	var since int64
	if token == "" {
		cs.initial = true
	} else {
		epoch, seq, ok := parseToken(token)
		if !ok || epoch != col.epoch || seq > col.seq {
			return cs, &opError{code: opCursorInvalid}
		}
		since = seq
	}
	type rec struct {
		seq     int64
		key     string
		removed bool
	}
	var recs []rec
	for _, e := range col.items {
		if e.seq > since {
			recs = append(recs, rec{seq: e.seq, key: e.key})
		}
	}
	if !cs.initial {
		seen := map[string]bool{}
		for i := len(col.tombs) - 1; i >= 0; i-- {
			t := col.tombs[i]
			if t.seq <= since || seen[t.key] || col.items[t.key] != nil {
				continue
			}
			seen[t.key] = true
			recs = append(recs, rec{seq: t.seq, key: t.key, removed: true})
		}
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].seq != recs[j].seq {
			return recs[i].seq < recs[j].seq
		}
		return recs[i].key < recs[j].key
	})
	last := col.seq
	if limit > 0 && len(recs) > limit {
		recs = recs[:limit]
		cs.truncated = true
		last = recs[len(recs)-1].seq
	}
	for _, r := range recs {
		if r.removed {
			cs.removed = append(cs.removed, r.key)
			continue
		}
		e := col.items[r.key]
		c.reportETagLocked(e)
		cs.changed = append(cs.changed, view(e))
	}
	cs.token = tokenFor(col.epoch, last)
	return cs, nil
}

// ---- 写路径 ----

type putReq struct {
	kind, key   string
	body        []byte
	ifMatch     string
	ifNoneMatch string
	replyF      bool // Schedule-Reply: F
	suppress    bool // 提供方 Notify=suppress
	noSchedule  bool // 提供方：核心未给出调度意图时，不得自行通知（liar 模式除外，见 Scheduling）
}

type putRes struct {
	key        string
	created    bool
	unchanged  bool
	etag       string
	returnETag bool
	stored     []byte
	modified   time.Time
	itips      []ITIPMessage
	results    []scheduleResult
}

type scheduleResult struct {
	address string
	status  string
}

func etagMatches(list string, e *entry, strict bool) bool {
	list = strings.TrimSpace(list)
	if list == "*" {
		return true
	}
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		weak := strings.HasPrefix(part, "W/")
		if strict && weak {
			continue
		}
		tag := strings.TrimPrefix(part, "W/")
		if e.validETags[tag] || e.validETags["W/"+tag] {
			return true
		}
	}
	return false
}

func (c *core) isSelf(addr string) bool {
	for _, s := range c.cfg.self {
		if s == addr {
			return true
		}
	}
	return false
}

// put 实现 PUT / upsert 的存储语义。
func (c *core) put(r putReq) (putRes, *opError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[r.kind]
	if r.key == "" {
		r.key = c.autoKeyLocked(r.kind)
	}
	if !validKey(r.key) {
		return putRes{}, &opError{code: opBadKey}
	}
	old := col.items[r.key]
	if col.readOnly || c.cfg.readOnlyKeys[r.key] || (old != nil && old.readOnly) {
		return putRes{}, &opError{code: opNeedPriv}
	}
	if c.cfg.maxResource > 0 && len(r.body) > c.cfg.maxResource {
		return putRes{}, &opError{code: opTooLarge}
	}
	valid := looksLikeVCard(r.body)
	if r.kind == KindCalendar {
		valid = looksLikeCalendar(r.body)
	}
	if valid && c.cfg.strictValidation {
		valid = strictParses(r.kind, r.body)
	}
	if !valid {
		return putRes{}, &opError{code: opInvalidData}
	}
	if m := strings.TrimSpace(r.ifNoneMatch); m != "" {
		if m == "*" && old != nil {
			return putRes{}, &opError{code: opPrecondition, detail: "if-none-match"}
		}
		if m != "*" && old != nil && etagMatches(m, old, false) {
			return putRes{}, &opError{code: opPrecondition, detail: "if-none-match"}
		}
	}
	if m := strings.TrimSpace(r.ifMatch); m != "" {
		if old == nil || !etagMatches(m, old, c.cfg.strictIfMatch) {
			return putRes{}, &opError{code: opPrecondition, detail: "if-match"}
		}
	}
	if uid := docUID(r.kind, r.body); r.kind == KindCalendar && uid != "" {
		for k, other := range col.items {
			if k != r.key && other.uid == uid {
				return putRes{}, &opError{code: opUIDConflict, detail: k}
			}
		}
	}
	if old == nil && c.cfg.quota > 0 && len(col.items) >= c.cfg.quota {
		return putRes{}, &opError{code: opQuota}
	}
	if old != nil && c.unchangedLocked(r.kind, old.raw, r.body) {
		return putRes{key: r.key, unchanged: true, etag: old.etag, returnETag: true,
			stored: append([]byte(nil), old.raw...), modified: old.modified}, nil
	}

	body := r.body
	var msgs []ITIPMessage
	var results []scheduleResult
	if r.kind == KindCalendar && c.cfg.sched.schedules() && !r.noSchedule {
		var oldRaw []byte
		if old != nil {
			oldRaw = old.raw
		}
		nb, m, res, perr := c.scheduleOnPutLocked(r.key, oldRaw, body, r.replyF, r.suppress)
		if perr != nil {
			return putRes{}, perr
		}
		body, msgs, results = nb, m, res
	}
	c.now = c.now.Add(time.Second)
	now := c.clockLocked()
	if c.cfg.rewrite {
		c.rewrites++
		body = rewriteDocument(r.kind, body, now, c.rewrites)
	}
	e := c.setEntryLocked(col, r.key, body, now, false)
	res := putRes{
		key: r.key, created: old == nil, etag: e.etag, stored: append([]byte(nil), e.raw...), modified: e.modified,
		returnETag: bytes.Equal(body, r.body), results: results,
	}
	res.itips = c.recordITIPLocked(msgs)
	return res, nil
}

func strictParses(kind string, raw []byte) bool {
	return strictParse(kind, raw)
}

func (c *core) unchangedLocked(kind string, old, body []byte) bool {
	if c.cfg.rewrite {
		return canonicalDoc(old) == canonicalDoc(body) && (kind == KindContacts || bytes.Equal(canonicalSched(old), canonicalSched(body)))
	}
	return bytes.Equal(old, body)
}

// canonicalSched 取各 ATTENDEE 行里的 PARTSTAT（用于「只改了 PARTSTAT」也算变化）。
func canonicalSched(raw []byte) []byte {
	var b bytes.Buffer
	for _, ev := range parseEvents(unfoldLines(string(raw))) {
		for _, a := range ev.attendees {
			b.WriteString(a.addr + "=" + a.partstat + ";")
		}
	}
	return b.Bytes()
}

func (c *core) recordITIPLocked(msgs []ITIPMessage) []ITIPMessage {
	for i := range msgs {
		c.itipSeq++
		msgs[i].Seq = c.itipSeq
		msgs[i].At = c.clockLocked()
		msgs[i].FromHash = c.hash(msgs[i].From)
		msgs[i].ToHash = c.hash(msgs[i].To)
	}
	c.itip = append(c.itip, msgs...)
	return msgs
}

type delReq struct {
	kind, key string
	ifMatch   string
	replyF    bool
	suppress  bool
	noSched   bool
}

type delRes struct {
	itips []ITIPMessage
}

// del 实现 DELETE / delete 的存储语义。
func (c *core) del(r delReq) (delRes, *opError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[r.kind]
	old := col.items[r.key]
	if old == nil {
		return delRes{}, &opError{code: opNotFound}
	}
	if col.readOnly || old.readOnly || c.cfg.readOnlyKeys[r.key] {
		return delRes{}, &opError{code: opNeedPriv}
	}
	if m := strings.TrimSpace(r.ifMatch); m != "" && !etagMatches(m, old, c.cfg.strictIfMatch) {
		return delRes{}, &opError{code: opPrecondition, detail: "if-match"}
	}
	var msgs []ITIPMessage
	if r.kind == KindCalendar && c.cfg.sched.schedules() && !r.noSched {
		msgs = c.scheduleOnDeleteLocked(r.key, old.raw, r.replyF, r.suppress)
	}
	c.now = c.now.Add(time.Second)
	delete(col.items, r.key)
	col.tombs = append(col.tombs, tomb{key: r.key, seq: c.touchLocked(col)})
	return delRes{itips: c.recordITIPLocked(msgs)}, nil
}

// mutateOther 模拟「另一个客户端」：f 收到当前原文（不存在为 nil），返回新原文；返回 nil 表示删除。
// 它不经过调度逻辑，也不检查只读 / 前置条件。
func (c *core) mutateOther(kind, key string, f func(raw []byte) []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	col := c.cols[kind]
	key = normalizeKey(key)
	var cur []byte
	old := col.items[key]
	if old != nil {
		cur = append([]byte(nil), old.raw...)
	}
	next := f(cur)
	c.now = c.now.Add(time.Second)
	if next == nil {
		if old != nil {
			delete(col.items, key)
			col.tombs = append(col.tombs, tomb{key: key, seq: c.touchLocked(col)})
		}
		return
	}
	ro := old != nil && old.readOnly
	c.setEntryLocked(col, key, next, c.clockLocked(), ro)
}

func (c *core) itipLog() []ITIPMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ITIPMessage(nil), c.itip...)
}
