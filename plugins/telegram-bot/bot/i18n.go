package bot

import (
	"fmt"
	"strings"
)

// NormalizeLocale returns "en" for English locales and "zh-CN" otherwise (default).
func NormalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if strings.HasPrefix(l, "en") {
		return "en"
	}
	return "zh-CN"
}

func isEN(locale string) bool {
	return NormalizeLocale(locale) == "en"
}

type i18nBundle struct {
	NewEmailTitle         string
	LabelTo               string
	LabelFrom             string
	LabelSubject          string
	LabelFolder           string
	LabelAttachments      string
	LabelAISummary        string
	AISummaryQuotaExceed  string
	AISummaryFailed       string
	AISummaryDisabled     string
	ReadDisabled          string
	ReadFailed            string
	SendDisabled          string
	BtnAISummary          string
	BtnRead               string
	BtnReply              string
	BtnMarkRead           string
	BtnArchive            string
	BtnStar               string
	BtnSpam               string
	BtnApprove            string
	BtnDeny               string
	LoginAnomalyTitle     string
	LoginChallengeTitle   string
	LabelAccount          string
	LabelIP               string
	LabelLocation         string
	LabelDevice           string
	LabelAttempts         string
	LabelReason           string
	UnknownValue          string
	TenantDNSAlert        string
	TenantQuotaAlert      string
	TenantBounceAlert     string
	PlatformBackupAlert   string
	LabelDomain           string
	LabelRecord           string
	LabelError            string
	LabelResource         string
	LabelUsage            string
	LabelRate             string
	LabelTarget           string
	HelpText              string
	BindUsage             string
	BindFailed            string
	BindPanelSuccess      string
	BindMailboxSuccess    string
	UnbindSuccess         string
	UnbindNone            string
	UnbindFailed          string
	MailboxesEmpty        string
	MailboxesHeader       string
	MailboxDefaultTag     string
	MailboxNotifyOff      string
	UseUsage              string
	UseSuccess            string
	UseFailed             string
	CancelSuccess         string
	CancelNone            string
	OpsUnauthorized       string
	OpsStatusHeader       string
	OpsQueueDepth         string
	OpsLastBackup         string
	OpsServices           string
	OpsFailed             string
	ComposeUsage          string
	SendFailed            string
	SendSuccess           string
	ReplyPrompt           string
	ReplySent             string
	ReplyFailed           string
	UnknownCommand        string
	BindRequired          string
	InvalidAction         string
	ActionMarkedRead      string
	ActionArchived        string
	ActionSpam            string
	ActionStarred         string
	ActionFailed          string
	AuthApproved          string
	AuthDenied            string
	AuthFailed            string
	FetchingSummary       string
	FetchingMessage       string
}

var bundleZH = i18nBundle{
	NewEmailTitle:        "📩 新邮件通知",
	LabelTo:              "收件人",
	LabelFrom:            "发件人",
	LabelSubject:         "主题",
	LabelFolder:          "文件夹",
	LabelAttachments:     "📎 %d 个附件",
	LabelAISummary:       "🤖 AI 摘要",
	AISummaryQuotaExceed: "🤖 AI 摘要：不可用（AI 配额已耗尽）",
	AISummaryFailed:      "AI 摘要生成失败：%s",
	AISummaryDisabled:    "租户策略不允许发送 AI 摘要（当前策略为 notify_only）。",
	ReadDisabled:         "租户策略不允许查看邮件正文（需要 full_body 或 allow_send）。",
	ReadFailed:           "读取邮件失败：%s",
	SendDisabled:         "租户策略不允许从 Telegram 回复或发送邮件（需要 allow_send）。",
	BtnAISummary:         "🤖 AI 摘要",
	BtnRead:              "📖 查看正文",
	BtnReply:             "↩️ 回复",
	BtnMarkRead:          "✓ 已读",
	BtnArchive:           "📥 归档",
	BtnStar:              "⭐ 星标",
	BtnSpam:              "🚫 垃圾",
	BtnApprove:           "✅ 批准登录",
	BtnDeny:              "❌ 拒绝登录",
	LoginAnomalyTitle:    "⚠️ 安全告警：异常登录尝试",
	LoginChallengeTitle:  "🔐 登录二次确认请求",
	LabelAccount:         "账号",
	LabelIP:              "IP",
	LabelLocation:        "位置",
	LabelDevice:          "设备",
	LabelAttempts:        "尝试次数",
	LabelReason:          "原因",
	UnknownValue:         "未知",
	TenantDNSAlert:       "🚨 租户告警：DNS 记录异常",
	TenantQuotaAlert:     "⚠️ 租户告警：配额预警",
	TenantBounceAlert:    "📉 租户告警：退信率过高",
	PlatformBackupAlert:  "🚨 平台运维告警：备份失败",
	LabelDomain:          "域名",
	LabelRecord:          "记录类型",
	LabelError:           "错误",
	LabelResource:        "资源",
	LabelUsage:           "使用率",
	LabelRate:            "退信率",
	LabelTarget:          "目标",
	HelpText: "urMail.cn Telegram 机器人\n" +
		"/bind <令牌> - 绑定邮箱或面板账号\n" +
		"/mailboxes - 查看已绑定的邮箱列表\n" +
		"/use <邮箱> - 切换当前默认邮箱\n" +
		"/unbind [邮箱|panel|all] - 解除绑定\n" +
		"/compose <收件人> | <主题> | <正文> - 发送新邮件\n" +
		"/cancel - 取消当前对话式回复\n" +
		"/ops - 查看平台运维状态（仅运维群/管理员）\n" +
		"/help - 显示此帮助信息",
	BindUsage:          "用法：/bind <绑定令牌>",
	BindFailed:         "绑定失败：%s",
	BindPanelSuccess:   "✅ 面板账号已成功绑定到当前 Telegram 会话（用于登录确认与告警通知）。",
	BindMailboxSuccess: "✅ 邮箱 %s 已成功绑定到当前 Telegram 会话。",
	UnbindSuccess:      "✅ 已解除绑定（共移除 %d 条绑定）。",
	UnbindNone:         "当前会话没有匹配的绑定记录。",
	UnbindFailed:       "解绑失败：%s",
	MailboxesEmpty:     "当前尚未绑定任何邮箱。请在网页端生成绑定链接或使用 /bind <令牌>。",
	MailboxesHeader:    "📬 已绑定的邮箱列表：",
	MailboxDefaultTag:  " [默认]",
	MailboxNotifyOff:   "（已静音）",
	UseUsage:           "用法：/use <邮箱地址>",
	UseSuccess:         "✅ 已将默认邮箱切换为 %s。",
	UseFailed:          "切换邮箱失败：%s",
	CancelSuccess:      "✅ 已取消当前回复会话。",
	CancelNone:         "当前没有进行中的回复会话。",
	OpsUnauthorized:    "⛔ 无权限：仅平台运维会话可查询运维状态。",
	OpsStatusHeader:    "📊 平台运维状态",
	OpsQueueDepth:      "邮件队列深度：%d（延迟队列：%d）",
	OpsLastBackup:      "最近备份状态：%s",
	OpsServices:        "服务健康状态：",
	OpsFailed:          "查询运维状态失败：%s",
	ComposeUsage:       "用法：/compose <收件人> | <主题> | <正文>",
	SendFailed:         "发送邮件失败：%s",
	SendSuccess:        "✅ 邮件已发送（ID：%s）。",
	ReplyPrompt:        "↩️ 正在回复 %s（主题：%s）。\n请直接发送您的回复内容，或发送 /cancel 取消。",
	ReplySent:          "✅ 回复已发送（ID：%s）。",
	ReplyFailed:        "发送回复失败：%s",
	UnknownCommand:     "未知命令，请发送 /help 查看可用命令。",
	BindRequired:       "请先绑定邮箱或面板账号（使用 /bind <令牌>）。",
	InvalidAction:      "无效操作",
	ActionMarkedRead:   "已标记为已读",
	ActionArchived:     "已归档",
	ActionSpam:         "已举报为垃圾邮件",
	ActionStarred:      "已添加星标",
	ActionFailed:       "操作失败：%s",
	AuthApproved:       "✅ 已批准登录请求",
	AuthDenied:         "❌ 已拒绝登录请求",
	AuthFailed:         "处理失败：%s",
	FetchingSummary:    "正在生成 AI 摘要…",
	FetchingMessage:    "正在读取邮件正文…",
}

var bundleEN = i18nBundle{
	NewEmailTitle:        "📩 New Email",
	LabelTo:              "To",
	LabelFrom:            "From",
	LabelSubject:         "Subject",
	LabelFolder:          "Folder",
	LabelAttachments:     "📎 %d attachments",
	LabelAISummary:       "🤖 AI Summary",
	AISummaryQuotaExceed: "🤖 AI Summary: unavailable (quota exceeded)",
	AISummaryFailed:      "AI summary failed: %s",
	AISummaryDisabled:    "Denied by tenant policy: AI summaries are disabled under notify_only.",
	ReadDisabled:         "Denied by tenant policy: reading message body requires full_body or allow_send.",
	ReadFailed:           "Failed to read message: %s",
	SendDisabled:         "Denied by tenant policy: sending/replying requires allow_send.",
	BtnAISummary:         "🤖 AI Summary",
	BtnRead:              "📖 Read",
	BtnReply:             "↩️ Reply",
	BtnMarkRead:          "✓ Read",
	BtnArchive:           "📥 Archive",
	BtnStar:              "⭐ Star",
	BtnSpam:              "🚫 Spam",
	BtnApprove:           "✅ Approve",
	BtnDeny:              "❌ Deny",
	LoginAnomalyTitle:    "⚠️ Security Alert: Anomalous Login Activity",
	LoginChallengeTitle:  "🔐 Login Confirmation Required",
	LabelAccount:         "Account",
	LabelIP:              "IP",
	LabelLocation:        "Location",
	LabelDevice:          "Device",
	LabelAttempts:        "Attempts",
	LabelReason:          "Reason",
	UnknownValue:         "unknown",
	TenantDNSAlert:       "🚨 Tenant Alert: DNS Error",
	TenantQuotaAlert:     "⚠️ Tenant Alert: Quota Warning",
	TenantBounceAlert:    "📉 Tenant Alert: High Bounce Rate",
	PlatformBackupAlert:  "🚨 Platform Ops Alert: Backup Failed",
	LabelDomain:          "Domain",
	LabelRecord:          "Record",
	LabelError:           "Error",
	LabelResource:        "Resource",
	LabelUsage:           "Usage",
	LabelRate:            "Rate",
	LabelTarget:          "Target",
	HelpText: "urMail.cn Telegram Bot\n" +
		"/bind <token> - Bind mailbox or panel account\n" +
		"/mailboxes - List bound mailboxes\n" +
		"/use <email> - Switch default mailbox\n" +
		"/unbind [email|panel|all] - Unbind account\n" +
		"/compose <to> | <subject> | <body> - Send new email\n" +
		"/cancel - Cancel active reply session\n" +
		"/ops - Platform status (ops only)\n" +
		"/help - Show this help",
	BindUsage:          "Usage: /bind <token>",
	BindFailed:         "Binding failed: %s",
	BindPanelSuccess:   "✅ Panel account bound to this Telegram chat (for Push 2FA and alerts).",
	BindMailboxSuccess: "✅ Mailbox %s bound to this Telegram chat.",
	UnbindSuccess:      "✅ Unbound (%d binding(s) removed).",
	UnbindNone:         "No matching bindings found for this chat.",
	UnbindFailed:       "Failed to unbind: %s",
	MailboxesEmpty:     "No mailboxes bound yet. Generate a bind link in the web panel or run /bind <token>.",
	MailboxesHeader:    "📬 Bound Mailboxes:",
	MailboxDefaultTag:  " [default]",
	MailboxNotifyOff:   " (muted)",
	UseUsage:           "Usage: /use <email>",
	UseSuccess:         "✅ Default mailbox switched to %s.",
	UseFailed:          "Failed to switch mailbox: %s",
	CancelSuccess:      "✅ Active reply session cancelled.",
	CancelNone:         "No active reply session.",
	OpsUnauthorized:    "⛔ Unauthorized: platform ops access required.",
	OpsStatusHeader:    "📊 Platform Ops Status",
	OpsQueueDepth:      "Queue Depth: %d (Deferred: %d)",
	OpsLastBackup:      "Last Backup: %s",
	OpsServices:        "Services:",
	OpsFailed:          "Failed to query ops status: %s",
	ComposeUsage:       "Usage: /compose <to> | <subject> | <body>",
	SendFailed:         "Send failed: %s",
	SendSuccess:        "✅ Email sent (id: %s).",
	ReplyPrompt:        "↩️ Replying to %s (Subject: %s).\nType your reply message directly, or send /cancel to abort.",
	ReplySent:          "✅ Reply sent (id: %s).",
	ReplyFailed:        "Reply failed: %s",
	UnknownCommand:     "Unknown command. Use /help for available commands.",
	BindRequired:       "Please bind your mailbox or panel account first using /bind <token>.",
	InvalidAction:      "Invalid action",
	ActionMarkedRead:   "Marked as read",
	ActionArchived:     "Archived",
	ActionSpam:         "Reported as spam",
	ActionStarred:      "Starred",
	ActionFailed:       "Failed: %s",
	AuthApproved:       "✅ Login approved",
	AuthDenied:         "❌ Login denied",
	AuthFailed:         "Error: %s",
	FetchingSummary:    "Generating AI summary…",
	FetchingMessage:    "Fetching message…",
}

func msgBundle(locale string) i18nBundle {
	if isEN(locale) {
		return bundleEN
	}
	return bundleZH
}

func formatBytesHuman(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", (n+512)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}
