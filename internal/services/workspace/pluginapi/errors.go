package pluginapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/collab"
	domaincollab "github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

// Error 是工作台数据 API 的稳定错误：Code 为大写下划线错误码（写入 host_call 的
// error 字段与 REST problem code），MessageKey 为 i18n 键（只含 key，不含用户内容）。
type Error struct {
	Status     int
	Code       string
	MessageKey string
	// RetryAfter 仅对限速错误有意义。
	RetryAfter time.Duration
}

func (e *Error) Error() string { return e.Code }

func newErr(status int, code string) *Error {
	return &Error{Status: status, Code: code, MessageKey: "plugin.workspace.error." + lowerCode(code)}
}

func lowerCode(code string) string {
	b := []byte(code)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// 稳定错误码。授权类错误一律 403，且不区分「资源不存在」与「无权访问」之外的细节，
// 避免向应用泄露邮箱、成员关系等信息。
var (
	ErrUnknownOp          = newErr(http.StatusNotFound, "UNKNOWN_OP")
	ErrInvalidParams      = newErr(http.StatusBadRequest, "INVALID_PARAMS")
	ErrRequestIDRequired  = newErr(http.StatusBadRequest, "REQUEST_ID_REQUIRED")
	ErrMailboxIDRequired  = newErr(http.StatusBadRequest, "MAILBOX_ID_REQUIRED")
	ErrNotFound           = newErr(http.StatusNotFound, "NOT_FOUND")
	ErrConflict           = newErr(http.StatusConflict, "CONFLICT")
	ErrForbidden          = newErr(http.StatusForbidden, "FORBIDDEN")
	ErrAppDisabled        = newErr(http.StatusForbidden, "APP_DISABLED")
	ErrScopeDenied        = newErr(http.StatusForbidden, "SCOPE_DENIED")
	ErrDelegatedDenied    = newErr(http.StatusForbidden, "DELEGATED_SCOPE_DENIED")
	ErrCrossMailbox       = newErr(http.StatusForbidden, "CROSS_MAILBOX_DENIED")
	ErrMailboxDenied      = newErr(http.StatusForbidden, "MAILBOX_NOT_ALLOWED")
	ErrServiceGrant       = newErr(http.StatusForbidden, "SERVICE_GRANT_REQUIRED")
	ErrServiceScope       = newErr(http.StatusForbidden, "SERVICE_SCOPE_DENIED")
	ErrOutOfRange         = newErr(http.StatusForbidden, "OUT_OF_RANGE")
	ErrServiceWriteDenied = newErr(http.StatusForbidden, "SERVICE_WRITE_DENIED")
	ErrAssigneeNotSelf    = newErr(http.StatusForbidden, "ASSIGNEE_NOT_SELF")
	ErrReadOnlySource     = newErr(http.StatusForbidden, "READ_ONLY_SOURCE")
	// M5 T2b：调度确认令牌绑定邮箱会话，插件无法取得；触达他人的日程变更只能在 urMail 网页端确认。
	ErrSyncConfirmRequired  = newErr(428, "SYNC_CONFIRM_REQUIRED")
	ErrSyncItemLocked       = newErr(http.StatusForbidden, "SYNC_ITEM_LOCKED")
	ErrSyncSchedulingLocked = newErr(423, "SYNC_SCHEDULING_LOCKED")
	ErrIdempotencyReused    = newErr(http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED")
	ErrIdempotencyBusy      = newErr(http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS")
	ErrRateLimited          = newErr(http.StatusTooManyRequests, "RATE_LIMITED")
	ErrBatchTooLarge        = newErr(http.StatusRequestEntityTooLarge, "BATCH_TOO_LARGE")
	ErrUnavailable          = newErr(http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
)

// asError 把任意错误规范为 *Error；未识别的内部错误统一为 503，不外泄细节。
func asError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	switch {
	case errors.Is(err, workspace.ErrForbidden):
		return ErrForbidden
	case errors.Is(err, workspace.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case errors.Is(err, workspace.ErrInvalidInput),
		errors.Is(err, domaincollab.ErrInvalidContact),
		errors.Is(err, domaincollab.ErrInvalidEvent):
		return ErrInvalidParams
	case errors.Is(err, workspace.ErrConflict), errors.Is(err, collab.ErrConflict), collab.IsConflict(err):
		return ErrConflict
	case collab.IsReadOnlySource(err):
		return ErrReadOnlySource
	case collab.IsSyncConfirmRequired(err):
		return ErrSyncConfirmRequired
	case collab.IsSyncItemLocked(err):
		return ErrSyncItemLocked
	case collab.IsSyncSchedulingLocked(err):
		return ErrSyncSchedulingLocked
	}
	return ErrUnavailable
}
