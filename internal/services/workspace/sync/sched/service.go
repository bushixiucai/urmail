package sched

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Observer 接收低基数的运行指标事件（实现在 internal/telemetry/sync_sched_metrics.go）。
// 标签只含枚举值，绝不含地址、令牌、事件内容。
type Observer interface {
	Preview(op, outcome string)
	Confirm(result string)
	Notify(mode, status string, n int)
	Limited(reason string)
	LinkLocked(reason string)
	GuardDenied(constraint string)
	EvidenceMiss()
}

type nopObserver struct{}

func (nopObserver) Preview(string, string)     {}
func (nopObserver) Confirm(string)             {}
func (nopObserver) Notify(string, string, int) {}
func (nopObserver) Limited(string)             {}
func (nopObserver) LinkLocked(string)          {}
func (nopObserver) GuardDenied(string)         {}
func (nopObserver) EvidenceMiss()              {}

// Service 是调度确认与单一发送方的核心服务。零值不可用；至少需要 Pool 与 Salt。
type Service struct {
	// Pool 是平台池（BYPASSRLS）：限额与熔断需要租户级计数；所有写入仍经 MailboxTx 带上租户 / 邮箱 GUC。
	Pool *db.Pool
	// Policy 读取租户策略；nil 时直接读 workspace.sync_policy（缺行 = 默认值）。
	Policy synctypes.PolicyReader
	// Salt 是收件人地址哈希的盐；必须与 ical 补丁器 ParseScheduleStatus 使用的盐一致。
	Salt []byte
	// SaltFor 返回租户盐（生产使用 TenantSalt 派生）；nil 时使用 Salt。
	SaltFor func(tenantID int64) []byte
	// Aliases 返回本邮箱可用的发件身份（主地址以外的别名）；nil = 无别名。
	Aliases func(ctx context.Context, tenantID, mailboxID int64) ([]string, error)
	// MaySend 报告本邮箱是否被允许外发邮件；nil = 允许。
	MaySend func(ctx context.Context, tenantID, mailboxID int64) (bool, error)
	// Sender 是 client 模式下的 iMIP 发送实现；nil ⇒ client 模式不可用（有效模式降为 none）。
	Sender Sender
	// Observer 是指标钩子；nil = 空实现。
	Observer Observer
	// Now / Rand 供测试注入。
	Now  func() time.Time
	Rand io.Reader
}

func (s *Service) rnd() io.Reader {
	if s.Rand != nil {
		return s.Rand
	}
	return rand.Reader
}

func (s *Service) obs() Observer {
	if s.Observer != nil {
		return s.Observer
	}
	return nopObserver{}
}

// 默认策略（与 0265 的列默认值一致）。
func defaultPolicy() synctypes.Policy {
	return synctypes.Policy{
		SchedulingEditEnabled: true, NotifyGraceSeconds: 120,
		NotifyDailyRecipientsMailbox: 100, NotifyDailyRecipientsTenant: 2000,
		NotifyColdRecipientsDaily: 20, NotifyBurstRecipients10m: 30,
		NotifyBreakerRecipients1h: 200, NotifyBatchMaxEvents: 20,
		DeleteGraceSeconds: 600,
	}
}

func (s *Service) policy(ctx context.Context, tx pgx.Tx, tenantID int64) (synctypes.Policy, error) {
	if s.Policy != nil {
		return s.Policy.Get(ctx, tenantID)
	}
	p := defaultPolicy()
	err := tx.QueryRow(ctx, `SELECT scheduling_edit_enabled, notify_grace_seconds, notify_daily_recipients_mailbox,
			notify_daily_recipients_tenant, notify_cold_recipients_daily, notify_burst_recipients_10m,
			notify_breaker_recipients_1h, notify_batch_max_events
		FROM workspace.sync_policy WHERE tenant_id = $1`, tenantID).Scan(
		&p.SchedulingEditEnabled, &p.NotifyGraceSeconds, &p.NotifyDailyRecipientsMailbox,
		&p.NotifyDailyRecipientsTenant, &p.NotifyColdRecipientsDaily, &p.NotifyBurstRecipients10m,
		&p.NotifyBreakerRecipients1h, &p.NotifyBatchMaxEvents)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultPolicy(), nil
	}
	if err != nil {
		return synctypes.Policy{}, err
	}
	return p, nil
}

// HashAddress 是 sha256(盐 || 小写地址)，与 davfixture.AddressHash / ical 补丁器同一定义。
func HashAddress(salt []byte, addr string) [32]byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(normAddr(addr)))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// hashT 是租户 tenantID 下的收件人哈希：优先 SaltFor（生产：每租户派生盐），否则用 Salt（测试 / 单盐部署）。
func (s *Service) hashT(tenantID int64, addr string) [32]byte {
	salt := s.Salt
	if s.SaltFor != nil {
		salt = s.SaltFor(tenantID)
	}
	return HashAddress(salt, addr)
}

// hash 仅供测试使用（单盐）。
func (s *Service) hash(addr string) [32]byte { return HashAddress(s.Salt, addr) }

// TenantSalt 由实例级秘密派生租户盐：HMAC-SHA256(secret, "urmail.sync.addr-hash.v1|<tenant>")。
// ical 补丁器的 ParseScheduleStatus 必须使用同一函数，否则读回证据与账本哈希对不上。
func TenantSalt(secret []byte, tenantID int64) []byte {
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write([]byte("urmail.sync.addr-hash.v1|" + itoa(tenantID)))
	return m.Sum(nil)
}

// 令牌：256 位随机，base64url（无填充），只展示一次；库中只存每行派生哈希。
func (s *Service) newToken() (string, error) {
	var b [32]byte
	if _, err := io.ReadFull(s.rnd(), b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// rowTokenHash 把一枚批量令牌派生为每行的唯一哈希（UNIQUE(token_hash)）：
// sha256("urmail.sync.confirm.v1\0" + token + "\0" + uid + "\0" + rid + "\0" + op)。
func rowTokenHash(token, uid, rid string, op Op) []byte {
	h := sha256.New()
	h.Write([]byte(confirmDigestDomain))
	h.Write([]byte{0})
	h.Write([]byte(token))
	h.Write([]byte{0})
	h.Write([]byte(uid))
	h.Write([]byte{0})
	h.Write([]byte(rid))
	h.Write([]byte{0})
	h.Write([]byte(op))
	return h.Sum(nil)
}

// DeriveUID 由令牌派生新事件 UID（创建 / thisandfuture 拆分后的新系列）：预览与落地得到同一 UID，
// 令牌 256 位随机，因此 UID 不可预测且全局唯一。idx 区分同一批里的多个创建。
func DeriveUID(token string, idx int) string {
	h := sha256.Sum256([]byte("urmail.sync.uid.v1\x00" + token + "\x00" + strconv.Itoa(idx)))
	return hex.EncodeToString(h[:16]) + "@urmail"
}

// digest 把 TLV 字段拼成 sha256。
type digester struct{ h hash.Hash }

func newDigester(domain string) *digester {
	d := &digester{h: sha256.New()}
	d.str(domain)
	return d
}

func (d *digester) str(s string) *digester {
	var n [4]byte
	l := len(s)
	if l > math.MaxUint32 {
		l = math.MaxUint32
	}
	if l >= 0 {
		binary.BigEndian.PutUint32(n[:], uint32(l))
	}
	_, _ = d.h.Write(n[:])
	_, _ = d.h.Write([]byte(s))
	return d
}

func (d *digester) i64(v int64) *digester {
	_ = binary.Write(d.h, binary.BigEndian, v)
	return d
}

func (d *digester) sum() []byte { return d.h.Sum(nil) }
