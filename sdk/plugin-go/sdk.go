//go:build wasip1

package plugingo

import (
	"encoding/json"
	"errors"
)

// Extism standard host environment functions.
// Go 1.27 go:wasmimport requires uint32/uint64 (not uint8).

//go:wasmimport extism:host/env input_length
func extismInputLength() uint64

//go:wasmimport extism:host/env input_load_u8
func extismInputLoadU8(offset uint64) uint32

//go:wasmimport extism:host/env output_set
func extismOutputSet(offset uint64, length uint64)

//go:wasmimport extism:host/env alloc
func extismAlloc(length uint64) uint64

//go:wasmimport extism:host/env free
func extismFree(offset uint64)

//go:wasmimport extism:host/env length
func extismLength(offset uint64) uint64

//go:wasmimport extism:host/env load_u8
func extismLoadU8(offset uint64) uint32

//go:wasmimport extism:host/env store_u8
func extismStoreU8(offset uint64, val uint32)

// urMail custom host functions in extism:host/user.

//go:wasmimport extism:host/user host_api_call
func hostAPICall(reqOffset uint64) uint64

//go:wasmimport extism:host/user http_request
func hostHTTPRequest(reqOffset uint64) uint64

//go:wasmimport extism:host/user kv_get
func hostKVGet(reqOffset uint64) uint64

//go:wasmimport extism:host/user kv_put
func hostKVPut(reqOffset uint64) uint64

//go:wasmimport extism:host/user kv_delete
func hostKVDelete(reqOffset uint64) uint64

//go:wasmimport extism:host/user kv_list
func hostKVList(reqOffset uint64) uint64

//go:wasmimport extism:host/user log
func hostLog(reqOffset uint64)

//go:wasmimport extism:host/user now_unix
func hostNowUnix() uint64

//go:wasmimport extism:host/user random_bytes
func hostRandomBytes(n uint64) uint64

//go:wasmimport extism:host/user mail_imap_op
func hostMailIMAPOp(reqOffset uint64) uint64

//go:wasmimport extism:host/user mail_smtp_send
func hostMailSMTPSend(reqOffset uint64) uint64

// InputBytes reads the raw input bytes passed to the current WASM export.
func InputBytes() []byte {
	n := extismInputLength()
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	for i := uint64(0); i < n; i++ {
		buf[i] = byte(extismInputLoadU8(i))
	}
	return buf
}

// InputJSON decodes the current export's JSON input into dst.
func InputJSON(dst any) error {
	raw := InputBytes()
	if len(raw) == 0 {
		return errors.New("plugingo: empty input")
	}
	return json.Unmarshal(raw, dst)
}

// OutputBytes writes raw bytes as the output of the current WASM export.
func OutputBytes(b []byte) {
	if len(b) == 0 {
		extismOutputSet(0, 0)
		return
	}
	mem := allocBytes(b)
	extismOutputSet(mem, uint64(len(b)))
}

// OutputJSON marshals v to JSON, sets it as the export output, and returns 0 on
// success (or 1 on marshal error).
func OutputJSON(v any) int32 {
	b, err := json.Marshal(v)
	if err != nil {
		return 1
	}
	OutputBytes(b)
	return 0
}

func allocBytes(b []byte) uint64 {
	if len(b) == 0 {
		return 0
	}
	offs := extismAlloc(uint64(len(b)))
	for i, c := range b {
		extismStoreU8(offs+uint64(i), uint32(c))
	}
	return offs
}

func readAndFreeBytes(offs uint64) []byte {
	if offs == 0 {
		return nil
	}
	defer extismFree(offs)
	n := extismLength(offs)
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	for i := uint64(0); i < n; i++ {
		buf[i] = byte(extismLoadU8(offs + i))
	}
	return buf
}

func callHostJSON[Req any, Resp any](fn func(uint64) uint64, req Req) (Resp, error) {
	var resp Resp
	rawReq, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	reqOffs := allocBytes(rawReq)
	defer func() {
		if reqOffs != 0 {
			extismFree(reqOffs)
		}
	}()
	respOffs := fn(reqOffs)
	rawResp := readAndFreeBytes(respOffs)
	if len(rawResp) == 0 {
		return resp, errors.New("plugingo: empty host response")
	}
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		return resp, err
	}
	return resp, nil
}

// HostAPICall invokes /api/plugin/v1/* on urmail-gateway with the plugin's
// OAuth Bearer token injected by the host.
func HostAPICall(req HostAPICallRequest) (HostAPICallResponse, error) {
	return callHostJSON[HostAPICallRequest, HostAPICallResponse](hostAPICall, req)
}

// DoHTTPRequest performs an outbound HTTP request through the host's allowlisted
// and SSRF-guarded HTTP client.
func DoHTTPRequest(req OutboundHTTPRequest) (OutboundHTTPResponse, error) {
	return callHostJSON[OutboundHTTPRequest, OutboundHTTPResponse](hostHTTPRequest, req)
}

// KVGet fetches a value from the plugin-scoped host KV store.
func KVGet(key string) (KVGetResponse, error) {
	return callHostJSON[KVGetRequest, KVGetResponse](hostKVGet, KVGetRequest{Key: key})
}

// KVPut stores a value in the plugin-scoped host KV store.
func KVPut(req KVPutRequest) (KVPutResponse, error) {
	return callHostJSON[KVPutRequest, KVPutResponse](hostKVPut, req)
}

// KVDelete removes a key from the plugin-scoped host KV store.
func KVDelete(key string) (KVDeleteResponse, error) {
	return callHostJSON[KVDeleteRequest, KVDeleteResponse](hostKVDelete, KVDeleteRequest{Key: key})
}

// KVList lists keys matching prefix in the plugin-scoped host KV store.
func KVList(req KVListRequest) (KVListResponse, error) {
	return callHostJSON[KVListRequest, KVListResponse](hostKVList, req)
}

// MailIMAPOp executes a restricted, SSRF-guarded IMAP operation via the plugin host.
func MailIMAPOp(req IMAPOpRequest) (IMAPOpResponse, error) {
	return callHostJSON[IMAPOpRequest, IMAPOpResponse](hostMailIMAPOp, req)
}

// MailSMTPSend sends an email through a restricted, SSRF-guarded SMTP connection via the plugin host.
func MailSMTPSend(req SMTPSendRequest) (SMTPSendResponse, error) {
	return callHostJSON[SMTPSendRequest, SMTPSendResponse](hostMailSMTPSend, req)
}

// Log emits a structured log entry to the plugin host.
func Log(level, msg string, fields map[string]any) {
	raw, err := json.Marshal(LogRequest{
		Level:   level,
		Message: msg,
		Fields:  fields,
	})
	if err != nil {
		return
	}
	offs := allocBytes(raw)
	if offs != 0 {
		defer extismFree(offs)
	}
	hostLog(offs)
}

// NowUnix returns the current Unix timestamp in seconds from the host.
func NowUnix() uint64 {
	return hostNowUnix()
}

// RandomBytes returns n cryptographically random bytes from the host.
func RandomBytes(n uint64) []byte {
	if n == 0 {
		return nil
	}
	offs := hostRandomBytes(n)
	return readAndFreeBytes(offs)
}

var (
	filterHandlers     = make(map[string]func(HookInvocation) FilterResult)
	hookActionHandlers = make(map[string]func(HookInvocation) HookActionResult)
)

// RegisterFilter registers a handler for a WordPress-style filter hook invoked via on_filter.
func RegisterFilter(hook string, fn func(HookInvocation) FilterResult) {
	if hook == "" || fn == nil {
		return
	}
	filterHandlers[hook] = fn
}

// RegisterHookAction registers a handler for a WordPress-style action hook invoked via on_hook_action.
func RegisterHookAction(hook string, fn func(HookInvocation) HookActionResult) {
	if hook == "" || fn == nil {
		return
	}
	hookActionHandlers[hook] = fn
}

//go:wasmexport on_filter
func onFilterExport() int32 {
	var inv HookInvocation
	if err := InputJSON(&inv); err != nil {
		return OutputJSON(FilterResult{Reason: err.Error()})
	}
	fn, ok := filterHandlers[inv.Hook]
	if !ok {
		return OutputJSON(FilterResult{Value: inv.Value})
	}
	return OutputJSON(fn(inv))
}

//go:wasmexport on_hook_action
func onHookActionExport() int32 {
	var inv HookInvocation
	if err := InputJSON(&inv); err != nil {
		return OutputJSON(HookActionResult{OK: false, Error: err.Error()})
	}
	fn, ok := hookActionHandlers[inv.Hook]
	if !ok {
		return OutputJSON(HookActionResult{OK: true})
	}
	return OutputJSON(fn(inv))
}
