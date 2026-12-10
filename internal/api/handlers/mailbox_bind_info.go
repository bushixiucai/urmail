package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// bindInfoRPCPath is the plugin-relative RPC the core calls (POST, through the
// plugin host) right after minting a bind token. It is a generic contract for
// every account-linking plugin: the plugin answers how the token should be
// presented to the user. A plugin without it simply returns 404 and the token
// is shown as plain text.
//
// Request body:  {"token": "<one-time bind token>"}
// Response body: {"deep_link_url": "...", "bind_command": "...", "bind_hint": "..."}
// (all fields optional).
const bindInfoRPCPath = "/bind-info"

const (
	bindInfoTimeout     = 3 * time.Second
	maxBindInfoResponse = 16 << 10
	maxBindURLLen       = 2048
	maxBindTextLen      = 512
)

// pluginBindInfo is the sanitized presentation data a plugin supplies for a
// freshly minted bind token. The core only relays it; it never interprets it.
type pluginBindInfo struct {
	DeepLinkURL string
	BindCommand string
	BindHint    string
}

func (b pluginBindInfo) empty() bool {
	return b.DeepLinkURL == "" && b.BindCommand == "" && b.BindHint == ""
}

// applyTo adds the generic presentation fields to the bind-token response. The
// deep_link / command / instructions keys are deprecated aliases kept for
// clients that predate the *_url / bind_* names.
func (b pluginBindInfo) applyTo(resp map[string]any) {
	if b.DeepLinkURL != "" {
		resp["deep_link_url"] = b.DeepLinkURL
		resp["deep_link"] = b.DeepLinkURL
	}
	if b.BindCommand != "" {
		resp["bind_command"] = b.BindCommand
		resp["command"] = b.BindCommand
	}
	if b.BindHint != "" {
		resp["bind_hint"] = b.BindHint
		resp["instructions"] = b.BindHint
	}
}

// sanitizeBindURL only accepts absolute https URLs so a plugin can never inject
// a javascript:/data: link into the page.
func sanitizeBindURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxBindURLLen {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	return raw
}

func sanitizeBindText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxBindTextLen {
		return ""
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return raw
}

func parseBindInfo(body []byte) pluginBindInfo {
	var raw struct {
		DeepLinkURL string `json:"deep_link_url"`
		BindCommand string `json:"bind_command"`
		BindHint    string `json:"bind_hint"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return pluginBindInfo{}
	}
	return pluginBindInfo{
		DeepLinkURL: sanitizeBindURL(raw.DeepLinkURL),
		BindCommand: sanitizeBindText(raw.BindCommand),
		BindHint:    sanitizeBindText(raw.BindHint),
	}
}

// fetchBindInfo asks the plugin how to present token. It is strictly
// best-effort: any failure yields an empty result and the caller still returns
// the token.
func (h *MailboxConnectedAppsHandler) fetchBindInfo(ctx context.Context, pluginID, token string, tenantID, mailboxID int64) pluginBindInfo {
	baseURL := strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	if baseURL == "" || !pluginSlugPattern.MatchString(pluginID) {
		return pluginBindInfo{}
	}
	payload, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return pluginBindInfo{}
	}
	callReq, err := json.Marshal(plugingo.HTTPRequest{
		Method: http.MethodPost,
		Path:   bindInfoRPCPath,
		Headers: map[string]string{
			"Content-Type":        "application/json",
			"X-Urmail-Mailbox-ID": strconv.FormatInt(mailboxID, 10),
			"X-Urmail-Tenant-ID":  strconv.FormatInt(tenantID, 10),
		},
		BodyB64: base64.StdEncoding.EncodeToString(payload),
	})
	if err != nil {
		return pluginBindInfo{}
	}
	cctx, cancel := context.WithTimeout(ctx, bindInfoTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, baseURL+"/_internal/call/"+url.PathEscape(pluginID), bytes.NewReader(callReq))
	if err != nil {
		return pluginBindInfo{}
	}
	req.Header.Set("Content-Type", "application/json")
	if sec := strings.TrimSpace(h.InternalSecret); sec != "" {
		req.Header.Set("X-Internal-Secret", sec)
		req.Header.Set("X-Urmail-Internal-Secret", sec)
	}
	client := h.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: bindInfoTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return pluginBindInfo{}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return pluginBindInfo{}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBindInfoResponse))
	if err != nil {
		return pluginBindInfo{}
	}
	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(raw, &pluginResp); err != nil || pluginResp.Status < 200 || pluginResp.Status >= 300 || pluginResp.BodyB64 == "" {
		return pluginBindInfo{}
	}
	body, err := base64.StdEncoding.DecodeString(pluginResp.BodyB64)
	if err != nil {
		return pluginBindInfo{}
	}
	return parseBindInfo(body)
}
