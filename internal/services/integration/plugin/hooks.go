package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	ActionAccept                = "accept"
	ActionReject                = "reject"
	ActionQuarantine            = "quarantine"
	ActionAddHeader             = "add_header"
	ActionRewriteRecipientRoute = "rewrite_recipient_route"

	BypassedHeaderName = "X-UrMail-Hook-Bypassed"

	MaxHookTimeout = time.Duration(MaxHookTimeoutMS) * time.Millisecond
)

var (
	ErrInvalidHookStage      = errors.New("plugin: invalid hook stage")
	ErrInvalidHookAction     = errors.New("plugin: invalid hook action")
	ErrBodyMutationForbidden = errors.New("plugin: body and attachment mutation is forbidden in SMTP sync hooks")
	ErrHookFailedClosed      = errors.New("plugin: hook failed with fail-closed policy")
	ErrNilHookInvoker        = errors.New("plugin: nil hook invoker")

	allowedHookActions = map[string]struct{}{
		ActionAccept:                {},
		ActionReject:                {},
		ActionQuarantine:            {},
		ActionAddHeader:             {},
		ActionRewriteRecipientRoute: {},
	}
)

// HookRequest is the immutable envelope/header metadata passed to an SMTP sync hook.
type HookRequest struct {
	TenantID   int64             `json:"tenant_id"`
	Stage      string            `json:"stage"`
	Sender     string            `json:"sender"`
	Recipients []string          `json:"recipients"`
	Headers    map[string]string `json:"headers,omitempty"`
	MessageID  string            `json:"message_id,omitempty"`
	Subject    string            `json:"subject,omitempty"`
}

// HookHeader represents a header to add to the message.
type HookHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// HookResponse is the structured response returned by a plugin SMTP sync hook.
// Any attempt to supply body or attachment fields is explicitly rejected.
type HookResponse struct {
	Action            string          `json:"action"`
	RejectReason      string          `json:"reject_reason,omitempty"`
	AddHeaders        []HookHeader    `json:"add_headers,omitempty"`
	RewriteRecipients []string        `json:"rewrite_recipients,omitempty"`
	Body              *string         `json:"body,omitempty"`
	RawBody           *string         `json:"raw_body,omitempty"`
	MutateBody        *string         `json:"mutate_body,omitempty"`
	Attachments       json.RawMessage `json:"attachments,omitempty"`
}

// HookVerdict is the aggregated outcome of running all hooks for an SMTP stage.
type HookVerdict struct {
	Action              string
	RejectReason        string
	AddedHeaders        []HookHeader
	RewrittenRecipients []string
	BypassedPlugins     []string
}

// HookInvoker dispatches a single synchronous hook call to a plugin endpoint.
type HookInvoker interface {
	Invoke(ctx context.Context, hook HookRecord, req HookRequest) (HookResponse, error)
}

// HookGateway executes registered SMTP synchronous hooks with hard <=3s timeouts,
// fail-open/fail-closed policies, and strict action whitelisting.
type HookGateway struct {
	store   Store
	invoker HookInvoker
}

// NewHookGateway constructs a HookGateway.
func NewHookGateway(store Store, invoker HookInvoker) (*HookGateway, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if invoker == nil {
		return nil, ErrNilHookInvoker
	}
	return &HookGateway{
		store:   store,
		invoker: invoker,
	}, nil
}

// DecodeAndValidateHookResponse decodes a raw JSON hook response and validates
// it against the action whitelist and body-mutation prohibition.
func DecodeAndValidateHookResponse(raw []byte) (HookResponse, error) {
	var resp HookResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&resp); err != nil {
		return HookResponse{}, fmt.Errorf("plugin: decode hook response: %w", err)
	}
	if err := ValidateHookResponse(resp); err != nil {
		return HookResponse{}, err
	}
	return resp, nil
}

// ValidateHookResponse enforces the strict action whitelist and rejects any
// attempt to mutate message body or attachments.
func ValidateHookResponse(resp HookResponse) error {
	if resp.Body != nil || resp.RawBody != nil || resp.MutateBody != nil || len(bytes.TrimSpace(resp.Attachments)) > 0 {
		return ErrBodyMutationForbidden
	}

	actionLower := strings.ToLower(strings.TrimSpace(resp.Action))
	if strings.Contains(actionLower, "body") || strings.Contains(actionLower, "attachment") {
		return fmt.Errorf("%w: action %q", ErrBodyMutationForbidden, resp.Action)
	}
	if _, ok := allowedHookActions[resp.Action]; !ok {
		return fmt.Errorf("%w: %q", ErrInvalidHookAction, resp.Action)
	}

	for _, h := range resp.AddHeaders {
		if strings.TrimSpace(h.Name) == "" || strings.ContainsAny(h.Name, "\r\n:") || strings.ContainsAny(h.Value, "\r\n") {
			return fmt.Errorf("%w: invalid header %q", ErrInvalidHookAction, h.Name)
		}
	}
	return nil
}

// Evaluate runs all enabled hooks registered for the given SMTP stage.
func (g *HookGateway) Evaluate(ctx context.Context, stage string, req HookRequest) (HookVerdict, error) {
	if _, ok := validHookStages[stage]; !ok {
		return HookVerdict{}, fmt.Errorf("%w: %q", ErrInvalidHookStage, stage)
	}

	hooks, err := g.store.ListEnabledHooksByStage(ctx, stage)
	if err != nil {
		return HookVerdict{}, err
	}

	verdict := HookVerdict{
		Action: ActionAccept,
	}

	for _, hook := range hooks {
		timeoutMS := hook.TimeoutMS
		if timeoutMS <= 0 || timeoutMS > MaxHookTimeoutMS {
			timeoutMS = MaxHookTimeoutMS
		}
		timeout := time.Duration(timeoutMS) * time.Millisecond

		hookCtx, cancel := context.WithTimeout(ctx, timeout)
		resp, invokeErr := g.invoker.Invoke(hookCtx, hook, req)
		ctxErr := hookCtx.Err()
		cancel()

		if invokeErr != nil || ctxErr != nil {
			if hook.FailPolicy == FailPolicyClosed {
				cause := invokeErr
				if cause == nil {
					cause = ctxErr
				}
				return HookVerdict{Action: ActionReject, RejectReason: "plugin hook failure"}, fmt.Errorf("%w: plugin %s: %w", ErrHookFailedClosed, hook.PluginID, cause)
			}
			reason := "error"
			if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(invokeErr, context.DeadlineExceeded) {
				reason = "timeout"
			}
			verdict.AddedHeaders = append(verdict.AddedHeaders, HookHeader{
				Name:  BypassedHeaderName,
				Value: fmt.Sprintf("%s; reason=%s", hook.PluginID, reason),
			})
			verdict.BypassedPlugins = append(verdict.BypassedPlugins, hook.PluginID)
			continue
		}

		if err := ValidateHookResponse(resp); err != nil {
			if errors.Is(err, ErrBodyMutationForbidden) {
				return HookVerdict{Action: ActionReject, RejectReason: "forbidden body mutation"}, err
			}
			if hook.FailPolicy == FailPolicyClosed {
				return HookVerdict{Action: ActionReject, RejectReason: "invalid hook response"}, fmt.Errorf("%w: plugin %s: %w", ErrHookFailedClosed, hook.PluginID, err)
			}
			verdict.AddedHeaders = append(verdict.AddedHeaders, HookHeader{
				Name:  BypassedHeaderName,
				Value: fmt.Sprintf("%s; reason=invalid_response", hook.PluginID),
			})
			verdict.BypassedPlugins = append(verdict.BypassedPlugins, hook.PluginID)
			continue
		}

		switch resp.Action {
		case ActionAccept:
			continue
		case ActionAddHeader:
			verdict.AddedHeaders = append(verdict.AddedHeaders, resp.AddHeaders...)
		case ActionRewriteRecipientRoute:
			verdict.RewrittenRecipients = append([]string(nil), resp.RewriteRecipients...)
		case ActionQuarantine:
			verdict.Action = ActionQuarantine
			return verdict, nil
		case ActionReject:
			verdict.Action = ActionReject
			verdict.RejectReason = resp.RejectReason
			return verdict, nil
		}
	}

	return verdict, nil
}
