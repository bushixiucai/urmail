package davfixture

import (
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type faultKind int

const (
	fkDelay faultKind = iota
	fkTimeout
	fkStatus
	fkRetryAfter
	fkRedirect
	fkTruncate
	fkOversize
	fkBadHref
	fkDupHref
	fkTamperETag
	fkDropItems
	fkReorderItems
	fkDupResponse
)

func (k faultKind) String() string {
	return [...]string{"delay", "timeout", "status", "retry_after", "redirect", "truncate", "oversize",
		"bad_href", "dup_href", "tamper_etag", "drop_items", "reorder_items", "dup_response"}[k]
}

// reqInfo 是故障规则匹配所用的请求画像。HTTP 与提供方两条路径共用：
// 提供方操作同时带 Method（等价 HTTP 方法）与 Op（describe/changes/fetch/upsert/delete）。
type reqInfo struct {
	Method string
	Op     string
	Kind   string
	Key    string
	Path   string
	Report string
	Write  bool
}

// Rule 是一条已注册的故障规则。
type Rule struct {
	f    *Faults
	kind faultKind

	methods []string
	kindSel string
	key     string
	skip    int
	times   int
	prob    float64

	code         int
	delay        time.Duration
	applied      bool
	crossHost    bool
	redirectCode int
	keep         int
	size         int
	retryAfter   time.Duration
	hang         bool
	drop         int

	seen    int
	hits    int
	removed bool
}

// RuleOption 限定规则的作用范围与触发次数。
type RuleOption func(*Rule)

// On 限定方法：HTTP 方法（PUT / DELETE / REPORT / PROPFIND / GET / OPTIONS）或提供方操作名
// （describe / changes / fetch / upsert / delete），不区分大小写；不设置 = 所有请求。
func On(methods ...string) RuleOption {
	return func(r *Rule) { r.methods = append(r.methods, methods...) }
}

// OnKind 限定集合种类（calendar | contacts）。
func OnKind(kind string) RuleOption { return func(r *Rule) { r.kindSel = kind } }

// OnKey 限定资源名。
func OnKey(key string) RuleOption { return func(r *Rule) { r.key = normalizeKey(key) } }

// Times 限定规则最多触发 n 次（默认无限）。
func Times(n int) RuleOption { return func(r *Rule) { r.times = n } }

// After 跳过前 n 个匹配的请求再开始触发。
func After(n int) RuleOption { return func(r *Rule) { r.skip = n } }

// Probability 以给定概率触发（由夹具种子驱动，确定性可复现）。
func Probability(p float64) RuleOption { return func(r *Rule) { r.prob = p } }

// AfterApply 让 Status / RetryAfter 在请求「已落地」之后才返回错误（例如写入已提交却回 500）。
func AfterApply() RuleOption { return func(r *Rule) { r.applied = true } }

// Hang 让 Timeout 真正挂起直至客户端放弃或夹具关闭（默认：直接断开连接，不会让无超时的客户端卡死）。
func Hang() RuleOption { return func(r *Rule) { r.hang = true } }

// RedirectStatus 指定重定向状态码（默认 307，保持方法与正文语义；可用 301 / 302 / 308）。
func RedirectStatus(code int) RuleOption { return func(r *Rule) { r.redirectCode = code } }

// Hits 返回规则已触发的次数。
func (r *Rule) Hits() int {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.hits
}

// Remove 注销该规则。
func (r *Rule) Remove() {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.removed = true
}

// Faults 是故障注入面板：线程安全，规则可在测试进行中随时增删。
type Faults struct {
	mu    sync.Mutex
	rules []*Rule
	rng   *rand.Rand
	skew  atomic.Int64
	reset func()
}

func newFaults(seed int64) *Faults {
	return &Faults{rng: rand.New(rand.NewSource(seed ^ 0x5eed_fa17))} //nolint:gosec // 确定性测试夹具，非安全用途
}

func (f *Faults) add(kind faultKind, opts []RuleOption, set func(*Rule)) *Rule {
	r := &Rule{f: f, kind: kind}
	if set != nil {
		set(r)
	}
	for _, o := range opts {
		o(r)
	}
	f.mu.Lock()
	f.rules = append(f.rules, r)
	f.mu.Unlock()
	return r
}

// Delay 在处理请求前等待 d（可被客户端取消 / 夹具关闭打断）。
func (f *Faults) Delay(d time.Duration, opts ...RuleOption) *Rule {
	return f.add(fkDelay, opts, func(r *Rule) { r.delay = d })
}

// Timeout 模拟响应丢失。applied=true：请求已落地（状态已变更）但响应丢失（写请求的 uncertain 场景）；
// applied=false：请求根本没被处理。默认直接断开连接；加 Hang() 则真正挂起。
func (f *Faults) Timeout(applied bool, opts ...RuleOption) *Rule {
	return f.add(fkTimeout, opts, func(r *Rule) { r.applied = applied })
}

// Status 返回指定状态码（401 / 403 / 412 / 500 / 503 …）。默认不落地；AfterApply() 则先落地。
func (f *Faults) Status(code int, opts ...RuleOption) *Rule {
	return f.add(fkStatus, opts, func(r *Rule) { r.code = code })
}

// RetryAfter 返回 429 与 Retry-After（秒）。默认不落地；AfterApply() 则先落地。
func (f *Faults) RetryAfter(d time.Duration, opts ...RuleOption) *Rule {
	return f.add(fkRetryAfter, opts, func(r *Rule) { r.retryAfter = d })
}

// Redirect 返回 3xx。crossHost=true 指向另一主机（夹具自带的「重定向汇点」，会记录是否被跟随、
// 是否带了 Authorization），否则指向同主机的另一路径。
func (f *Faults) Redirect(crossHost bool, opts ...RuleOption) *Rule {
	return f.add(fkRedirect, opts, func(r *Rule) { r.crossHost = crossHost })
}

// Truncate 把响应正文截断为前 keep 字节：声明的 Content-Length 保持完整长度，随后断开连接，
// 客户端会读到 unexpected EOF（提供方路径返回 INCOMPLETE）。
func (f *Faults) Truncate(keep int, opts ...RuleOption) *Rule {
	return f.add(fkTruncate, opts, func(r *Rule) { r.keep = keep })
}

// DropItems 静默丢掉 multistatus 里最后 n 个 response（XML 依旧合法）：「看起来完整的残缺列表」，
// 用于验证引擎不会据此推导删除。
func (f *Faults) DropItems(n int, opts ...RuleOption) *Rule {
	return f.add(fkDropItems, opts, func(r *Rule) { r.drop = n })
}

// Oversize 把响应正文补到 totalBytes 字节（XML 注释填充，仍是合法 XML）。
func (f *Faults) Oversize(totalBytes int, opts ...RuleOption) *Rule {
	return f.add(fkOversize, opts, func(r *Rule) { r.size = totalBytes })
}

// BadHref 把 multistatus 里第一个 response 的 href 改成别的主机 / 集合外路径（伪造 href）。
func (f *Faults) BadHref(opts ...RuleOption) *Rule { return f.add(fkBadHref, opts, nil) }

// DupHref 重复第一个 response（重复 href）。
func (f *Faults) DupHref(opts ...RuleOption) *Rule { return f.add(fkDupHref, opts, nil) }

// TamperETag 在响应里把 ETag 篡改成并不对应存储版本的值（If-Match 随后会 412）。
func (f *Faults) TamperETag(opts ...RuleOption) *Rule { return f.add(fkTamperETag, opts, nil) }

// ReorderItems 把 multistatus / 提供方列表的 response 顺序反转（乱序交付）：用于验证引擎不依赖列表顺序。
func (f *Faults) ReorderItems(opts ...RuleOption) *Rule { return f.add(fkReorderItems, opts, nil) }

// DupResponse 把完整响应正文再拼接一份（重复交付）：用于验证解析失败或整页拒收，不会半应用。
func (f *Faults) DupResponse(opts ...RuleOption) *Rule { return f.add(fkDupResponse, opts, nil) }

// ResetCursor 立即让所有已签发的同步游标失效：下一次带旧 sync-token 的 sync-collection 得到
// 403 valid-sync-token；ctag 档位的 ctag 同时轮换；提供方游标返回 CursorReset。
func (f *Faults) ResetCursor() {
	f.mu.Lock()
	cb := f.reset
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// ClockSkew 让服务器时钟整体偏移 d（可正可负、可达数十年）：影响 Last-Modified / getlastmodified /
// Date 头，以及服务器自己写入的 DTSTAMP / LAST-MODIFIED / REV。
func (f *Faults) ClockSkew(d time.Duration) { f.skew.Store(int64(d)) }

// Skew 返回当前时钟偏移。
func (f *Faults) Skew() time.Duration { return time.Duration(f.skew.Load()) }

// Clear 移除全部规则并清零时钟偏移。
func (f *Faults) Clear() {
	f.mu.Lock()
	f.rules = nil
	f.mu.Unlock()
	f.skew.Store(0)
}

func (r *Rule) matches(in reqInfo) bool {
	if len(r.methods) > 0 {
		ok := false
		for _, m := range r.methods {
			if strings.EqualFold(m, in.Method) || (in.Op != "" && strings.EqualFold(m, in.Op)) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if r.kindSel != "" && r.kindSel != in.Kind {
		return false
	}
	if r.key != "" && r.key != in.Key {
		return false
	}
	return true
}

// plan 返回对该请求触发的规则（已计入命中次数）。
func (f *Faults) plan(in reqInfo) []*Rule {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Rule
	for _, r := range f.rules {
		if r.removed || !r.matches(in) {
			continue
		}
		r.seen++
		if r.seen <= r.skip {
			continue
		}
		if r.times > 0 && r.hits >= r.times {
			continue
		}
		if r.prob > 0 && r.prob < 1 && f.rng.Float64() >= r.prob {
			continue
		}
		r.hits++
		out = append(out, r)
	}
	return out
}
