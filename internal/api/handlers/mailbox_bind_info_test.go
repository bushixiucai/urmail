package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func fakeBindInfoHost(t *testing.T, status int, pluginStatus int, pluginBody string, seen *struct {
	path, secret string
	call         plugingo.HTTPRequest
	token        string
}) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if seen != nil {
			seen.path = r.URL.Path
			seen.secret = r.Header.Get("X-Internal-Secret")
			_ = json.Unmarshal(raw, &seen.call)
			if b, err := base64.StdEncoding.DecodeString(seen.call.BodyB64); err == nil {
				var p struct {
					Token string `json:"token"`
				}
				_ = json.Unmarshal(b, &p)
				seen.token = p.Token
			}
		}
		if status != http.StatusOK {
			http.Error(w, "boom", status)
			return
		}
		_ = json.NewEncoder(w).Encode(plugingo.HTTPResponse{
			Status:  pluginStatus,
			BodyB64: base64.StdEncoding.EncodeToString([]byte(pluginBody)),
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchBindInfoRelaysPluginPresentation(t *testing.T) {
	var seen struct {
		path, secret string
		call         plugingo.HTTPRequest
		token        string
	}
	srv := fakeBindInfoHost(t, http.StatusOK, 200,
		`{"deep_link_url":"https://chat.example/bot?start=bind_tok","bind_command":"/bind tok","bind_hint":"Open the bot and press Start"}`, &seen)
	h := &MailboxConnectedAppsHandler{PluginHostBaseURL: srv.URL, InternalSecret: "hook-secret"}

	info := h.fetchBindInfo(context.Background(), "chat-bot", "tok", 7, 9)
	if info.DeepLinkURL != "https://chat.example/bot?start=bind_tok" || info.BindCommand != "/bind tok" || info.BindHint == "" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if seen.path != "/_internal/call/chat-bot" || seen.secret != "hook-secret" {
		t.Fatalf("unexpected host call path=%q secret=%q", seen.path, seen.secret)
	}
	if seen.call.Method != http.MethodPost || seen.call.Path != bindInfoRPCPath || seen.token != "tok" {
		t.Fatalf("unexpected plugin RPC: %+v token=%q", seen.call, seen.token)
	}
	if seen.call.Headers["X-Urmail-Mailbox-ID"] != "9" || seen.call.Headers["X-Urmail-Tenant-ID"] != "7" {
		t.Fatalf("mailbox/tenant context headers missing: %v", seen.call.Headers)
	}

	resp := map[string]any{"token": "tok"}
	info.applyTo(resp)
	for _, k := range []string{"deep_link_url", "bind_command", "bind_hint", "deep_link", "command", "instructions"} {
		if resp[k] == nil || resp[k] == "" {
			t.Fatalf("response missing %q: %v", k, resp)
		}
	}
}

func TestFetchBindInfoSanitizesPluginOutput(t *testing.T) {
	srv := fakeBindInfoHost(t, http.StatusOK, 200,
		`{"deep_link_url":"javascript:alert(1)","bind_command":"bad\ncommand","bind_hint":"ok hint"}`, nil)
	h := &MailboxConnectedAppsHandler{PluginHostBaseURL: srv.URL}
	info := h.fetchBindInfo(context.Background(), "chat-bot", "tok", 1, 1)
	if info.DeepLinkURL != "" || info.BindCommand != "" {
		t.Fatalf("unsafe URL / control chars must be dropped: %+v", info)
	}
	if info.BindHint != "ok hint" {
		t.Fatalf("safe hint must survive, got %q", info.BindHint)
	}
}

func TestSanitizeBindURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/x?a=b":    "https://example.com/x?a=b",
		"http://example.com/x":         "",
		"data:text/html,hi":            "",
		"https://user:pw@example.com/": "",
		"https://exa mple.com/":        "",
		"https:///nohost":              "",
		"":                             "",
	} {
		if got := sanitizeBindURL(in); got != want {
			t.Errorf("sanitizeBindURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitizeBindURL("https://example.com/" + strings.Repeat("a", maxBindURLLen)); got != "" {
		t.Fatal("oversized URL must be rejected")
	}
}

func TestFetchBindInfoFailsOpen(t *testing.T) {
	// No host configured.
	if got := (&MailboxConnectedAppsHandler{}).fetchBindInfo(context.Background(), "chat-bot", "t", 1, 1); !got.empty() {
		t.Fatalf("no host must yield empty info: %+v", got)
	}
	// Host error.
	srv := fakeBindInfoHost(t, http.StatusBadGateway, 0, "", nil)
	h := &MailboxConnectedAppsHandler{PluginHostBaseURL: srv.URL}
	if got := h.fetchBindInfo(context.Background(), "chat-bot", "t", 1, 1); !got.empty() {
		t.Fatalf("host error must fail open: %+v", got)
	}
	// Plugin without /bind-info answers 404.
	srv404 := fakeBindInfoHost(t, http.StatusOK, 404, `{"error":"not found"}`, nil)
	h = &MailboxConnectedAppsHandler{PluginHostBaseURL: srv404.URL}
	if got := h.fetchBindInfo(context.Background(), "chat-bot", "t", 1, 1); !got.empty() {
		t.Fatalf("plugin 404 must fail open: %+v", got)
	}
	// Invalid plugin id never reaches the network.
	if got := h.fetchBindInfo(context.Background(), "../evil", "t", 1, 1); !got.empty() {
		t.Fatalf("invalid plugin id must be refused: %+v", got)
	}
}

func TestIsConsentBootstrapEndpointIsManifestDriven(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","x-status-endpoint":"/status","x-consent-bootstrap":[{"method":"POST","path":"/consent"},{"method":"get","path":"models/"}]}`)
	cases := []struct {
		method, path string
		want         bool
	}{
		{"GET", "/status", true},
		{"GET", "status", true},
		{"POST", "/status", false}, // status endpoint is read-only
		{"POST", "/consent", true},
		{"GET", "/consent", false}, // only the declared method
		{"GET", "/models", true},
		{"GET", "/anything-else", false},
		{"POST", "/assist", false},
	}
	for _, tc := range cases {
		if got := isConsentBootstrapEndpoint(schema, tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
	// A plugin that declares nothing gets no pre-consent endpoints at all, in
	// particular not a core-hardcoded /status.
	for _, empty := range []json.RawMessage{nil, json.RawMessage(``), json.RawMessage(`{"type":"object"}`), json.RawMessage(`not json`)} {
		if isConsentBootstrapEndpoint(empty, "GET", "/status") {
			t.Errorf("schema %q must not open any endpoint", empty)
		}
	}
}
