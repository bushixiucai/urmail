package plugingo

import "encoding/json"

// core:jobs@1 / core:broker@1：任务队列、自定义事件发布与跨应用能力调用。
// 详见 sdk/DEVELOPER_GUIDE.md「jobs / 自定义事件 / 能力调用」。

// 宿主能力 ID（需在清单 host_capabilities 声明并经管理员批准）。
const (
	CapabilityJobs   = "core:jobs@1"
	CapabilityBroker = "core:broker@1"
)

// JobRequest 是核心调度器传给应用 on_job 导出的 JSON 输入。
//
// 应用在 on_job 里按 Export 分发到自己的任务处理函数。邮箱主体与深度由核心注入：
// 处理期间再发起的 host_call 会自动沿用该邮箱主体（成员委托），应用无法改写。
type JobRequest struct {
	JobID int64 `json:"job_id"`
	// Export 是入队时指定的任务处理器名（默认 "default"）。
	Export  string          `json:"export"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// TenantID / MailboxID：任务入队时的主体；MailboxID 为 0 表示应用级任务。
	TenantID  int64 `json:"tenant_id,omitempty"`
	MailboxID int64 `json:"mailbox_id,omitempty"`
	// Attempt 是第几次执行（从 1 开始）；Cron 为 true 表示周期任务的一次触发。
	Attempt int  `json:"attempt"`
	Cron    bool `json:"cron,omitempty"`
	// Depth 是任务入队时的调用链深度（调用链深度上限 3，超出的 broker 调用会被拒绝）。
	Depth int `json:"depth,omitempty"`
	// ScheduledAt 是计划执行时间（Unix 秒）。
	ScheduledAt int64 `json:"scheduled_at,omitempty"`
}

// JobResponse 是 on_job 的 JSON 输出。
//
// OK=false 时核心按指数退避重试，直到达到 max_attempts；设置 Retry=false 表示不要重试。
// Error 只应是稳定错误码，不要放入邮件正文或其他内容（它会被记录）。
type JobResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Retry *bool  `json:"retry,omitempty"`
}

// JobEnqueueRequest 是 core:jobs@1 enqueue 的输入：At / Delay / Cron 恰好填写一个。
type JobEnqueueRequest struct {
	// At 是绝对时间（RFC 3339）；Delay 是相对延迟（Go duration，如 "90s"）。
	At    string `json:"at,omitempty"`
	Delay string `json:"delay,omitempty"`
	// Cron 是 5 段 cron 表达式；Timezone 缺省为 UTC（可用 IANA 时区名）。
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	// Export 是 on_job 里的任务处理器名（缺省 "default"）。
	Export  string `json:"export,omitempty"`
	Payload any    `json:"payload,omitempty"`
	// IdempotencyKey 相同的重复入队返回同一个任务。
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Scopes 是执行时仍须持有的成员委托 scope（必须是清单 delegated_scopes 的子集）。
	Scopes      []string `json:"scopes,omitempty"`
	MaxAttempts int      `json:"max_attempts,omitempty"`
}

// JobInfo 是任务的对外视图。
type JobInfo struct {
	ID            int64  `json:"id"`
	Export        string `json:"export"`
	Status        string `json:"status"` // queued | running | succeeded | failed | canceled
	ScheduleKind  string `json:"schedule_kind"`
	Cron          string `json:"cron,omitempty"`
	RunAt         string `json:"run_at"`
	Attempt       int    `json:"attempt"`
	MaxAttempts   int    `json:"max_attempts"`
	MailboxID     int64  `json:"mailbox_id,omitempty"`
	LastErrorCode string `json:"last_error_code,omitempty"`
	FinishedAt    string `json:"finished_at,omitempty"`
}

// JobEnqueueResult 是 enqueue 的返回；Created=false 表示幂等键命中了已有任务。
type JobEnqueueResult struct {
	Job     JobInfo `json:"job"`
	Created bool    `json:"created"`
}

// EnqueueJob 入队一个任务（core:jobs@1 enqueue）。requestID 非空时用作幂等键的传输层 request_id；
// 想在多次重试间保持幂等请设置 req.IdempotencyKey。
func EnqueueJob(req JobEnqueueRequest) (JobEnqueueResult, error) {
	var out JobEnqueueResult
	err := HostCall(CapabilityJobs, "enqueue", req, &out)
	return out, err
}

// CancelJob 取消自己的任务（core:jobs@1 cancel）。
func CancelJob(id int64) (JobInfo, error) {
	var out struct {
		Job JobInfo `json:"job"`
	}
	err := HostCall(CapabilityJobs, "cancel", map[string]int64{"id": id}, &out)
	return out.Job, err
}

// JobStatus 查询自己的任务状态（core:jobs@1 status）。
func JobStatus(id int64) (JobInfo, error) {
	var out struct {
		Job JobInfo `json:"job"`
	}
	err := HostCall(CapabilityJobs, "status", map[string]int64{"id": id}, &out)
	return out.Job, err
}

// JobListRequest 是 core:jobs@1 list 的输入。
type JobListRequest struct {
	Status    string `json:"status,omitempty"`
	MailboxID int64  `json:"mailbox_id,omitempty"`
	AfterID   int64  `json:"after_id,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// ListJobs 列出自己的任务（core:jobs@1 list）。
func ListJobs(req JobListRequest) ([]JobInfo, error) {
	var out struct {
		Jobs []JobInfo `json:"jobs"`
	}
	err := HostCall(CapabilityJobs, "list", req, &out)
	return out.Jobs, err
}

// CapabilityCallRequest 是 core:broker@1 call 的输入。
//
// Capability 必须在清单 requires[] 声明，且管理员已批准「本应用 → 提供方 + 能力」的绑定；
// 否则返回 CAPABILITY_UNBOUND。Request 即提供方 handle_http（或 on_capability）收到的 HTTP 请求。
type CapabilityCallRequest struct {
	Capability string            `json:"capability"` // cap:<app_id>.<name>@N
	Method     string            `json:"method,omitempty"`
	Path       string            `json:"path,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	BodyB64    string            `json:"body_b64,omitempty"`
}

// CapabilityCallResponse 是 core:broker@1 call 的返回（提供方的 HTTP 响应，响应体上限 1 MiB）。
type CapabilityCallResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// CallCapability 经核心调用另一个应用声明的能力（core:broker@1 call）。
// 调用链深度上限为 3，默认超时 5 秒（能力可声明更长，最大 30 秒）。
func CallCapability(req CapabilityCallRequest) (CapabilityCallResponse, error) {
	var out CapabilityCallResponse
	err := HostCall(CapabilityBroker, "call", req, &out)
	return out, err
}

// PublishEventRequest 是 core:broker@1 publish 的输入。
type PublishEventRequest struct {
	// Event 是清单 events_published[] 声明的事件名（不含 plugin.<app_id>. 前缀与 .vN 后缀时也接受完整 ID）。
	Event string `json:"event"`
	// MailboxID：订阅范围为 mailbox 的事件必填（核心复核该邮箱已对本应用启用）。
	MailboxID int64 `json:"mailbox_id,omitempty"`
	Payload   any   `json:"payload"`
}

// PublishEvent 发布一个自定义事件（core:broker@1 publish）。载荷按清单声明的 JSON Schema 校验。
func PublishEvent(req PublishEventRequest) error {
	return HostCall(CapabilityBroker, "publish", req, nil)
}
