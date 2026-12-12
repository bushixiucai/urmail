// Package collections 是声明式集合 core:collections@1（EX-12 / EX-13 / 设计 §5.4）的纯领域逻辑：
// 清单声明解析与校验、JSON Schema 子集、槽位分配、模式演进检查、查询模型。
//
// 本包不依赖数据库与 HTTP，清单解析（internal/services/integration/plugin）与服务层
// （internal/services/integration/collections）共用同一份规则，保证「安装期校验」与「运行期执行」口径一致。
package collections

import (
	"errors"
	"fmt"
	"net/http"
)

// 稳定的机器可读错误码（插件可依赖，2.x 内不得改名 / 移除）。
const (
	// CodeInvalidRequest 请求体或参数非法。
	CodeInvalidRequest = "INVALID_REQUEST"
	// CodeFieldNotIndexed 过滤 / 排序 / 聚合使用了未在 indexes[] 声明的字段（400）。
	CodeFieldNotIndexed = "COLLECTION_FIELD_NOT_INDEXED"
	// CodeInvalidQuery 查询结构非法（算子与字段类型不匹配、数量超限等）。
	CodeInvalidQuery = "COLLECTION_INVALID_QUERY"
	// CodeInvalidCursor 游标无效、被篡改或与当前查询不匹配。
	CodeInvalidCursor = "COLLECTION_INVALID_CURSOR"
	// CodeSchemaViolation 记录不符合集合 schema。
	CodeSchemaViolation = "COLLECTION_SCHEMA_VIOLATION"
	// CodeRecordTooLarge 单条记录超过体积上限。
	CodeRecordTooLarge = "COLLECTION_RECORD_TOO_LARGE"
	// CodeCollectionNotFound 应用未声明该集合。
	CodeCollectionNotFound = "COLLECTION_NOT_FOUND"
	// CodeRecordNotFound 记录不存在或对调用方不可见（两者对调用方不可区分，防止探测）。
	CodeRecordNotFound = "COLLECTION_RECORD_NOT_FOUND"
	// CodeForbidden 调用方无权执行该操作（含越权的可见性 / 范围）。
	CodeForbidden = "FORBIDDEN"
	// CodeVisibilityNotAllowed 集合未允许该可见性模式。
	CodeVisibilityNotAllowed = "COLLECTION_VISIBILITY_NOT_ALLOWED"
	// CodeQuotaRecords 记录数配额触顶。
	CodeQuotaRecords = "COLLECTION_QUOTA_RECORDS_EXCEEDED"
	// CodeQuotaBytes 字节配额触顶。
	CodeQuotaBytes = "COLLECTION_QUOTA_BYTES_EXCEEDED"
	// CodeReadOnly 集合只读（应用降级后遇到更高 schema_version 的数据）。
	CodeReadOnly = "COLLECTION_READ_ONLY"
	// CodeRetired 集合已退役（应用新版本不再声明）。
	CodeRetired = "COLLECTION_RETIRED"
	// CodeUniqueViolation 违反 unique 索引。
	CodeUniqueViolation = "COLLECTION_UNIQUE_VIOLATION"
	// CodeVersionConflict 乐观并发：if_version 与当前版本不一致。
	CodeVersionConflict = "COLLECTION_VERSION_CONFLICT"
	// CodeIndexBuilding 新索引字段正在回填，暂不可查询。
	CodeIndexBuilding = "COLLECTION_INDEX_BUILDING"
	// CodeRequestReused 同一个 request_id 被用于不同内容的请求。
	CodeRequestReused = "COLLECTION_REQUEST_ID_REUSED"
	// CodeBreakingChange 模式演进含破坏性变更。
	CodeBreakingChange = "COLLECTION_BREAKING_CHANGE"
	// CodeUnavailable 服务暂不可用（数据库、配置）。
	CodeUnavailable = "COLLECTION_UNAVAILABLE"
)

// Error 是集合领域 / 服务错误：Code 机器可读，Message 仅用于诊断，
// 绝不包含集合内容（审计与日志不得泄漏记录明文）。
type Error struct {
	Code    string
	Message string
	// Status 是建议的 HTTP 状态码。
	Status int
}

// Error 实现 error。
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Is 让 errors.Is 按错误码匹配：errors.Is(err, &Error{Code: CodeFieldNotIndexed})。
func (e *Error) Is(target error) bool {
	var t *Error
	if !errors.As(target, &t) || t == nil || e == nil {
		return false
	}
	return t.Code == e.Code
}

// NewError 构造带推断状态码的错误。
func NewError(code, format string, args ...any) *Error {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	return &Error{Code: code, Message: msg, Status: statusForCode(code)}
}

// AsError 提取 *Error。
func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e, true
	}
	return nil, false
}

func statusForCode(code string) int {
	switch code {
	case CodeInvalidRequest, CodeFieldNotIndexed, CodeInvalidQuery, CodeInvalidCursor, CodeSchemaViolation,
		CodeVisibilityNotAllowed:
		return http.StatusBadRequest
	case CodeRecordTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeCollectionNotFound, CodeRecordNotFound:
		return http.StatusNotFound
	case CodeForbidden:
		return http.StatusForbidden
	case CodeQuotaRecords, CodeQuotaBytes:
		return http.StatusTooManyRequests
	case CodeReadOnly, CodeRetired, CodeUniqueViolation, CodeVersionConflict, CodeIndexBuilding, CodeRequestReused,
		CodeBreakingChange:
		return http.StatusConflict
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
