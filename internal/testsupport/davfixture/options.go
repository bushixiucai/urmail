package davfixture

import (
	"strings"
	"time"
)

// config 是夹具配置；Option 只在构造期修改它。
type config struct {
	seed             int64
	cursor           CursorKind
	etag             ETagKind
	rewrite          bool
	rewriteSeq       bool
	sched            SchedMode
	honorReply       bool
	honorAgent       bool
	attendeePolicy   AttendeePolicy
	notify           NotifyPolicy
	readOnlyColl     bool
	readOnlyKeys     map[string]bool
	self             []string
	username         string
	password         string
	salt             []byte
	maxResource      int
	quota            int
	recordBodies     bool
	strictIfMatch    bool
	strictValidation bool
	clockStart       time.Time
	localUsers       map[string]bool
	undeliverable    map[string]bool
	// 提供方夹具专用
	providerInline       bool
	providerIgnoreReqID  bool
	providerSuppress     bool
	providerVCardVersion string
	providerMaxBatch     int
	providerMaxOps       int
}

// Option 配置夹具（Server 与 ProviderFixture 共用）。
type Option func(*config)

func defaultConfig() config {
	return config{
		seed:             1,
		cursor:           SyncToken,
		etag:             Strong,
		sched:            SchedNone,
		honorReply:       true,
		honorAgent:       true,
		attendeePolicy:   RejectNonPartstat,
		notify:           NotifyAll,
		self:             []string{"alice@fixture.example"},
		clockStart:       time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		localUsers:       map[string]bool{},
		undeliverable:    map[string]bool{},
		readOnlyKeys:     map[string]bool{},
		providerInline:   true,
		providerMaxBatch: 50,
	}
}

// WithSeed 设置伪随机种子（ETag、自动资源名、概率型故障）。默认 1。
func WithSeed(seed int64) Option { return func(c *config) { c.seed = seed } }

// WithCursor 选择游标档位：SyncToken（默认）| CTag | None。
func WithCursor(kind CursorKind) Option { return func(c *config) { c.cursor = kind } }

// WithETag 选择 ETag 档位：Strong（默认）| Weak | Churning。
func WithETag(kind ETagKind) Option { return func(c *config) { c.etag = kind } }

// WithNormalizeRewrite 让服务器在 PUT 后规范化改写正文：刷新 DTSTAMP / LAST-MODIFIED（vCard 为 REV）、
// 重排属性顺序、追加服务器 X- 属性。改写后不再返回 ETag 响应头（RFC 4791 §5.3.4）。
func WithNormalizeRewrite(b bool) Option { return func(c *config) { c.rewrite = b } }

// WithRewriteSequence 让服务器在组织者变更后把 SEQUENCE 再 +1（模拟「PUT 后改写 SEQUENCE」）。
func WithRewriteSequence(b bool) Option { return func(c *config) { c.rewriteSeq = b } }

// WithScheduling 选择调度模式：SchedNone（默认）| SchedAuto | SchedLiar | SchedSilent。
func WithScheduling(m SchedMode) Option { return func(c *config) { c.sched = m } }

// WithHonorScheduleReply 控制是否遵守 Schedule-Reply: F（参会人保存 / 删除时不向组织者回复）。默认遵守。
func WithHonorScheduleReply(b bool) Option { return func(c *config) { c.honorReply = b } }

// WithHonorScheduleAgent 控制是否遵守 ATTENDEE 的 SCHEDULE-AGENT=CLIENT|NONE（不为该参会人调度）。默认遵守。
func WithHonorScheduleAgent(b bool) Option { return func(c *config) { c.honorAgent = b } }

// WithAttendeeEditPolicy 设置参会人改非 PARTSTAT 字段时的行为。默认 RejectNonPartstat。
func WithAttendeeEditPolicy(p AttendeePolicy) Option { return func(c *config) { c.attendeePolicy = p } }

// WithNotifyPolicy 设置组织者编辑时对既有参会人的通知策略。默认 NotifyAll。
func WithNotifyPolicy(p NotifyPolicy) Option { return func(c *config) { c.notify = p } }

// WithReadOnly 设置只读：collection=true 时整个集合只读；keys 为只读资源名（两种集合均适用）。
func WithReadOnly(collection bool, keys ...string) Option {
	return func(c *config) {
		c.readOnlyColl = collection
		for _, k := range keys {
			c.readOnlyKeys[normalizeKey(k)] = true
		}
	}
}

// WithSelf 设置当前用户的 calendar-user-address-set（小写、可带 mailto:）。默认 alice@fixture.example。
func WithSelf(addresses ...string) Option {
	return func(c *config) {
		c.self = c.self[:0:0]
		for _, a := range addresses {
			if n := normalizeAddress(a); n != "" {
				c.self = append(c.self, n)
			}
		}
	}
}

// WithCredentials 要求 HTTP Basic 认证；未设置时不校验凭据。
func WithCredentials(user, password string) Option {
	return func(c *config) { c.username, c.password = user, password }
}

// WithHashSalt 设置地址哈希盐（默认 "urmail-davfixture-salt"）。
func WithHashSalt(salt []byte) Option {
	return func(c *config) { c.salt = append([]byte(nil), salt...) }
}

// WithMaxResourceSize 限制单资源字节数（超出 → 403 max-resource-size）；0 = 不限。
func WithMaxResourceSize(n int) Option { return func(c *config) { c.maxResource = n } }

// WithQuota 限制集合内资源个数（新建超出 → 507）；0 = 不限。
func WithQuota(items int) Option { return func(c *config) { c.quota = items } }

// WithRecordBodies 让 Requests() 同时保存请求正文（默认只存摘要）。
func WithRecordBodies(b bool) Option { return func(c *config) { c.recordBodies = b } }

// WithStrictIfMatch 按 RFC 7232 强比较处理 If-Match：弱 ETag 永不匹配。默认宽松（按不透明标签比较）。
func WithStrictIfMatch(b bool) Option { return func(c *config) { c.strictIfMatch = b } }

// WithStrictValidation 让 PUT 用 collab.ParseCalendar / ParseVCard 校验正文（默认只做结构校验）。
func WithStrictValidation(b bool) Option { return func(c *config) { c.strictValidation = b } }

// WithClockStart 设置逻辑时钟起点（默认 2026-12-01T00:00:00Z）。
func WithClockStart(t time.Time) Option { return func(c *config) { c.clockStart = t.UTC() } }

// WithLocalUsers 声明哪些地址是「同服务器用户」：调度状态为 1.2（已投递）而非 1.1（已发出）。
func WithLocalUsers(addresses ...string) Option {
	return func(c *config) {
		for _, a := range addresses {
			c.localUsers[normalizeAddress(a)] = true
		}
	}
}

// WithUndeliverable 声明无法投递的地址：调度状态 3.7（无效日历用户），且不产生 iTIP。
func WithUndeliverable(addresses ...string) Option {
	return func(c *config) {
		for _, a := range addresses {
			c.undeliverable[normalizeAddress(a)] = true
		}
	}
}

// WithProviderInlineContent 控制提供方夹具的 Changes 是否内联 content（默认是；否则只给 etag，由 Fetch 取）。
func WithProviderInlineContent(b bool) Option { return func(c *config) { c.providerInline = b } }

// WithProviderIgnoreRequestID 让提供方夹具忽略 RequestID（模拟违反幂等契约的提供方，供一致性夹具检出）。
func WithProviderIgnoreRequestID(b bool) Option { return func(c *config) { c.providerIgnoreReqID = b } }

// WithProviderSuppressNotifications 让提供方夹具声明 suppress_notifications，并遵守 Scheduling.Notify="suppress"。
func WithProviderSuppressNotifications(b bool) Option {
	return func(c *config) { c.providerSuppress = b }
}

// WithProviderVCardVersion 设置提供方 Describe 返回的 VCardVersion（"" | "3.0" | "4.0"）。
func WithProviderVCardVersion(v string) Option { return func(c *config) { c.providerVCardVersion = v } }

// WithProviderLimits 设置提供方 Describe 的 MaxBatch / MaxOpsPerMinute（≤0 取默认 50 / 120）。
func WithProviderLimits(maxBatch, maxOpsPerMinute int) Option {
	return func(c *config) { c.providerMaxBatch, c.providerMaxOps = maxBatch, maxOpsPerMinute }
}

// normalizeKey 把完整路径或带前导斜杠的键规范化为集合内资源名。
func normalizeKey(key string) string {
	key = strings.TrimSpace(key)
	if i := strings.LastIndex(key, "/"); i >= 0 {
		key = key[i+1:]
	}
	return key
}
