package urmail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OAuthAuthorizationServerMetadata describes RFC 8414 /.well-known/oauth-authorization-server.
type OAuthAuthorizationServerMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint,omitempty"`
	RegistrationEndpoint              string   `json:"registration_endpoint,omitempty"`
	DeviceAuthorizationEndpoint       string   `json:"device_authorization_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported,omitempty"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported,omitempty"`
	ScopesSupported                   []string `json:"scopes_supported,omitempty"`
}

// OAuthProtectedResourceMetadata describes RFC 9728 /.well-known/oauth-protected-resource.
type OAuthProtectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ScopesSupported        []string `json:"scopes_supported,omitempty"`
}

// OAuthDeviceCodeRequest requests an RFC 8628 device authorization code pair.
type OAuthDeviceCodeRequest struct {
	ClientID string `json:"client_id"`
	Scope    string `json:"scope,omitempty"`
}

// OAuthDeviceCodeResponse is returned by POST /api/open/v1/oauth/device/code.
type OAuthDeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// OAuthDeviceApproveRequest approves or denies an RFC 8628 user code.
type OAuthDeviceApproveRequest struct {
	UserCode string `json:"user_code"`
	Approved *bool  `json:"approved,omitempty"`
}

// OAuthDeviceApproveResponse is returned by POST /api/open/v1/oauth/device/approve.
type OAuthDeviceApproveResponse struct {
	Status   string `json:"status"`
	UserCode string `json:"user_code"`
	ClientID string `json:"client_id"`
}

// LinkedAccount represents a local or external mail account linked to an account profile.
type LinkedAccount struct {
	ID               int64      `json:"id"`
	AccountProfileID int64      `json:"account_profile_id"`
	Provider         string     `json:"provider"`
	EmailAddress     string     `json:"email_address"`
	LocalMailboxID   *int64     `json:"local_mailbox_id,omitempty"`
	IMAPHost         string     `json:"imap_host,omitempty"`
	IMAPPort         int        `json:"imap_port,omitempty"`
	SMTPHost         string     `json:"smtp_host,omitempty"`
	SMTPPort         int        `json:"smtp_port,omitempty"`
	SyncWindowDays   int        `json:"sync_window_days"`
	AIConsentGranted bool       `json:"ai_consent_granted"`
	AdminDisabled    bool       `json:"admin_disabled,omitempty"`
	Status           string     `json:"status"`
	LastSyncAt       *time.Time `json:"last_sync_at,omitempty"`
	LastError        string     `json:"last_error,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// LinkedAccountListResponse is returned by GET /api/open/v1/profile/linked-accounts.
type LinkedAccountListResponse struct {
	Items []LinkedAccount `json:"items"`
}

// CreateLinkedAccountRequest links an external mail account to the caller's profile.
type CreateLinkedAccountRequest struct {
	Provider               string `json:"provider"`
	EmailAddress           string `json:"email_address"`
	IMAPHost               string `json:"imap_host,omitempty"`
	IMAPPort               int    `json:"imap_port,omitempty"`
	SMTPHost               string `json:"smtp_host,omitempty"`
	SMTPPort               int    `json:"smtp_port,omitempty"`
	Username               string `json:"username,omitempty"`
	Password               string `json:"password,omitempty"`
	OAuthAuthorizationCode string `json:"oauth_authorization_code,omitempty"`
	SyncWindowDays         int    `json:"sync_window_days,omitempty"`
	AIConsentGranted       bool   `json:"ai_consent_granted,omitempty"`
}

// ExternalOAuthApp represents an admin-configured BYO Google/Microsoft OAuth app.
type ExternalOAuthApp struct {
	ID          int64     `json:"id"`
	Provider    string    `json:"provider"`
	ClientID    string    `json:"client_id"`
	Enabled     bool      `json:"enabled"`
	RedirectURI string    `json:"redirect_uri"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ExternalOAuthAppListResponse is returned by GET /api/open/v1/admin/external-oauth-apps.
type ExternalOAuthAppListResponse struct {
	Items []ExternalOAuthApp `json:"items"`
}

// UpsertExternalOAuthAppRequest creates or updates a BYO external OAuth app.
type UpsertExternalOAuthAppRequest struct {
	Provider     string `json:"provider"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Enabled      *bool  `json:"enabled,omitempty"`
	RedirectURI  string `json:"redirect_uri,omitempty"`
}

// --- Client BFF (/api/client/v1) models ---

// ClientSyncDeltaQuery configures query parameters for GET /api/client/v1/sync/delta.
type ClientSyncDeltaQuery struct {
	Cursor    string
	Limit     int
	AccountID int64
	Folder    string
}

// EncodeQuery returns URL query values for ClientSyncDeltaQuery.
func (q ClientSyncDeltaQuery) EncodeQuery() url.Values {
	v := url.Values{}
	if q.Cursor != "" {
		v.Set("cursor", q.Cursor)
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.AccountID > 0 {
		v.Set("account_id", strconv.FormatInt(q.AccountID, 10))
	}
	if q.Folder != "" {
		v.Set("folder", q.Folder)
	}
	return v
}

// AccountSyncState describes per-account sync status in ClientSyncDeltaResponse.
type AccountSyncState struct {
	LinkedAccountID int64  `json:"linked_account_id"`
	Provider        string `json:"provider"`
	DisplayAddress  string `json:"display_address,omitempty"`
	ResetRequired   bool   `json:"reset_required"`
	ResetReason     string `json:"reset_reason,omitempty"`
}

// ClientSyncChangeItem represents a single message metadata delta entry.
type ClientSyncChangeItem struct {
	LinkedAccountID int64     `json:"linked_account_id"`
	Provider        string    `json:"provider"`
	MessageID       string    `json:"message_id"`
	Folder          string    `json:"folder"`
	UID             int64     `json:"uid,omitempty"`
	ModSeq          int64     `json:"modseq"`
	Subject         string    `json:"subject,omitempty"`
	From            string    `json:"from,omitempty"`
	Snippet         string    `json:"snippet,omitempty"`
	Flags           []string  `json:"flags,omitempty"`
	Deleted         bool      `json:"deleted"`
	ReceivedAt      time.Time `json:"received_at"`
}

// ClientSyncDeltaResponse is returned by GET /api/client/v1/sync/delta.
type ClientSyncDeltaResponse struct {
	AccountProfileID int64                  `json:"account_profile_id"`
	Cursor           string                 `json:"cursor,omitempty"`
	NextCursor       string                 `json:"next_cursor"`
	HasMore          bool                   `json:"has_more"`
	ResetRequired    bool                   `json:"reset_required"`
	Accounts         []AccountSyncState     `json:"accounts"`
	Changes          []ClientSyncChangeItem `json:"changes"`
	ServerTime       time.Time              `json:"server_time"`
}

// ClientSyncBatchOperation represents a single offline mutation in POST /api/client/v1/sync/batch.
type ClientSyncBatchOperation struct {
	OpID            string `json:"op_id"`
	LinkedAccountID int64  `json:"linked_account_id"`
	MessageID       string `json:"message_id"`
	Action          string `json:"action"`
	TargetFolder    string `json:"target_folder,omitempty"`
	ExpectedModSeq  int64  `json:"expected_modseq,omitempty"`
	ClientTS        string `json:"client_ts,omitempty"`
}

// ClientSyncBatchRequest is the request payload for POST /api/client/v1/sync/batch.
type ClientSyncBatchRequest struct {
	AccountProfileID int64                      `json:"account_profile_id,omitempty"`
	Operations       []ClientSyncBatchOperation `json:"operations"`
}

// ClientSyncBatchOperationResult reports the server-authoritative outcome of one operation.
type ClientSyncBatchOperationResult struct {
	OpID         string   `json:"op_id"`
	Status       string   `json:"status"`
	ServerModSeq int64    `json:"server_modseq,omitempty"`
	ServerFolder string   `json:"server_folder,omitempty"`
	ServerFlags  []string `json:"server_flags,omitempty"`
	ErrorCode    string   `json:"error_code,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

// ClientSyncBatchResponse is returned by POST /api/client/v1/sync/batch.
type ClientSyncBatchResponse struct {
	AccountProfileID int64                            `json:"account_profile_id"`
	Applied          int                              `json:"applied"`
	Results          []ClientSyncBatchOperationResult `json:"results"`
	NextCursor       string                           `json:"next_cursor,omitempty"`
}

// ClientEventsTicketRequest is the request payload for POST /api/client/v1/events/ticket.
type ClientEventsTicketRequest struct {
	Transport        string `json:"transport,omitempty"`
	AccountProfileID int64  `json:"account_profile_id,omitempty"`
}

// ClientEventsTicketResponse is returned by POST /api/client/v1/events/ticket.
type ClientEventsTicketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresIn int64     `json:"expires_in"`
	ExpiresAt time.Time `json:"expires_at"`
	Transport string    `json:"transport"`
	Origin    string    `json:"origin"`
}

// ClientRegisterDeviceRequest is the request payload for POST /api/client/v1/devices.
type ClientRegisterDeviceRequest struct {
	AccountProfileID int64  `json:"account_profile_id,omitempty"`
	DeviceID         string `json:"device_id"`
	Platform         string `json:"platform"`
	DeviceName       string `json:"device_name,omitempty"`
	AppVersion       string `json:"app_version,omitempty"`
	PushProvider     string `json:"push_provider"`
	PushToken        string `json:"push_token,omitempty"`
	EndpointURL      string `json:"endpoint_url,omitempty"`
}

// ClientDeviceRegistration is returned by POST /api/client/v1/devices.
type ClientDeviceRegistration struct {
	AccountProfileID int64     `json:"account_profile_id"`
	DeviceID         string    `json:"device_id"`
	Platform         string    `json:"platform"`
	DeviceName       string    `json:"device_name,omitempty"`
	AppVersion       string    `json:"app_version,omitempty"`
	PushProvider     string    `json:"push_provider"`
	RegisteredAt     time.Time `json:"registered_at"`
}

// originBaseURL returns scheme://host from c.baseURL.
func (c *Client) originBaseURL() (string, error) {
	parsed, err := url.Parse(c.baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("urmail: invalid baseURL %q", c.baseURL)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// doAbsolute executes an HTTP request against an absolute URL using the client's auth & error handling.
func (c *Client) doAbsolute(ctx context.Context, method, rawURL string, reqBody, out any, opts ...RequestOption) error {
	cfg := requestConfig{
		headers: make(http.Header),
		query:   make(url.Values),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	fullURL := rawURL
	if len(cfg.query) > 0 {
		sep := "?"
		if strings.Contains(fullURL, "?") {
			sep = "&"
		}
		fullURL += sep + cfg.query.Encode()
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("urmail: marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
		cfg.headers.Set("Content-Type", "application/json")
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return fmt.Errorf("urmail: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json, application/problem+json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, vs := range cfg.headers {
		for _, v := range vs {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("urmail: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("urmail: read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeProblemError(resp.StatusCode, resp.Header.Get("Content-Type"), respBytes)
	}

	if out == nil || len(respBytes) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return fmt.Errorf("urmail: decode response: %w", err)
	}
	return nil
}

// GetOAuthAuthorizationServerMetadata fetches /.well-known/oauth-authorization-server.
func (c *Client) GetOAuthAuthorizationServerMetadata(ctx context.Context) (OAuthAuthorizationServerMetadata, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return OAuthAuthorizationServerMetadata{}, err
	}
	var out OAuthAuthorizationServerMetadata
	err = c.doAbsolute(ctx, http.MethodGet, origin+"/.well-known/oauth-authorization-server", nil, &out)
	return out, err
}

// GetOAuthProtectedResourceMetadata fetches /.well-known/oauth-protected-resource.
func (c *Client) GetOAuthProtectedResourceMetadata(ctx context.Context) (OAuthProtectedResourceMetadata, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return OAuthProtectedResourceMetadata{}, err
	}
	var out OAuthProtectedResourceMetadata
	err = c.doAbsolute(ctx, http.MethodGet, origin+"/.well-known/oauth-protected-resource", nil, &out)
	return out, err
}

// RequestDeviceCode requests an RFC 8628 device code pair via POST /api/open/v1/oauth/device/code.
func (c *Client) RequestDeviceCode(ctx context.Context, req OAuthDeviceCodeRequest, opts ...RequestOption) (OAuthDeviceCodeResponse, error) {
	var out OAuthDeviceCodeResponse
	err := c.Post(ctx, "/oauth/device/code", req, &out, opts...)
	return out, err
}

// ApproveDeviceCode approves or denies a device user code via POST /api/open/v1/oauth/device/approve.
func (c *Client) ApproveDeviceCode(ctx context.Context, req OAuthDeviceApproveRequest, opts ...RequestOption) (OAuthDeviceApproveResponse, error) {
	var out OAuthDeviceApproveResponse
	err := c.Post(ctx, "/oauth/device/approve", req, &out, opts...)
	return out, err
}

// RevokeOAuthDevice revokes a registered OAuth device via DELETE /api/open/v1/oauth/devices/{device_id}.
func (c *Client) RevokeOAuthDevice(ctx context.Context, deviceID string, opts ...RequestOption) error {
	return c.Delete(ctx, "/oauth/devices/"+url.PathEscape(deviceID), nil, opts...)
}

// ListLinkedAccounts lists linked mail accounts via GET /api/open/v1/profile/linked-accounts.
func (c *Client) ListLinkedAccounts(ctx context.Context, opts ...RequestOption) (LinkedAccountListResponse, error) {
	var out LinkedAccountListResponse
	err := c.Get(ctx, "/profile/linked-accounts", &out, opts...)
	return out, err
}

// CreateLinkedAccount links an external mail account via POST /api/open/v1/profile/linked-accounts.
func (c *Client) CreateLinkedAccount(ctx context.Context, req CreateLinkedAccountRequest, opts ...RequestOption) (LinkedAccount, error) {
	var out LinkedAccount
	err := c.Post(ctx, "/profile/linked-accounts", req, &out, opts...)
	return out, err
}

// ListExternalOAuthApps lists admin-configured BYO external OAuth apps via GET /api/open/v1/admin/external-oauth-apps.
func (c *Client) ListExternalOAuthApps(ctx context.Context, opts ...RequestOption) (ExternalOAuthAppListResponse, error) {
	var out ExternalOAuthAppListResponse
	err := c.Get(ctx, "/admin/external-oauth-apps", &out, opts...)
	return out, err
}

// UpsertExternalOAuthApp creates or updates a BYO external OAuth app via PUT /api/open/v1/admin/external-oauth-apps.
func (c *Client) UpsertExternalOAuthApp(ctx context.Context, req UpsertExternalOAuthAppRequest, opts ...RequestOption) (ExternalOAuthApp, error) {
	var out ExternalOAuthApp
	err := c.Do(ctx, http.MethodPut, "/admin/external-oauth-apps", req, &out, opts...)
	return out, err
}

// GetClientSyncDelta fetches incremental sync deltas from GET /api/client/v1/sync/delta.
func (c *Client) GetClientSyncDelta(ctx context.Context, query ClientSyncDeltaQuery, opts ...RequestOption) (ClientSyncDeltaResponse, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return ClientSyncDeltaResponse{}, err
	}
	var out ClientSyncDeltaResponse
	allOpts := append([]RequestOption{WithQuery(query.EncodeQuery())}, opts...)
	err = c.doAbsolute(ctx, http.MethodGet, origin+"/api/client/v1/sync/delta", nil, &out, allOpts...)
	return out, err
}

// ApplyClientSyncBatch submits offline mutations to POST /api/client/v1/sync/batch.
func (c *Client) ApplyClientSyncBatch(ctx context.Context, req ClientSyncBatchRequest, idempotencyKey string, opts ...RequestOption) (ClientSyncBatchResponse, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return ClientSyncBatchResponse{}, err
	}
	var out ClientSyncBatchResponse
	allOpts := append([]RequestOption{WithIdempotencyKey(idempotencyKey)}, opts...)
	err = c.doAbsolute(ctx, http.MethodPost, origin+"/api/client/v1/sync/batch", req, &out, allOpts...)
	return out, err
}

// CreateClientEventsTicket requests a short-lived SSE/WS ticket via POST /api/client/v1/events/ticket.
func (c *Client) CreateClientEventsTicket(ctx context.Context, req ClientEventsTicketRequest, opts ...RequestOption) (ClientEventsTicketResponse, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return ClientEventsTicketResponse{}, err
	}
	var out ClientEventsTicketResponse
	err = c.doAbsolute(ctx, http.MethodPost, origin+"/api/client/v1/events/ticket", req, &out, opts...)
	return out, err
}

// RegisterClientDevice registers a client device for wake push via POST /api/client/v1/devices.
func (c *Client) RegisterClientDevice(ctx context.Context, req ClientRegisterDeviceRequest, opts ...RequestOption) (ClientDeviceRegistration, error) {
	origin, err := c.originBaseURL()
	if err != nil {
		return ClientDeviceRegistration{}, err
	}
	var out ClientDeviceRegistration
	err = c.doAbsolute(ctx, http.MethodPost, origin+"/api/client/v1/devices", req, &out, opts...)
	return out, err
}

// DeleteClientDevice unregisters a client device via DELETE /api/client/v1/devices/{device_id}.
func (c *Client) DeleteClientDevice(ctx context.Context, deviceID string, opts ...RequestOption) error {
	origin, err := c.originBaseURL()
	if err != nil {
		return err
	}
	return c.doAbsolute(ctx, http.MethodDelete, origin+"/api/client/v1/devices/"+url.PathEscape(deviceID), nil, nil, opts...)
}
