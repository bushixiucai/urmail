// Package urmail provides the official Go client SDK for the urMail.cn Open API v1.
package urmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultUserAgent = "urmail-go-sdk/1.0"
	defaultTimeout   = 30 * time.Second
)

// ProblemError represents an RFC 9457 Problem Details error response with urMail extensions.
type ProblemError struct {
	Type       string         `json:"type"`
	Title      string         `json:"title"`
	Status     int            `json:"status"`
	Detail     string         `json:"detail,omitempty"`
	Instance   string         `json:"instance,omitempty"`
	Code       string         `json:"code,omitempty"`
	I18nKey    string         `json:"i18n_key,omitempty"`
	I18nParams map[string]any `json:"i18n_params,omitempty"`
	RequestID  string         `json:"request_id,omitempty"`
}

// Error implements the error interface.
func (e *ProblemError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Detail != "" {
		return fmt.Sprintf("urmail: %d %s (%s): %s", e.Status, e.Title, e.Code, e.Detail)
	}
	if e.Code != "" {
		return fmt.Sprintf("urmail: %d %s (%s)", e.Status, e.Title, e.Code)
	}
	return fmt.Sprintf("urmail: %d %s", e.Status, e.Title)
}

// PageInfo describes cursor-based pagination metadata.
type PageInfo struct {
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// PageParams configures cursor pagination query parameters.
type PageParams struct {
	Cursor string
	Limit  int
}

// EncodeQuery returns URL query values for cursor and limit when set.
func (p PageParams) EncodeQuery() url.Values {
	q := url.Values{}
	if p.Cursor != "" {
		q.Set("cursor", p.Cursor)
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return q
}

// Page represents a cursor-paginated response envelope.
type Page[T any] struct {
	Items    []T      `json:"items"`
	PageInfo PageInfo `json:"page_info"`
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithHTTPClient overrides the underlying http.Client.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithUserAgent overrides the User-Agent header sent on requests.
func WithUserAgent(ua string) ClientOption {
	return func(c *Client) {
		if strings.TrimSpace(ua) != "" {
			c.userAgent = strings.TrimSpace(ua)
		}
	}
}

// RequestOption configures an individual API request.
type RequestOption func(*requestConfig)

type requestConfig struct {
	headers http.Header
	query   url.Values
}

// WithIdempotencyKey sets the Idempotency-Key header on a mutating request.
func WithIdempotencyKey(key string) RequestOption {
	return func(cfg *requestConfig) {
		if strings.TrimSpace(key) != "" {
			cfg.headers.Set("Idempotency-Key", strings.TrimSpace(key))
		}
	}
}

// WithIfMatch sets the If-Match header for optimistic concurrency control.
func WithIfMatch(etag string) RequestOption {
	return func(cfg *requestConfig) {
		if strings.TrimSpace(etag) != "" {
			cfg.headers.Set("If-Match", strings.TrimSpace(etag))
		}
	}
}

// WithHeader sets an arbitrary HTTP header on the request.
func WithHeader(key, value string) RequestOption {
	return func(cfg *requestConfig) {
		if strings.TrimSpace(key) != "" {
			cfg.headers.Set(key, value)
		}
	}
}

// WithQuery sets query parameters on the request.
func WithQuery(values url.Values) RequestOption {
	return func(cfg *requestConfig) {
		for k, vs := range values {
			for _, v := range vs {
				cfg.query.Add(k, v)
			}
		}
	}
}

// Client is an HTTP client for the urMail.cn Open API v1.
// It supports Bearer authentication with API keys (urk_*), PATs (urp_*), and OAuth tokens.
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
}

// NewClient constructs a new urMail Open API Client.
// baseURL should point to the API base (e.g. "https://mail.example.com/api/open/v1").
func NewClient(baseURL, bearerToken string, opts ...ClientOption) (*Client, error) {
	trimmedURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedURL == "" {
		return nil, errors.New("urmail: baseURL is required")
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("urmail: invalid baseURL %q", baseURL)
	}

	c := &Client{
		baseURL:   trimmedURL,
		token:     strings.TrimSpace(bearerToken),
		userAgent: defaultUserAgent,
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

// SetBearerToken updates the Bearer token (e.g. after OAuth token refresh).
func (c *Client) SetBearerToken(token string) {
	c.token = strings.TrimSpace(token)
}

// Get performs an HTTP GET request and decodes the JSON response into out.
func (c *Client) Get(ctx context.Context, path string, out any, opts ...RequestOption) error {
	return c.Do(ctx, http.MethodGet, path, nil, out, opts...)
}

// Post performs an HTTP POST request with a JSON body and decodes the JSON response into out.
func (c *Client) Post(ctx context.Context, path string, body, out any, opts ...RequestOption) error {
	return c.Do(ctx, http.MethodPost, path, body, out, opts...)
}

// Patch performs an HTTP PATCH request with a JSON body and decodes the JSON response into out.
func (c *Client) Patch(ctx context.Context, path string, body, out any, opts ...RequestOption) error {
	return c.Do(ctx, http.MethodPatch, path, body, out, opts...)
}

// Delete performs an HTTP DELETE request and optionally decodes the response into out.
func (c *Client) Delete(ctx context.Context, path string, out any, opts ...RequestOption) error {
	return c.Do(ctx, http.MethodDelete, path, nil, out, opts...)
}

// Do executes an HTTP request against the urMail Open API, encoding reqBody as JSON
// (when non-nil), applying Bearer auth and RequestOptions, and decoding RFC 9457
// ProblemError responses on non-2xx status codes.
func (c *Client) Do(ctx context.Context, method, path string, reqBody, out any, opts ...RequestOption) error {
	cfg := requestConfig{
		headers: make(http.Header),
		query:   make(url.Values),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	fullURL := c.baseURL + "/" + strings.TrimLeft(path, "/")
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

// MetaResponse describes the /meta endpoint response.
type MetaResponse struct {
	API      string `json:"api"`
	Service  string `json:"service"`
	Status   string `json:"status"`
	TenantID *int64 `json:"tenant_id,omitempty"`
	UserID   *int64 `json:"user_id,omitempty"`
	AuthType string `json:"auth_type,omitempty"`
	Role     string `json:"role,omitempty"`
}

// GetMeta fetches /api/open/v1/meta.
func (c *Client) GetMeta(ctx context.Context) (MetaResponse, error) {
	var out MetaResponse
	err := c.Do(ctx, http.MethodGet, "/meta", nil, &out)
	return out, err
}

func decodeProblemError(status int, contentType string, body []byte) error {
	var prob ProblemError
	if len(body) > 0 && (strings.Contains(contentType, "application/problem+json") || strings.Contains(contentType, "application/json")) {
		if err := json.Unmarshal(body, &prob); err == nil && (prob.Title != "" || prob.Type != "" || prob.Code != "") {
			if prob.Status == 0 {
				prob.Status = status
			}
			return &prob
		}
	}
	return &ProblemError{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
		Detail: strings.TrimSpace(string(body)),
	}
}

// Pager iterates through cursor-paginated endpoints.
type Pager[T any] struct {
	fetch      func(ctx context.Context, params PageParams) (Page[T], error)
	nextCursor string
	limit      int
	started    bool
	done       bool
}

// NewPager creates a cursor Pager using the provided page-fetching function.
func NewPager[T any](limit int, fetch func(ctx context.Context, params PageParams) (Page[T], error)) *Pager[T] {
	return &Pager[T]{
		fetch: fetch,
		limit: limit,
	}
}

// Next fetches the next page of items. It returns (nil, false, nil) when no more pages remain.
func (p *Pager[T]) Next(ctx context.Context) ([]T, bool, error) {
	if p.done {
		return nil, false, nil
	}
	params := PageParams{Limit: p.limit}
	if p.started {
		params.Cursor = p.nextCursor
	}
	p.started = true

	page, err := p.fetch(ctx, params)
	if err != nil {
		return nil, false, err
	}
	if !page.PageInfo.HasMore || page.PageInfo.NextCursor == "" {
		p.done = true
	} else {
		p.nextCursor = page.PageInfo.NextCursor
	}
	return page.Items, true, nil
}

// ListAll collects all pages from fetch into a single slice.
func ListAll[T any](ctx context.Context, limit int, fetch func(ctx context.Context, params PageParams) (Page[T], error)) ([]T, error) {
	pager := NewPager(limit, fetch)
	var all []T
	for {
		items, ok, err := pager.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		all = append(all, items...)
	}
	return all, nil
}
