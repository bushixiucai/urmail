// Package davadapter 是 M5 可写来源同步的直连 DAV 适配器（设计文档 §6–§9、§15、§18；附录 C.3·T3a）。
//
// 它实现冻结接口 synctypes.SpokeAdapter / AdapterFactory，覆盖 CalDAV（caldav*.go）；
// CardDAV（carddav*.go，T7）用同一套 conn / xml 基础设施，由 Factory 按链路 Kind 分派。
//
// 安全基线（§18）：
//   - 仅 https；经 SSRF 守卫拨号（Deps.HTTP 可替换，仅供测试注入受信 CA / 回环地址）；
//   - 任何 3xx 一律不跟随（读写皆然），带凭据的请求在传输层被钉死在集合的 host:port；
//   - 响应有界（16 MiB、解压后计）、条目 ≤ 256 KiB、key ≤ 2048；XML 走有界 DOM；
//   - href 必须与集合同源且位于集合路径之下；
//   - 错误原因只含静态文案（无 URL / 凭据 / 日历内容 / 参会人地址）。
package davadapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Secrets 解开存库的凭据（与 davsource.Secrets 同形，复用同一个 secretBox）。
type Secrets interface {
	DecryptString(string) (string, error)
}

// Credentials 是链路的 HTTP Basic 凭据。
type Credentials struct {
	Username string
	Password string
}

// CredentialLoader 取链路凭据；测试可注入，生产走 PG（workspace.dav_sources.credentials）。
type CredentialLoader func(ctx context.Context, link synctypes.LinkRef) (Credentials, error)

// Deps 是工厂的依赖。
type Deps struct {
	// Pool + Secrets：生产环境读取并解密 dav_sources.credentials。
	Pool    *db.Pool
	Secrets Secrets
	// Credentials 非空时优先于 Pool / Secrets（测试注入）。
	Credentials CredentialLoader
	// HTTP 是底层 HTTP 客户端；nil ⇒ davsource.SafeHTTPClient()（SSRF 守卫拨号）。
	// 无论传入什么，适配器都会再包一层「不跟随重定向 + 凭据钉住 host:port」。
	HTTP *http.Client
	// Salt 返回租户的地址哈希盐（用于把读回里的 SCHEDULE-STATUS 折成 ScheduleResults）；nil ⇒ 不产出投递结果。
	Salt func(tenantID int64) []byte
	// Timeout 是单个 HTTP 请求的上限；≤0 取 25 秒。
	Timeout time.Duration
}

// NewFactory 返回直连 DAV 的适配器工厂（注册到 adapterreg 的 "https" scheme）。
func NewFactory(deps Deps) synctypes.AdapterFactory { return &factory{deps: deps} }

type factory struct{ deps Deps }

// Open 打开链路对应的适配器。凭据缺失 / 端点非法一律不回显端点。
func (f *factory) Open(ctx context.Context, link synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	switch link.Kind {
	case synctypes.KindCalendar, synctypes.KindContacts:
	default:
		return nil, engine.ErrNoAdapter
	}
	cred, err := f.loadCredentials(ctx, link)
	if err != nil {
		return nil, err
	}
	base, err := davsource.ParseCollectionURL(link.Endpoint, cred.Username, cred.Password)
	if err != nil {
		return nil, aerr(synctypes.ErrSourceForbidden, errBadHref)
	}
	hc := f.deps.HTTP
	if hc == nil {
		hc = davsource.SafeHTTPClient()
	}
	c := newConn(hc, base, cred.Username, cred.Password, f.deps.Timeout)
	if link.Kind == synctypes.KindContacts {
		return newCardDAV(c, link), nil // 通讯录（CardDAV，附录 C·T7）
	}
	return newCalDAV(c, link, f.deps.Salt), nil
}

func (f *factory) loadCredentials(ctx context.Context, link synctypes.LinkRef) (Credentials, error) {
	if f.deps.Credentials != nil {
		return f.deps.Credentials(ctx, link)
	}
	if f.deps.Pool == nil || f.deps.Secrets == nil {
		return Credentials{}, engine.ErrNoAdapter
	}
	tx, err := f.deps.Pool.MailboxTx(ctx, link.Owner.TenantID, link.Owner.MailboxID)
	if err != nil {
		return Credentials{}, aerr(synctypes.ErrTemporary, errNetwork)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var sealed string
	err = tx.QueryRow(ctx, `SELECT credentials FROM workspace.dav_sources
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL`,
		link.SourceID, link.Owner.TenantID, link.Owner.MailboxID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) || sealed == "" {
		return Credentials{}, aerr(synctypes.ErrAuthFailed, nil) // 链路已撤销：凭据已被擦除
	}
	if err != nil {
		return Credentials{}, aerr(synctypes.ErrTemporary, errNetwork)
	}
	raw, err := f.deps.Secrets.DecryptString(sealed)
	if err != nil {
		return Credentials{}, aerr(synctypes.ErrAuthFailed, nil)
	}
	var cred Credentials
	if json.Unmarshal([]byte(raw), &cred) != nil {
		return Credentials{}, aerr(synctypes.ErrAuthFailed, nil)
	}
	return cred, nil
}
