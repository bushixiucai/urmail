package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// ProviderCaller 经插件宿主调用应用声明的导出（plugin.ProviderClient 实现）。
type ProviderCaller interface {
	Call(ctx context.Context, pluginID string, input plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

// Service 聚合管线的依赖，并提供各阶段的处理器。
type Service struct {
	Pool      *pgxpool.Pool
	Tasks     *TaskStore
	Settings  SettingsStore
	Auth      *Authorizer
	Providers ProviderCaller
	Mail      MailAccess
	// AdminAuthz verifies that the requester recorded on an archive export still
	// holds archive:content (all-domains) or super_admin. Wired in NewRuntimeService.
	AdminAuthz func(ctx context.Context, requestedBy string) error
	Logger     *zap.Logger
	Now        func() time.Time
}

// NewService 用连接池装配默认的存储实现；Auth / Providers / Mail 由调用方注入。
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{Pool: pool, Tasks: &TaskStore{Pool: pool}, Settings: &PGSettingsStore{Pool: pool}}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logger() *zap.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return zap.NewNop()
}

// Worker 返回装配好全部任务处理器的 worker。
func (s *Service) Worker(paused func() bool) *Worker {
	return &Worker{
		Store: s.Tasks,
		Handlers: map[string]TaskHandler{
			KindAfterStore:     &AfterStoreHandler{S: s},
			KindRuleEval:       &RuleEvalHandler{S: s},
			KindRuleAction:     &RuleActionHandler{S: s},
			KindAttachmentScan: &ScanHandler{S: s},
		},
		Logger: s.Logger, Now: s.Now, Paused: paused,
	}
}

// callProvider 调用应用的 Provider 导出并把结果归类成 TaskError（nil 表示成功）。
// timeoutMS > 0 时只会缩短契约默认超时，不会放宽。
func (s *Service) callProvider(ctx context.Context, pluginID string, timeoutMS int, in plugingo.ProviderRequest) (json.RawMessage, error) {
	if s.Providers == nil {
		return nil, &TaskError{Code: CodeHostError, Err: errors.New("provider host is not configured")}
	}
	if timeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
		defer cancel()
	}
	resp, err := s.Providers.Call(ctx, pluginID, in)
	if err != nil {
		code := CodeHostError
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			code = CodeTimeout
		}
		return nil, &TaskError{Code: code, Err: err}
	}
	if !resp.OK {
		te := &TaskError{Code: CodeAppError}
		var res struct {
			Retry *bool `json:"retry"`
		}
		if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &res) == nil && res.Retry != nil && !*res.Retry {
			te.Permanent = true
		}
		return nil, te
	}
	return resp.Data, nil
}

// budgetDefer 在应用超过每分钟 / 每日预算时返回顺延错误（不消耗重试次数）。
func (s *Service) budgetDefer(ctx context.Context, g Grant, kind string) error {
	now := s.now()
	if n, err := s.Tasks.StartedSince(ctx, g.Record.ID, kind, now.Add(-time.Minute)); err == nil && n > g.Settings.MaxPerMinute {
		return &TaskError{Code: CodeBudget, DeferFor: 10 * time.Second}
	}
	if n, err := s.Tasks.StartedSince(ctx, g.Record.ID, kind, now.Add(-24*time.Hour)); err == nil && n > g.Settings.DailyBudget {
		return &TaskError{Code: CodeBudget, DeferFor: 10 * time.Minute}
	}
	return nil
}

// cancelUnauthorized 把授权失败转换成「取消任务」：授权被撤销不算失败，也不进死信。
func cancelUnauthorized(err error) error {
	if errors.Is(err, ErrNotAuthorized) {
		return &TaskError{Code: CodeNotAuthorized, Cancel: true}
	}
	return err
}

// RuntimeConfig 是装配生产 Service 所需的外部依赖。
type RuntimeConfig struct {
	// HostURL / ControlSecret 指向插件宿主（Provider RPC）。
	HostURL       string
	ControlSecret string
	// Mail 打开邮箱会话（IMAP master 登录）；为空时需要邮箱访问的阶段会以 mail_access 失败重试。
	Mail   MailAccess
	Logger *zap.Logger
}

// NewRuntimeService 用生产实现装配 Service：PostgreSQL 存储、应用记录 / 启用范围复核、Provider RPC 客户端。
func NewRuntimeService(pool *pgxpool.Pool, cfg RuntimeConfig) *Service {
	s := NewService(pool)
	s.Auth = &Authorizer{Plugins: plugin.NewPGStore(pool), Access: plugin.NewPGWorkspaceAccessStore(pool), Settings: s.Settings}
	s.Providers = plugin.ProviderClient{BaseURL: cfg.HostURL, ControlSecret: cfg.ControlSecret}
	s.Mail = cfg.Mail
	s.AdminAuthz = CheckArchiveExportAdmin(pool)
	s.Logger = cfg.Logger
	return s
}

// CheckArchiveExportAdmin verifies that requestedBy ("admin:<userID>") is an active
// admin with super_admin or all-domain archive:content permission.
func CheckArchiveExportAdmin(pool *pgxpool.Pool) func(ctx context.Context, requestedBy string) error {
	return func(ctx context.Context, requestedBy string) error {
		if pool == nil {
			return ErrNotAuthorized
		}
		rawID, ok := strings.CutPrefix(strings.TrimSpace(requestedBy), "admin:")
		if !ok {
			return fmt.Errorf("%w: invalid archive export requester", ErrNotAuthorized)
		}
		userID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || userID <= 0 {
			return fmt.Errorf("%w: invalid archive export requester", ErrNotAuthorized)
		}
		var allowed bool
		err = pool.QueryRow(ctx, `
			SELECT (ap.is_super_admin OR (ap.domain_scope = 'all' AND $2 = ANY(ap.permissions)))
			FROM identity.admin_profiles ap
			JOIN public.users u ON u.id = ap.user_id
			WHERE ap.user_id = $1 AND u.status = 'active'`, userID, rbac.PermArchiveContent).Scan(&allowed)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !allowed) {
			return fmt.Errorf("%w: requester lacks archive:content permission", ErrNotAuthorized)
		}
		if err != nil {
			return err
		}
		return nil
	}
}

// Enqueuer 返回到达入队器（交给 watcher）。
func (s *Service) Enqueuer() *Enqueuer {
	return &Enqueuer{Tasks: s.Tasks, Settings: s.Settings, Auth: s.Auth, Logger: s.Logger}
}
