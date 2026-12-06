// Package plugingo defines the shared ABI types and Go wasip1 PDK wrapper
// for urMail.cn WASM plugins running inside urmail-plugin-host.
package plugingo

import "encoding/json"

// HTTPRequest is passed as JSON to the plugin's handle_http export.
type HTTPRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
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
