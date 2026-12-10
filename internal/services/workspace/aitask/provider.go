package aitask

import (
	"context"
	"encoding/json"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// HostProvider speaks the v5 AI contract over the authenticated host client.
type HostProvider struct {
	Client interface {
		Call(context.Context, string, plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
	}
}

func (p HostProvider) call(ctx context.Context, who Owner, app, task, phase, id string, body, out any) error {
	if p.Client == nil {
		return ErrDisabled
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	res, err := p.Client.Call(ctx, app, plugingo.ProviderRequest{Contract: plugingo.ProviderAITask, ID: task, Operation: phase, RequestID: id, MailboxID: who.MailboxID, Payload: raw})
	if err != nil {
		return err
	}
	if !res.OK {
		return ErrProvider
	}
	if err = json.Unmarshal(res.Data, out); err != nil {
		return ErrProvider
	}
	return nil
}

// Resolve obtains an execution destination and maximum charge without sending content.
func (p HostProvider) Resolve(ctx context.Context, who Owner, app, task string, inputBytes int) (r Resolution, err error) {
	err = p.call(ctx, who, app, task, "resolve", "", map[string]int{"input_bytes": inputBytes}, &r)
	return
}

// Execute dispatches an authorized input against the previously resolved configuration.
func (p HostProvider) Execute(ctx context.Context, who Owner, app, task, id string, res Resolution, in Input) (r Receipt, err error) {
	err = p.call(ctx, who, app, task, "execute", id, struct {
		Resolution Resolution `json:"resolution"`
		Input      Input      `json:"input"`
	}{res, in}, &r)
	return
}

// Reconcile looks up the existing receipt without repeating the model call.
func (p HostProvider) Reconcile(ctx context.Context, who Owner, app, task, id string) (r Receipt, err error) {
	err = p.call(ctx, who, app, task, "reconcile", id, struct{}{}, &r)
	return
}

// Acknowledge lets the provider discard its short-lived result copy after
// the core has durably committed usage and the mailbox-owned result.
func (p HostProvider) Acknowledge(ctx context.Context, who Owner, app, task, id string) error {
	var response json.RawMessage
	return p.call(ctx, who, app, task, "reconcile", id, map[string]bool{"acknowledged": true}, &response)
}
