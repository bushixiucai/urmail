package declarative

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.uber.org/zap"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

// 声明式提醒（EX-27）。
//
// 提醒没有任何可执行内容，也没有独立的持久化：
//   - 调度（Scheduler）：核心定时扫描「日期字段落在近期窗口内」的记录，为每个（提醒、记录、日期值、收件人）
//     经 core:jobs@1 排一个任务，幂等键由这四项哈希而成，所以重复扫描不会重复排队。
//   - 执行（ReminderRunner，经 JobExecutor 接入任务调度器）：到点时**重新**核对一切——应用仍启用且已获批、
//     收件人仍被授权（AuthorizeJob 已按原邮箱主体复核）、记录仍存在且对收件人可见（用收件人身份读取，RLS 判定）、
//     日期没有被改动——任何一项不成立就静默放弃。因此删除记录、改期、停用应用、撤销授权、移出受众
//     都无需「找到并取消」已排队的任务，旧任务到点后自然作废（改期会因日期值不同而排出新任务）。
//
// 时区：date 字段的到期时刻是「当天 09:00（收件成员的时区）」，date-time 字段取其绝对时刻；
// 成员时区取自其日历（mailbox_calendars.timezone），缺省回落到租户业务时区，再回落到 UTC。

// 调度参数。
const (
	// ReminderExport 是提醒任务的处理器名。
	ReminderExport = "reminder"
	// 默认扫描周期与时间窗。
	defaultScanEvery = 5 * time.Minute
	// catchUp 是「错过的提醒」最多补发多久（网关停机恢复后）。
	reminderCatchUp = time.Hour
	// maxRecordsPerScan 是每页记录数，maxRecipientsPerRecord 是每条记录的收件人上限（超出部分被截断，不放大）。
	maxRecordsPerScan = 500
	// maxScanPages 限制一次扫描里对同一提醒翻页的次数（每页 maxRecordsPerScan 条）：窗口内的记录会被翻完，
	// 但一个提醒的单次扫描工作量仍有上界（防止恶意灌入海量记录拖垮调度器）。
	maxScanPages           = 20
	maxRecipientsPerRecord = 50
	// staleAfterDue 是到期之后还允许送达的最长时间（超过则视为过期，静默放弃）。
	staleAfterDue = time.Hour
	// dateRemindHour 是 date 字段在成员时区的提醒基准时刻（时）。
	dateRemindHour = 9
	maxTitleRunes  = 200
	// dateSlack 覆盖 date 字段因时区造成的最大偏移（UTC±14h 加基准 9 点）。
	dateSlack = 26 * time.Hour
)

// ReminderPayload 是排队任务的载荷（只含定位信息，不含记录内容）。
type ReminderPayload struct {
	Reminder   string `json:"reminder"`
	Collection string `json:"collection"`
	RecordID   string `json:"record_id"`
	// Due 是排队时记录上的日期字段原始值；执行时与记录当前值比对，不一致即视为已改期。
	Due string `json:"due"`
}

// ---------------------------------------------------------------------------
// 时间计算（纯函数）
// ---------------------------------------------------------------------------

// ParseDue 把日期字段的原始值换算成到期时刻。date（YYYY-MM-DD）取成员时区当天 dateRemindHour 点。
func ParseDue(raw string, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if len(raw) == len("2006-01-02") {
		d, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return time.Time{}, false
		}
		return time.Date(d.Year(), d.Month(), d.Day(), dateRemindHour, 0, 0, 0, loc).UTC(), true
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// LoadLocation 解析 IANA 时区名；无效或为空回落到 UTC。
func LoadLocation(name string) *time.Location {
	if name = strings.TrimSpace(name); name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.UTC
}

// FireTime 是提醒应该发出的时刻：到期时刻提前 lead。
func FireTime(due time.Time, leadMinutes int) time.Time {
	return due.Add(-time.Duration(leadMinutes) * time.Minute)
}

// ReminderKey 是（提醒, 记录, 日期值, 收件人）的幂等键：同一提醒不会为同一记录同一日期值向同一成员重复排队。
func ReminderKey(appID, reminderID, recordID, due string, mailboxID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", appID, reminderID, recordID, due, mailboxID)))
	return "rem:" + hex.EncodeToString(sum[:16])
}

// RenderTitle 按 title_template 渲染标题：只替换 {字段名}，字段取自记录顶层的标量值；
// 控制字符被剔除，长度受限。模板本身来自已批准的清单，值来自记录（不可信内容，仅作为纯文本参数传给前端渲染）。
func RenderTitle(tpl string, data map[string]any) string {
	var b strings.Builder
	rest := tpl
	for {
		i := strings.IndexByte(rest, '{')
		if i < 0 {
			b.WriteString(rest)
			break
		}
		j := strings.IndexByte(rest[i:], '}')
		if j < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:i])
		b.WriteString(scalarText(data[rest[i+1:i+j]]))
		rest = rest[i+j+1:]
	}
	return sanitizeText(b.String(), maxTitleRunes)
}

func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", x), "0"), ".")
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	return ""
}

func sanitizeText(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError { // Cf：双向覆盖等不可见格式字符
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		s = string([]rune(s)[:maxRunes])
	}
	return s
}

// ---------------------------------------------------------------------------
// 调度器
// ---------------------------------------------------------------------------

// AppLister 列出应用（*plugin.PGStore 满足）。
type AppLister interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
}

// DueScanner 是集合服务的平台扫描子集（*collectionsvc.Service 满足）。
type DueScanner interface {
	ListAppTenants(ctx context.Context, appID string) ([]int64, error)
	ScanDuePage(ctx context.Context, tenantID int64, appID, collection, dateField, from, to, cursor string, limit int) ([]collectionsvc.DueRecord, string, error)
}

// JobEnqueuer 是 core:jobs@1 的入队接口（*appext.JobService 满足）。
type JobEnqueuer interface {
	Enqueue(ctx context.Context, p appext.Principal, req appext.EnqueueRequest) (appext.JobView, bool, error)
}

// RecipientDirectory 解析提醒收件人与时区（PGDirectory 实现）。
type RecipientDirectory interface {
	// Recipients 返回应收到该记录提醒的候选邮箱（上限 limit）。候选只是「可能可见」的超集：
	// 真正发出前由执行阶段用该成员身份读取记录（RLS）再次判定。
	Recipients(ctx context.Context, tenantID int64, rec collectionsvc.DueRecord, notify string, limit int) ([]int64, error)
	MemberTimezone(ctx context.Context, tenantID, mailboxID int64) (string, error)
}

// Scheduler 周期性扫描即将到点的提醒并排队。多个网关实例并行运行是安全的（幂等键去重）。
type Scheduler struct {
	Apps      AppLister
	Scanner   DueScanner
	Jobs      JobEnqueuer
	Directory RecipientDirectory
	Logger    *zap.Logger
	Now       func() time.Time
	// Every 是扫描周期（默认 5 分钟）；本轮只排「提醒时刻落在未来 2×Every 内（或最近 1 小时内已错过）」的任务，
	// 因此排队量与扫描周期成正比，不会一次性占满应用的任务配额。
	Every time.Duration
	// Paused 返回 true 时本轮不扫描（备份恢复隔离期）。
	Paused func() bool
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Scheduler) logger() *zap.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return zap.NewNop()
}

func (s *Scheduler) every() time.Duration {
	if s.Every > 0 {
		return s.Every
	}
	return defaultScanEvery
}

// Run 循环扫描直到 ctx 结束。
func (s *Scheduler) Run(ctx context.Context) {
	tick := time.NewTicker(s.every())
	defer tick.Stop()
	for ctx.Err() == nil {
		if s.Paused == nil || !s.Paused() {
			if n, err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				s.logger().Warn("declarative reminder scan failed", zap.Error(err))
			} else if n > 0 {
				s.logger().Debug("declarative reminders scheduled", zap.Int("jobs", n))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Tick 执行一轮扫描，返回新排队的任务数。
func (s *Scheduler) Tick(ctx context.Context) (int, error) {
	apps, err := s.Apps.ListPlugins(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var firstErr error
	for _, rec := range apps {
		if !IsActive(rec) || len(rec.Manifest.Reminders) == 0 {
			continue
		}
		n, err := s.scanApp(ctx, rec)
		total += n
		if err != nil {
			s.logger().Warn("declarative reminder scan failed for app", zap.String("app", rec.ID), zap.Error(err))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return total, firstErr
}

type dateKind int

const (
	kindDateTime dateKind = iota
	kindDate
)

// dateFieldKinds 解析清单的集合声明，返回 (集合.字段) → 日期格式。
func dateFieldKinds(m plugin.Manifest) (map[string]dateKind, error) {
	parsed, err := dc.ParseDeclarations(m.Collections)
	if err != nil {
		return nil, err
	}
	out := map[string]dateKind{}
	for _, c := range parsed {
		for name, node := range c.Schema.Root.Props {
			switch node.Format {
			case dc.FormatDate:
				out[c.Name+"."+name] = kindDate
			case dc.FormatDateTime:
				out[c.Name+"."+name] = kindDateTime
			}
		}
	}
	return out, nil
}

func (s *Scheduler) scanApp(ctx context.Context, rec plugin.PluginRecord) (int, error) {
	kinds, err := dateFieldKinds(rec.Manifest)
	if err != nil {
		return 0, err
	}
	tenants, err := s.Scanner.ListAppTenants(ctx, rec.ID)
	if err != nil {
		return 0, err
	}
	now := s.now()
	horizon := 2 * s.every()
	enqueued := 0
	tzCache := map[int64]*time.Location{}
	for _, tenant := range tenants {
		for _, rem := range rec.Manifest.Reminders {
			lead, ok := plugin.ParseReminderLead(rem.Lead)
			kind, known := kinds[rem.Collection+"."+rem.DateField]
			if !ok || !known {
				continue
			}
			leadDur := time.Duration(lead) * time.Minute
			// 到期时刻落在 [now+lead-catchUp, now+lead+horizon) 的记录，其提醒时刻落在 [now-catchUp, now+horizon)。
			dueFrom, dueTo := now.Add(leadDur-reminderCatchUp), now.Add(leadDur+horizon)
			from, to := formatBound(dueFrom, dueTo, kind)
			cursor := ""
			for page := 0; page < maxScanPages; page++ {
				records, next, err := s.Scanner.ScanDuePage(ctx, tenant, rec.ID, rem.Collection, rem.DateField, from, to, cursor, maxRecordsPerScan)
				if err != nil {
					return enqueued, err
				}
				if next != "" && page == maxScanPages-1 {
					s.logger().Warn("declarative reminder scan truncated", zap.String("app", rec.ID), zap.String("reminder", rem.ID))
				}
				recipientCache := map[string][]int64{}
				for _, dr := range records {
					ckey := fmt.Sprintf("%s|%d|%v", dr.Visibility, dr.OwnerMailboxID, dr.Scope)
					ids, cached := recipientCache[ckey]
					if !cached {
						ids, err = s.Directory.Recipients(ctx, tenant, dr, rem.Notify, maxRecipientsPerRecord)
						if err != nil {
							return enqueued, err
						}
						recipientCache[ckey] = ids
					}
					for _, mbx := range ids {
						loc, ok := tzCache[mbx]
						if !ok {
							name, _ := s.Directory.MemberTimezone(ctx, tenant, mbx)
							loc = LoadLocation(name)
							tzCache[mbx] = loc
						}
						dueAt, valid := ParseDue(dr.Due, loc)
						if !valid {
							continue
						}
						fireAt := FireTime(dueAt, lead)
						if fireAt.Before(now.Add(-reminderCatchUp)) || !fireAt.Before(now.Add(horizon)) {
							continue
						}
						payload, _ := json.Marshal(ReminderPayload{Reminder: rem.ID, Collection: rem.Collection, RecordID: dr.ID, Due: dr.Due})
						_, created, err := s.Jobs.Enqueue(ctx, appext.Principal{PluginID: rec.ID, TenantID: tenant, MailboxID: mbx}, appext.EnqueueRequest{
							At:             fireAt.Format(time.RFC3339),
							Export:         ReminderExport,
							Payload:        payload,
							IdempotencyKey: ReminderKey(rec.ID, rem.ID, dr.ID, dr.Due, mbx),
							Scopes:         []string{"collections:read"},
						})
						if err != nil {
							var ae *appext.Error
							if errors.As(err, &ae) {
								switch ae.Code {
								case appext.CodeAccessDenied: // 该成员未启用 / 未授权：不提醒，不算错误
									continue
								case appext.CodeQuotaExceeded: // 应用任务配额已满：本应用本轮到此为止，下轮继续
									return enqueued, nil
								}
							}
							return enqueued, err
						}
						if created {
							enqueued++
						}
					}
				}
				if next == "" {
					break
				}
				cursor = next
			}
		}
	}
	return enqueued, nil
}

// formatBound 把到期时刻窗口换算为字段格式对应的查询边界。date 字段放宽到 ±dateSlack 并取整天，
// 精确判定留给逐收件人的时区换算。
func formatBound(from, to time.Time, kind dateKind) (string, string) {
	if kind == kindDate {
		f := from.Add(-dateSlack).UTC().Truncate(24 * time.Hour)
		t := to.Add(dateSlack).UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		return f.Format("2006-01-02"), t.Format("2006-01-02")
	}
	return from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)
}

// ---------------------------------------------------------------------------
// 执行器
// ---------------------------------------------------------------------------

// ReminderRunner 执行一个到点的提醒任务。
type ReminderRunner struct {
	Plugins     PluginSource
	Collections Collections
	Notifier    Notifier
	Directory   Directory
	Now         func() time.Time
}

func (r *ReminderRunner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func outcomeOK() appext.Outcome { return appext.Outcome{Kind: appext.OutcomeSuccess} }
func outcomePermanent(code, msg string) appext.Outcome {
	return appext.Outcome{Kind: appext.OutcomePermanent, Code: code, Msg: msg}
}
func outcomeRetry(code, msg string) appext.Outcome {
	return appext.Outcome{Kind: appext.OutcomeRetry, Code: code, Msg: msg}
}

// Run 执行任务。「放弃」（记录已删除 / 已改期 / 不再可见 / 已过期）以成功结束——对调用方而言任务已处理完毕。
func (r *ReminderRunner) Run(ctx context.Context, appID string, req plugingo.JobRequest) appext.Outcome {
	if req.Export != ReminderExport || req.MailboxID <= 0 || req.TenantID <= 0 {
		return outcomePermanent(appext.CodeExportMissing, "unknown declarative job")
	}
	rec, err := r.Plugins.GetPlugin(ctx, appID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			return outcomePermanent(appext.CodeNotFound, "application not found")
		}
		return outcomeRetry(appext.CodeInternal, "application lookup failed")
	}
	if !IsActive(rec) {
		return appext.Outcome{Kind: appext.OutcomeDefer, Code: appext.CodeAccessDenied, Msg: "application is not active"}
	}
	var pl ReminderPayload
	if json.Unmarshal(req.Payload, &pl) != nil {
		return outcomePermanent(appext.CodePayloadInvalid, "invalid reminder payload")
	}
	rem, ok := rec.Manifest.FindReminder(pl.Reminder)
	if !ok || rem.Collection != pl.Collection {
		return outcomeOK() // 提醒已从清单移除：作废
	}
	lead, ok := plugin.ParseReminderLead(rem.Lead)
	if !ok {
		return outcomePermanent(appext.CodePayloadInvalid, "invalid reminder lead")
	}
	// 用收件人自己的身份读取记录：RLS 同时判定应用是否仍对其启用与记录是否仍对其可见。
	record, gerr := r.Collections.Get(ctx, collectionsvc.Caller{TenantID: req.TenantID, AppID: appID, MailboxID: req.MailboxID}, rem.Collection, pl.RecordID)
	if gerr != nil {
		var ce *dc.Error
		if errors.As(gerr, &ce) && ce != nil && ce.Code != dc.CodeUnavailable && ce.Code != dc.CodeForbidden {
			return outcomeOK() // 已删除 / 不可见 / 集合已退役
		}
		if errors.As(gerr, &ce) && ce != nil && ce.Code == dc.CodeForbidden {
			return outcomePermanent(appext.CodeAccessDenied, "recipient is not allowed to read the record")
		}
		return outcomeRetry(appext.CodeInternal, "record lookup failed")
	}
	var data map[string]any
	_ = json.Unmarshal(record.Data, &data)
	if cur, _ := data[rem.DateField].(string); cur != pl.Due {
		return outcomeOK() // 已改期（新日期会由调度器排出新任务）或日期被清除
	}
	tzName := ""
	if r.Directory != nil {
		tzName, _ = r.Directory.MemberTimezone(ctx, req.TenantID, req.MailboxID)
	}
	loc := LoadLocation(tzName)
	dueAt, ok := ParseDue(pl.Due, loc)
	if !ok {
		return outcomeOK()
	}
	now := r.now()
	fireAt := FireTime(dueAt, lead)
	if now.Before(fireAt.Add(-time.Minute)) {
		return appext.Outcome{Kind: appext.OutcomeDefer, Code: "NOT_DUE", Msg: "reminder is not due yet"}
	}
	if now.After(dueAt.Add(staleAfterDue)) {
		return outcomeOK() // 到期已过一段时间：不再提醒
	}
	dueText := dueAt.In(loc).Format("2006-01-02 15:04")
	if len(pl.Due) == len("2006-01-02") {
		dueText = pl.Due
	}
	params, _ := json.Marshal(map[string]string{
		"title": RenderTitle(rem.TitleTemplate, data),
		"app":   sanitizeText(rec.Manifest.Name, 80),
		"due":   dueText,
	})
	expires := dueAt.Add(24 * time.Hour)
	_, nerr := r.Notifier.CreateFromDeclarativeApp(ctx, appID, req.TenantID, req.MailboxID, workspace.NewNotification{
		TypeID:    plugin.ReminderNotificationType(rem),
		EventKey:  ReminderKey(appID, rem.ID, pl.RecordID, pl.Due, req.MailboxID),
		TitleKey:  "workspace.notifications.app_reminder",
		BodyKey:   "workspace.notifications.app_reminder_body",
		Params:    params,
		ExpiresAt: &expires,
		Link:      "/workspace/apps/" + appID,
	})
	switch {
	case nerr == nil:
		return outcomeOK()
	case errors.Is(nerr, workspace.ErrForbidden):
		return outcomePermanent(appext.CodeAccessDenied, "notification is not allowed")
	case errors.Is(nerr, workspace.ErrInvalidInput):
		return outcomePermanent(appext.CodePayloadInvalid, "notification is invalid")
	}
	return outcomeRetry(appext.CodeInternal, "notification creation failed")
}

// JobExecutor 是任务调度器的执行器：声明式应用（local.*）的任务由核心直接执行，其余转交 wasm 宿主。
type JobExecutor struct {
	// Fallback 执行非声明式应用的任务（*appext.HostClient）。
	Fallback appext.JobExecutor
	Runner   *ReminderRunner
}

var _ appext.JobExecutor = (*JobExecutor)(nil)

// RunJob implements appext.JobExecutor。
func (e *JobExecutor) RunJob(ctx context.Context, pluginID string, req plugingo.JobRequest, timeout time.Duration) appext.Outcome {
	if !plugin.IsLocalAppID(pluginID) {
		if e.Fallback == nil {
			return appext.Outcome{Kind: appext.OutcomeDefer, Code: appext.CodeHostUnavailable, Msg: "plugin host is not configured"}
		}
		return e.Fallback.RunJob(ctx, pluginID, req, timeout)
	}
	if e.Runner == nil {
		return appext.Outcome{Kind: appext.OutcomeDefer, Code: appext.CodeHostUnavailable, Msg: "declarative runner is not configured"}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return e.Runner.Run(ctx, pluginID, req)
}
