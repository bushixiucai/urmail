package mcp

import (
	"bufio"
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
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

// ServeStdio runs the line-delimited JSON-RPC 2.0 MCP loop over in/out.
// Diagnostic output must never be written to out.
func (s *Server) ServeStdio(ctx context.Context, p principal.Principal, in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("mcp: stdio reader and writer are required")
	}

	reader := bufio.NewReader(in)
	var writeMu sync.Mutex

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			resp, handleErr := s.HandleJSONRPC(ctx, p, bytes.TrimSpace(line))
			if handleErr != nil {
				return handleErr
			}
			if resp != nil {
				encoded, marshalErr := json.Marshal(resp)
				if marshalErr != nil {
					return fmt.Errorf("mcp: marshal stdio response: %w", marshalErr)
				}
				writeMu.Lock()
				_, writeErr := out.Write(append(encoded, '\n'))
				writeMu.Unlock()
				if writeErr != nil {
					return fmt.Errorf("mcp: write stdio response: %w", writeErr)
				}
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("mcp: read stdio: %w", err)
		}
	}
}

// HTTPBackend implements Backend against a remote urMail /api/open/v1 server
// using a Bearer token (urp_, urk_, or OAuth access token).
type HTTPBackend struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// NewHTTPBackend constructs an HTTPBackend targeting baseURL with bearer token.
func NewHTTPBackend(baseURL, token string) *HTTPBackend {
	return &HTTPBackend{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (b *HTTPBackend) client() *http.Client {
	if b.HTTPClient != nil {
		return b.HTTPClient
	}
	return http.DefaultClient
}

func (b *HTTPBackend) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	if b.BaseURL == "" {
		return errors.New("mcp http backend: base URL is empty")
	}

	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, b.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.Token != "" {
		req.Header.Set("Authorization", "Bearer "+b.Token)
	}

	resp, err := b.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("open api %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if respBody != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, respBody); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

func mailboxPrefix(p principal.Principal) string {
	if p.MailboxID > 0 {
		return "/api/open/v1/mailboxes/" + strconv.FormatInt(p.MailboxID, 10)
	}
	return "/api/open/v1/mailboxes/me"
}

// SearchMessages queries messages in the user's mailbox via Open API.
func (b *HTTPBackend) SearchMessages(ctx context.Context, p principal.Principal, in SearchMessagesInput) (*SearchMessagesOutput, error) {
	q := url.Values{}
	q.Set("q", in.Query)
	if in.Folder != "" {
		q.Set("folder", in.Folder)
	}
	if in.Limit > 0 {
		q.Set("limit", strconv.Itoa(in.Limit))
	}
	var out SearchMessagesOutput
	if err := b.doJSON(ctx, http.MethodGet, mailboxPrefix(p)+"/messages?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReadThread fetches a full email thread by ID via Open API.
func (b *HTTPBackend) ReadThread(ctx context.Context, p principal.Principal, in ReadThreadInput) (*ReadThreadOutput, error) {
	var out ReadThreadOutput
	path := mailboxPrefix(p) + "/threads/" + url.PathEscape(in.ThreadID)
	if err := b.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateDraft creates a draft email message via Open API.
func (b *HTTPBackend) CreateDraft(ctx context.Context, p principal.Principal, in CreateDraftInput) (*CreateDraftOutput, error) {
	var out CreateDraftOutput
	if err := b.doJSON(ctx, http.MethodPost, mailboxPrefix(p)+"/drafts", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LabelMessage adds or removes labels on a message via Open API.
func (b *HTTPBackend) LabelMessage(ctx context.Context, p principal.Principal, in LabelMessageInput) (*LabelMessageOutput, error) {
	var out LabelMessageOutput
	path := mailboxPrefix(p) + "/messages/" + url.PathEscape(in.MessageID) + "/labels"
	if err := b.doJSON(ctx, http.MethodPatch, path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SendMessage sends an email message via Open API.
func (b *HTTPBackend) SendMessage(ctx context.Context, _ principal.Principal, in SendMessageInput) (*SendMessageOutput, error) {
	var out SendMessageOutput
	if err := b.doJSON(ctx, http.MethodPost, "/api/open/v1/messages/send", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteMessage moves a message to trash or permanently deletes it via Open API.
func (b *HTTPBackend) DeleteMessage(ctx context.Context, p principal.Principal, in DeleteMessageInput) (*DeleteMessageOutput, error) {
	var out DeleteMessageOutput
	path := mailboxPrefix(p) + "/messages/" + url.PathEscape(in.MessageID)
	if in.Permanent {
		path += "?permanent=true"
	}
	if err := b.doJSON(ctx, http.MethodDelete, path, nil, &out); err != nil {
		return nil, err
	}
	if out.MessageID == "" {
		out.MessageID = in.MessageID
		out.Deleted = true
	}
	return &out, nil
}

// IsKnownRecipient checks whether email is a known recipient for the mailbox.
func (b *HTTPBackend) IsKnownRecipient(ctx context.Context, p principal.Principal, email string) (bool, error) {
	var resp struct {
		Known bool `json:"known"`
	}
	path := mailboxPrefix(p) + "/contacts/known?email=" + url.QueryEscape(email)
	if err := b.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return false, err
	}
	return resp.Known, nil
}

// ListDomains lists configured mail domains via Open API.
func (b *HTTPBackend) ListDomains(ctx context.Context, _ principal.Principal, in ListDomainsInput) (*ListDomainsOutput, error) {
	q := url.Values{}
	if in.Limit > 0 {
		q.Set("limit", strconv.Itoa(in.Limit))
	}
	if in.Cursor != "" {
		q.Set("cursor", in.Cursor)
	}
	path := "/api/open/v1/domains"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out ListDomainsOutput
	if err := b.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeliveryQueueStatus retrieves the outbound delivery queue summary via Open API.
func (b *HTTPBackend) DeliveryQueueStatus(ctx context.Context, _ principal.Principal) (*DeliveryQueueStatusOutput, error) {
	var out DeliveryQueueStatusOutput
	if err := b.doJSON(ctx, http.MethodGet, "/api/open/v1/ops/delivery/queue", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SystemHealth retrieves system health status via Open API.
func (b *HTTPBackend) SystemHealth(ctx context.Context, _ principal.Principal) (*SystemHealthOutput, error) {
	var out SystemHealthOutput
	if err := b.doJSON(ctx, http.MethodGet, "/api/open/v1/ops/health", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
