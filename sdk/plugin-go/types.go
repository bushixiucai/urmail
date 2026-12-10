// Package plugingo defines the shared ABI types and Go wasip1 PDK wrapper
// for urMail WASM plugins running inside urmail-plugin-host.
package plugingo

import "encoding/json"

// HTTPRequest is passed as JSON to the plugin's handle_http export.
type HTTPRequest struct {
	Method string `json:"method"`
	// Path is relative to the plugin's public namespace (BasePath), e.g.
	// "/webhook" for an external URL of "/_plugin/<id>/webhook".
	Path string `json:"path"`
	// BasePath is the external URL prefix of the plugin namespace
	// ("/_plugin/<plugin_id>"). Plugins must prepend it when emitting absolute
	// links.
	BasePath string            `json:"base_path,omitempty"`
	Query    string            `json:"query,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	BodyB64  string            `json:"body_b64,omitempty"`
}

// HTTPResponse is returned as JSON from the plugin's handle_http export.
type HTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// EventEnvelope is passed as JSON to the plugin's on_event export.
type EventEnvelope struct {
	DeliveryID string          `json:"delivery_id,omitempty"`
	EventType  string          `json:"event_type"`
	Timestamp  int64           `json:"timestamp"`
	Payload    json.RawMessage `json:"payload"`
}

// EventResponse is returned as JSON from the plugin's on_event export.
type EventResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// TickRequest is passed as JSON to the plugin's on_tick export.
type TickRequest struct {
	TickName string `json:"tick_name"`
	NowUnix  int64  `json:"now_unix"`
}

// TickResponse is returned as JSON from the plugin's on_tick export.
type TickResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// ActionRequest is passed as JSON to the plugin's on_action export.
type ActionRequest struct {
	ActionID string          `json:"action_id"`
	Params   json.RawMessage `json:"params,omitempty"`
}

// ActionResponse is returned as JSON from the plugin's on_action export.
type ActionResponse struct {
	OK         bool            `json:"ok"`
	MessageKey string          `json:"message_key,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// StatusResponse is returned as JSON from exports such as on_config_changed.
type StatusResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// HostAPICallRequest is passed as JSON to the host_api_call host function.
type HostAPICallRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// HostAPICallResponse is returned as JSON from the host_api_call host function.
type HostAPICallResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// OutboundHTTPRequest is passed as JSON to the http_request host function.
type OutboundHTTPRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	BodyB64   string            `json:"body_b64,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
}

// OutboundHTTPResponse is returned as JSON from the http_request host function.
type OutboundHTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// KVGetRequest is passed as JSON to the kv_get host function.
type KVGetRequest struct {
	Key string `json:"key"`
}

// KVGetResponse is returned as JSON from the kv_get host function.
type KVGetResponse struct {
	Found    bool   `json:"found"`
	ValueB64 string `json:"value_b64,omitempty"`
	Error    string `json:"error,omitempty"`
}

// KVPutRequest is passed as JSON to the kv_put host function.
type KVPutRequest struct {
	Key        string `json:"key"`
	ValueB64   string `json:"value_b64"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

// KVPutResponse is returned as JSON from the kv_put host function.
type KVPutResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// KVDeleteRequest is passed as JSON to the kv_delete host function.
type KVDeleteRequest struct {
	Key string `json:"key"`
}

// KVDeleteResponse is returned as JSON from the kv_delete host function.
type KVDeleteResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// KVListRequest is passed as JSON to the kv_list host function.
type KVListRequest struct {
	Prefix string `json:"prefix,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// KVListResponse is returned as JSON from the kv_list host function.
type KVListResponse struct {
	Keys  []string `json:"keys,omitempty"`
	Error string   `json:"error,omitempty"`
}

// LogRequest is passed as JSON to the log host function.
type LogRequest struct {
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Fields  map[string]any `json:"fields,omitempty"`
}

// IMAPFolder describes a folder returned by mail_imap_op.
type IMAPFolder struct {
	Name        string   `json:"name"`
	Delimiter   string   `json:"delimiter,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	Total       int      `json:"total"`
	Unread      int      `json:"unread"`
	UIDValidity uint32   `json:"uid_validity,omitempty"`
}

// IMAPMessage describes a message header/metadata or body returned by mail_imap_op.
type IMAPMessage struct {
	UID            uint32   `json:"uid"`
	UIDValidity    uint32   `json:"uid_validity,omitempty"`
	MessageID      string   `json:"message_id,omitempty"`
	InReplyTo      string   `json:"in_reply_to,omitempty"`
	Subject        string   `json:"subject,omitempty"`
	From           string   `json:"from,omitempty"`
	To             []string `json:"to,omitempty"`
	Cc             []string `json:"cc,omitempty"`
	Date           string   `json:"date,omitempty"`
	InternalDate   string   `json:"internal_date,omitempty"`
	Flags          []string `json:"flags,omitempty"`
	SizeBytes      int64    `json:"size_bytes,omitempty"`
	Read           bool     `json:"read"`
	Starred        bool     `json:"starred"`
	HasAttachments bool     `json:"has_attachments,omitempty"`
	RawB64         string   `json:"raw_b64,omitempty"`
}

// IMAPOpRequest is passed as JSON to the mail_imap_op host function.
type IMAPOpRequest struct {
	OrderByInternalDate bool     `json:"order_by_internal_date,omitempty"`
	Host                string   `json:"host"`
	Port                int      `json:"port,omitempty"`
	TLSMode             string   `json:"tls_mode,omitempty"`
	Username            string   `json:"username"`
	Password            string   `json:"password,omitempty"`
	AccessToken         string   `json:"access_token,omitempty"`
	AuthMethod          string   `json:"auth_method,omitempty"`
	Op                  string   `json:"op"`
	Folder              string   `json:"folder,omitempty"`
	UID                 uint32   `json:"uid,omitempty"`
	UIDs                []uint32 `json:"uids,omitempty"`
	SinceUID            uint32   `json:"since_uid,omitempty"`
	BeforeUnix          int64    `json:"before_unix,omitempty"`
	BeforeUID           uint32   `json:"before_uid,omitempty"`
	UIDValidity         uint32   `json:"uid_validity,omitempty"`
	Limit               int      `json:"limit,omitempty"`
	Offset              int      `json:"offset,omitempty"`
	Read                bool     `json:"read,omitempty"`
	Starred             bool     `json:"starred,omitempty"`
	AttachmentPartID    string   `json:"attachment_part_id,omitempty"`
	TimeoutMS           int      `json:"timeout_ms,omitempty"`
}

// IMAPOpResponse is returned as JSON from the mail_imap_op host function.
type IMAPOpResponse struct {
	OK          bool          `json:"ok"`
	Folders     []IMAPFolder  `json:"folders,omitempty"`
	Messages    []IMAPMessage `json:"messages,omitempty"`
	BodyB64     string        `json:"body_b64,omitempty"`
	UIDs        []uint32      `json:"uids,omitempty"`
	UIDValidity uint32        `json:"uid_validity,omitempty"`
	UIDNext     uint32        `json:"uid_next,omitempty"`
	Total       int           `json:"total,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// SMTPAttachment describes an attachment for MailSMTPSend when RawMessageB64 is omitted.
type SMTPAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	ContentB64  string `json:"content_b64"`
}

// SMTPSendRequest is passed as JSON to the mail_smtp_send host function.
type SMTPSendRequest struct {
	Host          string           `json:"host"`
	Port          int              `json:"port,omitempty"`
	TLSMode       string           `json:"tls_mode,omitempty"`
	Username      string           `json:"username"`
	Password      string           `json:"password,omitempty"`
	AccessToken   string           `json:"access_token,omitempty"`
	AuthMethod    string           `json:"auth_method,omitempty"`
	From          string           `json:"from"`
	To            []string         `json:"to"`
	Cc            []string         `json:"cc,omitempty"`
	Bcc           []string         `json:"bcc,omitempty"`
	Subject       string           `json:"subject,omitempty"`
	TextBody      string           `json:"text_body,omitempty"`
	HTMLBody      string           `json:"html_body,omitempty"`
	InReplyTo     string           `json:"in_reply_to,omitempty"`
	Attachments   []SMTPAttachment `json:"attachments,omitempty"`
	RawMessageB64 string           `json:"raw_message_b64,omitempty"`
	TimeoutMS     int              `json:"timeout_ms,omitempty"`
}

// SMTPSendResponse is returned as JSON from the mail_smtp_send host function.
type SMTPSendResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// HookRequest is passed as JSON to the plugin's on_hook export.
type HookRequest struct {
	Stage        string         `json:"stage"`
	Domain       string         `json:"domain,omitempty"`
	EnvelopeFrom string         `json:"envelope_from,omitempty"`
	Recipients   []string       `json:"recipients,omitempty"`
	ClientAddr   string         `json:"client_addr,omitempty"`
	SASLUser     string         `json:"sasl_user,omitempty"`
	Headers      [][2]string    `json:"headers,omitempty"`
	BodySample   string         `json:"body_sample,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// HookResponse is returned as JSON from the plugin's on_hook export.
type HookResponse struct {
	Action      string      `json:"action"`
	Headers     [][2]string `json:"headers,omitempty"`
	SetHeaders  [][2]string `json:"set_headers,omitempty"`
	Tags        []string    `json:"tags,omitempty"`
	Folder      string      `json:"folder,omitempty"`
	Reason      string      `json:"reason,omitempty"`
	ChallengeID string      `json:"challenge_id,omitempty"`
}

// HookPipelineResponse is the aggregated response returned by HostManager.ExecuteHookPipeline.
type HookPipelineResponse struct {
	Action           string      `json:"action"`
	AddHeaders       [][2]string `json:"add_headers,omitempty"`
	SetHeaders       [][2]string `json:"set_headers,omitempty"`
	Tags             []string    `json:"tags,omitempty"`
	Folder           string      `json:"folder,omitempty"`
	Reason           string      `json:"reason,omitempty"`
	ChallengeID      string      `json:"challenge_id,omitempty"`
	ShortCircuitedBy string      `json:"short_circuited_by,omitempty"`
	DegradedPlugins  []string    `json:"degraded_plugins,omitempty"`
	// FailClosed is set by the plugin host on every successful pipeline response.
	// It is true when the stage has at least one admin-approved security_critical
	// fail-closed hook. The core caches the last known value per stage so it can
	// choose between deferring (fail-closed) and allowing (fail-open) when the
	// host itself is unreachable. Older hosts omit it.
	FailClosed bool `json:"fail_closed,omitempty"`
}

// UpgradeRequest is passed as JSON to the plugin's on_upgrade export.
type UpgradeRequest struct {
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
}

// UpgradeResponse is returned as JSON from the plugin's on_upgrade export.
type UpgradeResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// LifecycleEventRequest is passed as JSON to the plugin's on_activate, on_deactivate, and on_uninstall exports.
type LifecycleEventRequest struct {
	Event     string `json:"event"`
	PurgeData bool   `json:"purge_data,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// LifecycleEventResponse is returned as JSON from the plugin's lifecycle exports.
type LifecycleEventResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// HookContext carries execution metadata for filter and action hook invocations.
type HookContext struct {
	TenantID    int64          `json:"tenant_id,omitempty"`
	Domain      string         `json:"domain,omitempty"`
	UserID      int64          `json:"user_id,omitempty"`
	MailboxID   int64          `json:"mailbox_id,omitempty"`
	MailboxAddr string         `json:"mailbox_addr,omitempty"`
	RequestID   string         `json:"request_id,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// HookInvocation is passed as JSON to the plugin's on_filter and on_hook_action exports.
type HookInvocation struct {
	Hook    string          `json:"hook"`
	Value   json.RawMessage `json:"value,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Context HookContext     `json:"context"`
}

// FilterResult is returned as JSON from the plugin's on_filter export.
type FilterResult struct {
	Value  json.RawMessage `json:"value,omitempty"`
	Cancel bool            `json:"cancel,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

// HookActionResult is returned as JSON from the plugin's on_hook_action export.
type HookActionResult struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Reason string `json:"reason,omitempty"`
}
