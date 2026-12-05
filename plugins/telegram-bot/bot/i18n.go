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
	NewEmailTitle        string
	LabelTo              string
	LabelFrom            string
	LabelSubject         string
	LabelFolder          string
	LabelAttachments     string
	LabelAISummary       string
	AISummaryQuotaExceed string
	AISummaryFailed      string
	AISummaryDisabled    string
	ReadDisabled         string
	ReadFailed           string
	SendDisabled         string
	BtnAISummary         string
	BtnRead              string
	BtnReply             string
	BtnMarkRead          string
	BtnArchive           string
	BtnStar              string
	BtnSpam              string
	BtnApprove           string
	BtnDeny              string
	LoginAnomalyTitle    string
	LoginChallengeTitle  string
	LabelAccount         string
	LabelIP              string
	LabelLocation        string
	LabelDevice          string
	LabelAttempts        string
	LabelReason          string
	UnknownValue         string
	TenantDNSAlert       string
	TenantQuotaAlert     string
	TenantBounceAlert    string
	PlatformBackupAlert  string
	LabelDomain          string
	LabelRecord          string
	LabelError           string
	LabelResource        string
	LabelUsage           string
	LabelRate            string
	LabelTarget          string
	HelpText             string
	HelpUnbound          string
	HelpMailbox          string
	HelpPanelOnly        string
	HelpOpsLine          string
	HelpGroupOps         string
	BindUsage            string
	BindFailed           string
	BindPanelSuccess     string
	BindMailboxSuccess   string
	UnbindSuccess        string
	UnbindNone           string
	UnbindFailed         string
	MailboxesEmpty       string
	MailboxesHeader      string
	MailboxDefaultTag    string
	MailboxNotifyOff     string
	UseUsage             string
	UseSuccess           string
	UseFailed            string
	CancelSuccess        string
	CancelNone           string
	OpsUnauthorized      string
	OpsStatusHeader      string
	OpsQueueDepth        string
	OpsLastBackup        string
	OpsServices          string
	OpsFailed            string
	ComposeUsage         string
	SendFailed           string
	SendSuccess          string
	ReplyPrompt          string
	ReplySent            string
	ReplyFailed          string
	UnknownCommand       string
	BindRequired         string
	InvalidAction        string
	ActionMarkedRead     string
	ActionArchived       string
	ActionSpam           string
	ActionStarred        string
	ActionFailed         string
	AuthApproved         string
	AuthDenied           string
	AuthFailed           string
	FetchingSummary      string
	FetchingMessage      string
	PrivateChatOnly      string
	BindPreviewTitle     string
	BindPreviewMailbox   string
	BindPreviewPanel     string
	BindPreviewCapsMail  string
	BindPreviewCapsPanel string
	BindPreviewExpires   string
	BtnConfirmBind       string
	BtnCancelBind        string
	BindCancelled        string
	BindExpiredOrInvalid string
	WelcomeUnbound       string
	WelcomeBound         string
	WelcomePanelBound    string
	BtnOpenMiniApp       string
	BtnOpenMsgMiniApp    string
	BtnInbox             string
	BtnMailboxes         string
	BtnOps               string
	BtnRefresh           string
	BtnPrevPage          string
	BtnNextPage          string
	BtnSetDefault        string
	BtnToggleNotifyOn    string
	BtnToggleNotifyOff   string
	BtnUnbind            string
	BtnConfirmUnbind     string
	InboxHeader          string
	InboxEmpty           string
	InboxUnreadTag       string
	InboxUnreadEmpty     string
	NoSubject            string
	BtnBackMainMenu      string
	BtnMainMenu          string
	BtnUnreadOnly        string
	BtnAllMessages       string
	OpsUpdatedAt         string
	GuideUnbound         string
	GuideBound           string
	BodyTruncatedHint    string
	MenuUpdated          string
	MiniAppLaunchText    string
	BtnComposeMiniApp    string
	MiniAppUnavailable   string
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
	AISummaryDisabled:    "当前安全策略为 notify_only，不允许在 Telegram 中生成 AI 摘要。",
	ReadDisabled:         "当前安全策略不允许在 Telegram 中查看邮件正文（需要 full_body 或 allow_send），可通过 Mini App 安全查看。",
	ReadFailed:           "读取邮件失败：%s",
	SendDisabled:         "当前安全策略不允许在 Telegram 对话中发送邮件（需要 allow_send），可通过 Mini App 发送。",
	BtnAISummary:         "🤖 摘要",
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
	TenantDNSAlert:       "🚨 管理员告警：DNS 记录异常",
	TenantQuotaAlert:     "⚠️ 管理员告警：配额预警",
	TenantBounceAlert:    "📉 管理员告警：退信率过高",
	PlatformBackupAlert:  "🚨 平台运维告警：备份失败",
	LabelDomain:          "域名",
	LabelRecord:          "记录类型",
	LabelError:           "错误",
	LabelResource:        "资源",
	LabelUsage:           "使用率",
	LabelRate:            "退信率",
	LabelTarget:          "目标",
	HelpText: "urMail.cn Telegram 机器人\n" +
		"/app - 打开邮箱 Mini App\n" +
		"/menu - 打开主菜单与工作台\n" +
		"/inbox - 查看收件箱最近邮件\n" +
		"/mailboxes - 管理已绑定邮箱（切换默认/静音/解绑）\n" +
		"/bind <令牌> - 绑定邮箱或管理员账号（需确认）\n" +
		"/use <邮箱> - 切换当前默认邮箱\n" +
		"/unbind [邮箱|panel|all] - 解除绑定\n" +
		"/cancel - 取消当前对话式回复\n" +
		"/ops - 查看平台运维状态（仅运维群/授权管理员）\n" +
		"/help - 显示此帮助信息",
	HelpUnbound: "<b>urMail.cn Telegram 机器人</b>\n\n" +
		"<code>/app</code> — 打开邮箱 Mini App\n" +
		"<code>/menu</code> — 打开欢迎菜单\n" +
		"<code>/bind</code> &lt;令牌&gt; — 绑定邮箱或管理员账号（需确认）\n" +
		"<code>/help</code> — 显示帮助信息\n\n" +
		"<i>💡 点击下方按钮打开 Mini App 即可登录并绑定邮箱。</i>",
	HelpMailbox: "<b>urMail.cn Telegram 机器人</b>\n\n" +
		"<code>/app</code> — 打开邮箱 Mini App\n" +
		"<code>/menu</code> — 打开主菜单与工作台\n" +
		"<code>/inbox</code> — 查看收件箱最近邮件\n" +
		"<code>/mailboxes</code> — 管理已绑定邮箱（切换默认/静音/解绑）\n" +
		"<code>/use</code> &lt;邮箱&gt; — 切换当前默认邮箱\n" +
		"<code>/bind</code> &lt;令牌&gt; — 绑定更多邮箱或管理员账号\n" +
		"<code>/unbind</code> [邮箱|panel|all] — 解除绑定\n" +
		"<code>/cancel</code> — 取消当前对话式回复\n" +
		"<code>/help</code> — 显示此帮助信息\n\n" +
		"<i>💡 推荐使用下方 Mini App 阅读、回复与撰写邮件（也支持 <code>/compose</code> 纯文本快速发信）。</i>",
	HelpPanelOnly: "<b>urMail.cn Telegram 机器人（管理员面板会话）</b>\n\n" +
		"<code>/app</code> — 打开邮箱 Mini App\n" +
		"<code>/menu</code> — 打开主菜单与工作台\n" +
		"<code>/bind</code> &lt;令牌&gt; — 绑定邮箱账号\n" +
		"<code>/unbind</code> panel — 解除管理员面板绑定\n" +
		"<code>/help</code> — 显示此帮助信息",
	HelpOpsLine:          "\n<code>/ops</code> — 查看平台运维状态",
	HelpGroupOps:         "<b>urMail.cn 运维群命令</b>\n<code>/ops</code> — 查看平台运维状态",
	BindUsage:            "用法：/bind <绑定令牌>",
	BindFailed:           "绑定失败：%s",
	BindPanelSuccess:     "✅ 面板账号已成功绑定到当前 Telegram 会话（用于登录确认与告警通知）。",
	BindMailboxSuccess:   "✅ 邮箱 %s 已成功绑定到当前 Telegram 会话。",
	UnbindSuccess:        "✅ 已解除绑定（共移除 %d 条绑定）。",
	UnbindNone:           "当前会话没有匹配的绑定记录。",
	UnbindFailed:         "解绑失败：%s",
	MailboxesEmpty:       "当前尚未绑定任何邮箱。请在网页端生成绑定链接或使用 <code>/bind &lt;令牌&gt;</code>。",
	MailboxesHeader:      "📬 <b>已绑定的邮箱列表</b>",
	MailboxDefaultTag:    " <b>[默认]</b>",
	MailboxNotifyOff:     " <i>（已静音）</i>",
	UseUsage:             "用法：/use <邮箱地址>",
	UseSuccess:           "✅ 已将默认邮箱切换为 %s。",
	UseFailed:            "切换邮箱失败：%s",
	CancelSuccess:        "✅ 已取消当前回复会话。",
	CancelNone:           "当前没有进行中的回复会话。",
	OpsUnauthorized:      "⛔ 无权限：仅平台运维会话可查询运维状态。",
	OpsStatusHeader:      "📊 <b>平台运维状态</b>",
	OpsQueueDepth:        "邮件队列深度：%d（延迟队列：%d）",
	OpsLastBackup:        "最近备份状态：%s",
	OpsServices:          "<b>服务健康状态：</b>",
	OpsFailed:            "查询运维状态失败：%s",
	ComposeUsage:         "用法：/compose <收件人> | <主题> | <正文>",
	SendFailed:           "发送邮件失败：%s",
	SendSuccess:          "✅ 邮件已发送（ID：%s）。",
	ReplyPrompt:          "↩️ 正在回复 %s（主题：%s）。\n请直接发送您的回复内容，或发送 /cancel 取消。",
	ReplySent:            "✅ 回复已发送（ID：%s）。",
	ReplyFailed:          "发送回复失败：%s",
	UnknownCommand:       "未知命令，请发送 /help 查看可用命令。",
	BindRequired:         "请先绑定邮箱或管理员账号：点击下方 Mini App 一键绑定，或在网页端生成链接后使用 /bind <令牌>。",
	InvalidAction:        "无效操作",
	ActionMarkedRead:     "已标记为已读",
	ActionArchived:       "已归档",
	ActionSpam:           "已举报为垃圾邮件",
	ActionStarred:        "已加星标",
	ActionFailed:         "操作失败：%s",
	AuthApproved:         "✅ 已批准登录请求",
	AuthDenied:           "❌ 已拒绝登录请求",
	AuthFailed:           "处理失败：%s",
	FetchingSummary:      "正在生成 AI 摘要…",
	FetchingMessage:      "正在读取邮件正文…",
	PrivateChatOnly:      "🔒 出于隐私与安全考虑，个人邮箱操作与绑定仅支持与机器人私聊使用。",
	BindPreviewTitle:     "🔐 <b>确认绑定 urMail.cn 账号</b>",
	BindPreviewMailbox:   "目标邮箱：<code>%s</code>",
	BindPreviewPanel:     "目标管理员账号：<code>%s</code>",
	BindPreviewCapsMail:  "将授予能力：新邮件通知、快速标记/归档、以及策略允许的摘要/回复。",
	BindPreviewCapsPanel: "将授予能力：登录二次确认（Push 2FA）审批、管理员与运维告警通知。",
	BindPreviewExpires:   "<i>令牌有效期至：%s</i>",
	BtnConfirmBind:       "✅ 确认绑定",
	BtnCancelBind:        "❌ 取消",
	BindCancelled:        "已取消绑定操作。",
	BindExpiredOrInvalid: "绑定确认已失效或已使用，请重新发起绑定。",
	WelcomeUnbound:       "👋 <b>欢迎使用 urMail.cn Telegram 机器人</b>\n\n您尚未绑定账号。请打开下方 Mini App 登录并绑定邮箱，或在 Webmail / 控制台设置中生成一次性绑定链接。",
	WelcomeBound:         "📬 <b>urMail.cn 个人工作台</b>\n当前默认邮箱：<code>%s</code>（共绑定 %d 个邮箱）",
	WelcomePanelBound:    "🛡️ <b>urMail.cn 管理员工作台</b>\n当前已绑定管理员面板账号（用于登录二次确认与平台告警通知）。\n如需在 Telegram 中收发邮件，请点击下方 Mini App 或使用 <code>/bind &lt;令牌&gt;</code> 绑定邮箱。",
	BtnOpenMiniApp:       "📱 打开邮箱 Mini App",
	BtnOpenMsgMiniApp:    "📱 打开邮件",
	BtnInbox:             "📥 收件箱",
	BtnMailboxes:         "📬 我的邮箱",
	BtnOps:               "📊 运维状态",
	BtnRefresh:           "🔄 刷新",
	BtnPrevPage:          "⬅️ 上一页",
	BtnNextPage:          "下一页 ➡️",
	BtnSetDefault:        "设为默认",
	BtnToggleNotifyOn:    "🔔 开启通知",
	BtnToggleNotifyOff:   "🔕 静音通知",
	BtnUnbind:            "解绑",
	BtnConfirmUnbind:     "⚠️ 确认解绑",
	InboxHeader:          "📥 <b>%s</b> · <i>第 %d 页 / 共 %d 封</i>",
	InboxEmpty:           "📭 <b>%s</b> 收件箱暂无邮件。",
	InboxUnreadTag:       "仅未读",
	InboxUnreadEmpty:     "📭 <b>%s</b> 暂无未读邮件。",
	NoSubject:            "(无主题)",
	BtnBackMainMenu:      "« 返回主菜单",
	BtnMainMenu:          "📋 主菜单",
	BtnUnreadOnly:        "📬 仅未读",
	BtnAllMessages:       "📬 全部邮件",
	OpsUpdatedAt:         "更新于 %s UTC",
	GuideUnbound:         "👋 您尚未绑定 urMail.cn 账号。\n请点击下方按钮打开 Mini App 登录并绑定，或发送 <code>/bind &lt;令牌&gt;</code>，发送 <code>/help</code> 查看帮助。",
	GuideBound:           "💡 请点击消息中的操作按钮、打开 Mini App 处理邮件，或点击下方「主菜单」继续操作。",
	BodyTruncatedHint:    "\n\n…（正文过长已截断，请点击下方按钮在 Mini App 中查看完整内容）",
	MenuUpdated:          "已更新",
	MiniAppLaunchText:    "📱 <b>urMail.cn 邮箱 Mini App</b>\n点击下方按钮即可在 Telegram 内直接阅读、搜索、撰写与管理邮件。",
	BtnComposeMiniApp:    "✍️ 写邮件",
	MiniAppUnavailable:   "当前尚未配置 HTTPS Mini App 地址，请先在平台插件配置中设置。",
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
	AISummaryDisabled:    "Blocked by security policy: AI summaries are disabled under notify_only.",
	ReadDisabled:         "Blocked by security policy: reading body in chat requires full_body or allow_send. Open in Mini App instead.",
	ReadFailed:           "Failed to read message: %s",
	SendDisabled:         "Blocked by security policy: sending in chat requires allow_send. Open in Mini App instead.",
	BtnAISummary:         "🤖 Summary",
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
	TenantDNSAlert:       "🚨 Admin Alert: DNS Error",
	TenantQuotaAlert:     "⚠️ Admin Alert: Quota Warning",
	TenantBounceAlert:    "📉 Admin Alert: High Bounce Rate",
	PlatformBackupAlert:  "🚨 Platform Ops Alert: Backup Failed",
	LabelDomain:          "Domain",
	LabelRecord:          "Record",
	LabelError:           "Error",
	LabelResource:        "Resource",
	LabelUsage:           "Usage",
	LabelRate:            "Rate",
	LabelTarget:          "Target",
	HelpText: "urMail.cn Telegram Bot\n" +
		"/app - Open Mail Mini App\n" +
		"/menu - Open main menu\n" +
		"/inbox - Browse recent inbox emails\n" +
		"/mailboxes - Manage bound mailboxes\n" +
		"/bind <token> - Bind mailbox or admin account (with confirmation)\n" +
		"/use <email> - Switch default mailbox\n" +
		"/unbind [email|panel|all] - Unbind account\n" +
		"/cancel - Cancel active reply session\n" +
		"/ops - Platform status (ops only)\n" +
		"/help - Show this help",
	HelpUnbound: "<b>urMail.cn Telegram Bot</b>\n\n" +
		"<code>/app</code> — Open Mail Mini App\n" +
		"<code>/menu</code> — Welcome menu\n" +
		"<code>/bind</code> &lt;token&gt; — Bind mailbox or admin account (with confirmation)\n" +
		"<code>/help</code> — Show this help\n\n" +
		"<i>💡 Open the Mini App below to sign in and bind your mailbox.</i>",
	HelpMailbox: "<b>urMail.cn Telegram Bot</b>\n\n" +
		"<code>/app</code> — Open Mail Mini App\n" +
		"<code>/menu</code> — Main menu\n" +
		"<code>/inbox</code> — Browse recent inbox emails\n" +
		"<code>/mailboxes</code> — Manage bound mailboxes\n" +
		"<code>/use</code> &lt;email&gt; — Switch default mailbox\n" +
		"<code>/bind</code> &lt;token&gt; — Bind another mailbox or admin account\n" +
		"<code>/unbind</code> [email|panel|all] — Unbind account\n" +
		"<code>/cancel</code> — Cancel active reply session\n" +
		"<code>/help</code> — Show this help\n\n" +
		"<i>💡 Use the Mini App below for full reading, replying, and composing (<code>/compose</code> is also available as a plain-text fallback).</i>",
	HelpPanelOnly: "<b>urMail.cn Telegram Bot (Admin Panel Session)</b>\n\n" +
		"<code>/app</code> — Open Mail Mini App\n" +
		"<code>/menu</code> — Main menu\n" +
		"<code>/bind</code> &lt;token&gt; — Bind a mailbox\n" +
		"<code>/unbind</code> panel — Unbind admin panel\n" +
		"<code>/help</code> — Show this help",
	HelpOpsLine:          "\n<code>/ops</code> — View platform ops status",
	HelpGroupOps:         "<b>urMail.cn Ops Group Commands</b>\n<code>/ops</code> — View platform ops status",
	BindUsage:            "Usage: /bind <token>",
	BindFailed:           "Binding failed: %s",
	BindPanelSuccess:     "✅ Panel account bound to this Telegram chat (for Push 2FA and alerts).",
	BindMailboxSuccess:   "✅ Mailbox %s bound to this Telegram chat.",
	UnbindSuccess:        "✅ Unbound (%d binding(s) removed).",
	UnbindNone:           "No matching bindings found for this chat.",
	UnbindFailed:         "Failed to unbind: %s",
	MailboxesEmpty:       "No mailboxes bound yet. Generate a bind link in the web panel or run <code>/bind &lt;token&gt;</code>.",
	MailboxesHeader:      "📬 <b>Bound Mailboxes</b>",
	MailboxDefaultTag:    " <b>[default]</b>",
	MailboxNotifyOff:     " <i>(muted)</i>",
	UseUsage:             "Usage: /use <email>",
	UseSuccess:           "✅ Default mailbox switched to %s.",
	UseFailed:            "Failed to switch mailbox: %s",
	CancelSuccess:        "✅ Active reply session cancelled.",
	CancelNone:           "No active reply session.",
	OpsUnauthorized:      "⛔ Unauthorized: platform ops access required.",
	OpsStatusHeader:      "📊 <b>Platform Ops Status</b>",
	OpsQueueDepth:        "Queue Depth: %d (Deferred: %d)",
	OpsLastBackup:        "Last Backup: %s",
	OpsServices:          "<b>Services:</b>",
	OpsFailed:            "Failed to query ops status: %s",
	ComposeUsage:         "Usage: /compose <to> | <subject> | <body>",
	SendFailed:           "Send failed: %s",
	SendSuccess:          "✅ Email sent (id: %s).",
	ReplyPrompt:          "↩️ Replying to %s (Subject: %s).\nType your reply message directly, or send /cancel to abort.",
	ReplySent:            "✅ Reply sent (id: %s).",
	ReplyFailed:          "Reply failed: %s",
	UnknownCommand:       "Unknown command. Use /help for available commands.",
	BindRequired:         "Please bind your mailbox or admin account first via the Mini App below or /bind <token>.",
	InvalidAction:        "Invalid action",
	ActionMarkedRead:     "Marked as read",
	ActionArchived:       "Archived",
	ActionSpam:           "Reported as spam",
	ActionStarred:        "Starred",
	ActionFailed:         "Failed: %s",
	AuthApproved:         "✅ Login approved",
	AuthDenied:           "❌ Login denied",
	AuthFailed:           "Error: %s",
	FetchingSummary:      "Generating AI summary…",
	FetchingMessage:      "Fetching message…",
	PrivateChatOnly:      "🔒 For privacy and security, personal mailbox commands and binding are only available in private chat with the bot.",
	BindPreviewTitle:     "🔐 <b>Confirm urMail.cn Account Binding</b>",
	BindPreviewMailbox:   "Target Mailbox: <code>%s</code>",
	BindPreviewPanel:     "Target Admin Account: <code>%s</code>",
	BindPreviewCapsMail:  "Capabilities: real-time notifications, quick actions, and policy-permitted summaries/replies.",
	BindPreviewCapsPanel: "Capabilities: Push 2FA login approvals and admin/ops alerts.",
	BindPreviewExpires:   "<i>Expires at: %s</i>",
	BtnConfirmBind:       "✅ Confirm Bind",
	BtnCancelBind:        "❌ Cancel",
	BindCancelled:        "Binding cancelled.",
	BindExpiredOrInvalid: "This bind confirmation has expired or was already used.",
	WelcomeUnbound:       "👋 <b>Welcome to urMail.cn Telegram Bot</b>\n\nYour account is not bound yet. Open the Mini App below to sign in and bind, or use <code>/bind &lt;token&gt;</code> from Webmail/Console settings.",
	WelcomeBound:         "📬 <b>urMail.cn Workspace</b>\nDefault Mailbox: <code>%s</code> (%d bound)",
	WelcomePanelBound:    "🛡️ <b>urMail.cn Admin Workspace</b>\nYour admin panel account is bound (Push 2FA &amp; platform alerts).\nTo read or send emails here, open the Mini App below or bind a mailbox with <code>/bind &lt;token&gt;</code>.",
	BtnOpenMiniApp:       "📱 Open Mail Mini App",
	BtnOpenMsgMiniApp:    "📱 Open Email",
	BtnInbox:             "📥 Inbox",
	BtnMailboxes:         "📬 Mailboxes",
	BtnOps:               "📊 Ops Status",
	BtnRefresh:           "🔄 Refresh",
	BtnPrevPage:          "⬅️ Prev",
	BtnNextPage:          "Next ➡️",
	BtnSetDefault:        "Set Default",
	BtnToggleNotifyOn:    "🔔 Enable Alerts",
	BtnToggleNotifyOff:   "🔕 Mute Alerts",
	BtnUnbind:            "Unbind",
	BtnConfirmUnbind:     "⚠️ Confirm Unbind",
	InboxHeader:          "📥 <b>%s</b> · <i>Page %d / %d total</i>",
	InboxEmpty:           "📭 No messages in <b>%s</b> inbox.",
	InboxUnreadTag:       "Unread",
	InboxUnreadEmpty:     "📭 No unread messages in <b>%s</b>.",
	NoSubject:            "(No Subject)",
	BtnBackMainMenu:      "« Main Menu",
	BtnMainMenu:          "📋 Main Menu",
	BtnUnreadOnly:        "📬 Unread",
	BtnAllMessages:       "📬 All",
	OpsUpdatedAt:         "Updated: %s UTC",
	GuideUnbound:         "👋 Your urMail.cn account is not bound yet.\nTap below to open the Mini App to sign in and bind, or use <code>/bind &lt;token&gt;</code>. Send <code>/help</code> for commands.",
	GuideBound:           "💡 Use the inline buttons, open the Mini App to manage emails, or tap Main Menu below.",
	BodyTruncatedHint:    "\n\n…(Message truncated. Tap below to read the full email in Mini App.)",
	MenuUpdated:          "Updated",
	MiniAppLaunchText:    "📱 <b>urMail.cn Mail Mini App</b>\nTap below to read, search, compose, and manage your emails inside Telegram.",
	BtnComposeMiniApp:    "✍️ Compose",
	MiniAppUnavailable:   "HTTPS Mini App URL is not configured yet in the platform plugin settings.",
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
