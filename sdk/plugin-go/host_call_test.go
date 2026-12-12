package plugingo

import (
	"encoding/json"
	"errors"
	"testing"
)

// withTransport 临时替换 host_call 传输并记录请求。
func withTransport(t *testing.T, fn func(req []byte) ([]byte, error)) {
	t.Helper()
	prev := hostCallTransport
	hostCallTransport = fn
	t.Cleanup(func() { hostCallTransport = prev })
}

func TestHostCallSuccessDecodesDataAndGeneratesRequestID(t *testing.T) {
	var got HostCallRequest
	withTransport(t, func(req []byte) ([]byte, error) {
		got = HostCallRequest{}
		if err := json.Unmarshal(req, &got); err != nil {
			t.Fatalf("bad request: %v", err)
		}
		return []byte(`{"ok":true,"data":{"n":7}}`), nil
	})
	var out struct {
		N int `json:"n"`
	}
	if err := HostCall("core:workspace@1", "tasks.list", map[string]string{"q": "x"}, &out); err != nil {
		t.Fatalf("HostCall: %v", err)
	}
	if out.N != 7 {
		t.Fatalf("out = %+v", out)
	}
	if got.Capability != "core:workspace@1" || got.Op != "tasks.list" || len(got.RequestID) != 32 {
		t.Fatalf("request = %+v", got)
	}
	if string(got.Payload) != `{"q":"x"}` {
		t.Fatalf("payload = %s", got.Payload)
	}
	// 两次调用的 request_id 必须不同。
	first := got.RequestID
	if err := HostCall("core:workspace@1", "tasks.list", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.RequestID == first {
		t.Fatal("request_id must differ between calls")
	}
	if len(got.Payload) != 0 {
		t.Fatalf("nil payload must be omitted, got %s", got.Payload)
	}
}

func TestHostCallWithRequestIDPassesThrough(t *testing.T) {
	var got HostCallRequest
	withTransport(t, func(req []byte) ([]byte, error) {
		_ = json.Unmarshal(req, &got)
		return []byte(`{"ok":true}`), nil
	})
	if err := HostCallWithRequestID("rid-1", "core:collections@1", "records.put", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.RequestID != "rid-1" {
		t.Fatalf("request_id = %q", got.RequestID)
	}
}

func TestHostCallErrorMapping(t *testing.T) {
	cases := []struct {
		code     string
		sentinel error
	}{
		{HostCallCodeCapabilityDenied, ErrHostCapabilityDenied},
		{HostCallCodeCapabilityUnavailable, ErrCapabilityUnavailable},
		{HostCallCodeSyncHookForbidden, ErrSyncHookForbidden},
		{HostCallCodeRateLimited, ErrRateLimited},
		{HostCallCodeForbidden, ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			withTransport(t, func([]byte) ([]byte, error) {
				return []byte(`{"ok":false,"error":"` + tc.code + `","message_key":"k.` + tc.code + `"}`), nil
			})
			err := HostCall("c@1", "op", nil, nil)
			var hce *HostCallError
			if !errors.As(err, &hce) {
				t.Fatalf("want *HostCallError, got %T %v", err, err)
			}
			if hce.Code != tc.code || hce.MessageKey != "k."+tc.code {
				t.Fatalf("hce = %+v", hce)
			}
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("errors.Is(%v) = false", tc.sentinel)
			}
			if tc.sentinel != ErrRateLimited && errors.Is(err, ErrRateLimited) {
				t.Fatal("must not match unrelated sentinel")
			}
		})
	}
	// EXPORT_MISSING 没有哨兵，但仍映射为 *HostCallError。
	withTransport(t, func([]byte) ([]byte, error) {
		return []byte(`{"ok":false,"error":"EXPORT_MISSING"}`), nil
	})
	var hce *HostCallError
	if err := HostCall("c@1", "op", nil, nil); !errors.As(err, &hce) || hce.Code != HostCallCodeExportMissing {
		t.Fatalf("err = %v", err)
	}
}

func TestHostCallEmptyErrorCodeBecomesInternal(t *testing.T) {
	withTransport(t, func([]byte) ([]byte, error) { return []byte(`{"ok":false}`), nil })
	var hce *HostCallError
	if err := HostCall("c@1", "op", nil, nil); !errors.As(err, &hce) || hce.Code != HostCallCodeInternal {
		t.Fatalf("err = %v", err)
	}
}

func TestHostCallUnsupportedHost(t *testing.T) {
	// 传输缺失（ABI 3.0 宿主 / 非 wasip1 默认）。
	prev := hostCallTransport
	hostCallTransport = nil
	t.Cleanup(func() { hostCallTransport = prev })
	if err := HostCall("c@1", "op", nil, nil); !errors.Is(err, ErrHostCallUnsupported) {
		t.Fatalf("nil transport: %v", err)
	}
	// 宿主返回空响应。
	withTransport(t, func([]byte) ([]byte, error) { return nil, nil })
	if err := HostCall("c@1", "op", nil, nil); !errors.Is(err, ErrHostCallUnsupported) {
		t.Fatalf("empty response: %v", err)
	}
}

func TestHostCallDefaultTransportOutsideWasmIsUnsupported(t *testing.T) {
	// 非 wasip1 构建的默认传输必须返回 ErrHostCallUnsupported。
	if hostCallTransport == nil {
		t.Skip("wasip1 build")
	}
	if err := HostCall("c@1", "op", nil, nil); !errors.Is(err, ErrHostCallUnsupported) {
		t.Fatalf("default transport: %v", err)
	}
}

func TestHostCallBadInputs(t *testing.T) {
	withTransport(t, func([]byte) ([]byte, error) { return []byte(`not json`), nil })
	if err := HostCall("c@1", "op", nil, nil); err == nil {
		t.Fatal("malformed response must fail")
	}
	withTransport(t, func([]byte) ([]byte, error) { t.Fatal("must not call host"); return nil, nil })
	if err := HostCall("c@1", "op", make(chan int), nil); err == nil {
		t.Fatal("unmarshalable payload must fail")
	}
}

func TestNewRequestIDFailsWithoutRandom(t *testing.T) {
	prev := hostRandomSource
	hostRandomSource = func(int) []byte { return nil }
	t.Cleanup(func() { hostRandomSource = prev })
	if _, err := NewRequestID(); err == nil {
		t.Fatal("expected error")
	}
}

func TestHostCallForMailboxCarriesMailboxID(t *testing.T) {
	var got HostCallRequest
	withTransport(t, func(req []byte) ([]byte, error) {
		_ = json.Unmarshal(req, &got)
		return []byte(`{"ok":true}`), nil
	})
	if err := HostCallForMailbox("rid-2", 42, "core:collections@1", "records.put", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.MailboxID != 42 || got.RequestID != "rid-2" || got.Capability != "core:collections@1" {
		t.Fatalf("request = %+v", got)
	}
	// 普通 HostCall 不携带 mailbox_id（核心发起的调用邮箱由核心注入）。
	got = HostCallRequest{}
	if err := HostCall("core:collections@1", "records.get", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.MailboxID != 0 {
		t.Fatalf("mailbox_id = %d", got.MailboxID)
	}
}
