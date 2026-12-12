package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// syncReauthLimiterScope 是 M5 同步确认里「重新输入邮箱密码」共用的限流分桶前缀：
// 日程调度确认的 sync_ack.reauth_password 与同步问题列表的批量删除 confirm 属于同一类敏感确认，
// 共用一个桶，防止攻击者在两个入口之间切换来放大口令猜测次数。
const syncReauthLimiterScope = "mbox-sched"

// verifyMailboxReauth 核验当前邮箱会话主体的密码（O-2 关闭：模式同 MailboxImports.fresh——
// 登录限流 + 凭据查询必须与会话同一邮箱 + 密码哈希校验）。失败时已写响应，错误码不泄露密码是否存在：
// 密码缺失 / 不匹配 / 账号不一致统一 403 FORBIDDEN；限流 429 AUTH_RATE_LIMITED。
func verifyMailboxReauth(c *gin.Context, auth MailboxNativeAuth, sess webmail.Session, password string) bool {
	if auth == nil || password == "" || len(password) > 4096 {
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	ipKey := "ip|" + c.ClientIP()
	limiterKey := syncReauthLimiterScope + "|" + c.ClientIP() + "|" + sess.Address
	reservation, err := loginAttempts.BeginAttempt(limiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
		return false
	}
	defer reservation.Discard()
	tenant, mailbox, address, hash, e := auth.Lookup(c.Request.Context(), sess.Address)
	if e != nil || tenant != sess.TenantID || mailbox != sess.MailboxID || address != sess.Address {
		reservation.RecordFailure()
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	valid, e := domainMail.VerifyPasswordContext(c.Request.Context(), password, hash)
	if e != nil {
		authError(c, http.StatusTooManyRequests, "AUTH_RATE_LIMITED")
		return false
	}
	if !valid {
		reservation.RecordFailure()
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	reservation.CompleteSuccess()
	return true
}
