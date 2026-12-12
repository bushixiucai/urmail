package appext

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const dealSchema = `{"type":"object","required":["deal_id"],"properties":{"deal_id":{"type":"string"}},"additionalProperties":false}`

func publisherRecord() plugin.PluginRecord {
	return v5Record("crm", func(r *plugin.PluginRecord) {
		r.Manifest.EventsPublished = []contracts.PublishedEvent{
			{Name: "deal.won", Version: 1, Subject: contracts.EventSubjectMailbox, Schema: json.RawMessage(dealSchema)},
			{Name: "audit.sweep", Version: 1, Subject: contracts.EventSubjectAdmin},
		}
	})
}

var mailbox7 = EventSubject{Kind: contracts.EventSubjectMailbox, MailboxID: 7}

func TestResolvePublicationNamespaceEnforcement(t *testing.T) {
	m := publisherRecord().Manifest
	data := json.RawMessage(`{"deal_id":"d1"}`)

	// 正向：事件名与完整 ID 都能解析到同一个事件，信封深度 +1。
	for _, name := range []string{"deal.won", "plugin.crm.deal.won.v1"} {
		id, env, err := ResolvePublication("crm", m, name, mailbox7, data, 0)
		if err != nil || id != "plugin.crm.deal.won.v1" || env.Publisher != "crm" || env.Depth != 1 || env.Event != id {
			t.Fatalf("%s: id=%q env=%+v err=%v", name, id, env, err)
		}
	}
	// 反向：伪造他人命名空间、伪造核心事件、未声明事件。
	forged := map[string]string{
		"plugin.billing.invoice.paid.v1": CodeNamespaceViolation, // 他人命名空间
		"plugin.crm2.deal.won.v1":        CodeNamespaceViolation, // 前缀相似
		"mail.received":                  CodeEventNotDeclared,   // 核心事件
		"workspace.note.created":         CodeEventNotDeclared,
		"deal.lost":                      CodeEventNotDeclared, // 未声明
		"plugin.crm.deal.lost.v1":        CodeEventNotDeclared,
		"":                               CodeInvalidRequest,
	}
	for name, want := range forged {
		if _, _, err := ResolvePublication("crm", m, name, mailbox7, data, 0); errCode(err) != want {
			t.Errorf("publish %q: code=%q, want %q", name, errCode(err), want)
		}
	}
}

func TestResolvePublicationSubjectSchemaAndDepth(t *testing.T) {
	m := publisherRecord().Manifest
	ok := json.RawMessage(`{"deal_id":"d1"}`)
	cases := []struct {
		name    string
		event   string
		subject EventSubject
		data    json.RawMessage
		depth   int
		want    string
	}{
		{"mailbox event without mailbox", "deal.won", EventSubject{Kind: contracts.EventSubjectMailbox}, ok, 0, CodeSubjectInvalid},
		{"mailbox event with admin subject", "deal.won", EventSubject{Kind: contracts.EventSubjectAdmin}, ok, 0, CodeSubjectInvalid},
		{"admin event with mailbox", "audit.sweep", mailbox7, ok, 0, CodeSubjectInvalid},
		{"schema: missing required", "deal.won", mailbox7, json.RawMessage(`{}`), 0, CodePayloadInvalid},
		{"schema: extra field", "deal.won", mailbox7, json.RawMessage(`{"deal_id":"d","x":1}`), 0, CodePayloadInvalid},
		{"not json", "deal.won", mailbox7, json.RawMessage(`{nope`), 0, CodePayloadInvalid},
		{"too large", "audit.sweep", EventSubject{Kind: contracts.EventSubjectAdmin}, json.RawMessage(`"` + string(make([]byte, MaxEventPayloadBytes)) + `"`), 0, CodePayloadInvalid},
		{"depth limit", "deal.won", mailbox7, ok, MaxCallDepth, CodeDepthExceeded},
		{"depth just below limit", "deal.won", mailbox7, ok, MaxCallDepth - 1, ""},
	}
	for _, c := range cases {
		_, _, err := ResolvePublication("crm", m, c.event, c.subject, c.data, c.depth)
		if got := errCode(err); got != c.want && (c.name != "too large" || got != CodePayloadTooLarge) {
			t.Errorf("%s: code=%q, want %q", c.name, got, c.want)
		}
	}
}

func eventPayload(t *testing.T, env EventEnvelope) []byte {
	t.Helper()
	return mustJSON(env)
}

func subscriberRecord() plugin.PluginRecord {
	return v5Record("sink", func(r *plugin.PluginRecord) {
		r.ApprovedScopes = []string{"ops:read"}
	})
}

func TestAuthorizeDeliveryRevokedMemberReceivesNothing(t *testing.T) {
	ctx := context.Background()
	plugins := newFakePlugins(publisherRecord(), subscriberRecord())
	access := newFakeAccess()
	access.grant("crm", 7, false)
	access.grant("sink", 7, false)
	a := &EventAuthorizer{Plugins: plugins, Access: access}
	sub := subscriberRecord()
	const evt = "plugin.crm.deal.won.v1"
	env := EventEnvelope{Event: evt, Publisher: "crm", Subject: mailbox7, Depth: 1, Data: json.RawMessage(`{"deal_id":"d1"}`)}

	allowed, err := a.AuthorizeDelivery(ctx, sub, 1, evt, eventPayload(t, env))
	if err != nil || !allowed {
		t.Fatalf("baseline delivery = %v, %v", allowed, err)
	}
	// 订阅方对该邮箱被撤销 / 移出范围 → 不再投递。
	access.revoke("sink", 7)
	if allowed, _ := a.AuthorizeDelivery(ctx, sub, 1, evt, eventPayload(t, env)); allowed {
		t.Fatal("subscriber revoked for the mailbox must not receive the event")
	}
	access.grant("sink", 7, false)
	// 发布方被撤销 → 事件不再被信任。
	access.revoke("crm", 7)
	if allowed, _ := a.AuthorizeDelivery(ctx, sub, 1, evt, eventPayload(t, env)); allowed {
		t.Fatal("publisher revoked for the mailbox must not be delivered")
	}
	access.grant("crm", 7, false)
	// 订阅方被停用 / 未批准。
	disabled := sub
	disabled.Enabled = false
	if allowed, _ := a.AuthorizeDelivery(ctx, disabled, 1, evt, eventPayload(t, env)); allowed {
		t.Fatal("disabled subscriber must not receive the event")
	}
	unapproved := sub
	unapproved.ApprovedByOperator = false
	if allowed, _ := a.AuthorizeDelivery(ctx, unapproved, 1, evt, eventPayload(t, env)); allowed {
		t.Fatal("unapproved subscriber must not receive the event")
	}
	// 基础设施错误向上抛出（投递被推迟而不是被放行）。
	access.err = context.DeadlineExceeded
	if allowed, err := a.AuthorizeDelivery(ctx, sub, 1, evt, eventPayload(t, env)); allowed || err == nil {
		t.Fatalf("access errors must surface: allowed=%v err=%v", allowed, err)
	}
}

func TestAuthorizeDeliveryRejectsForgedEnvelopes(t *testing.T) {
	ctx := context.Background()
	evil := v5Record("evil", func(r *plugin.PluginRecord) {
		// 恶意应用在自己的清单里声明了别人命名空间的事件，企图伪造。
		r.Manifest.EventsPublished = []contracts.PublishedEvent{{Name: "plugin.crm.deal.won.v1", Version: 1, Subject: contracts.EventSubjectMailbox}}
	})
	plugins := newFakePlugins(publisherRecord(), subscriberRecord(), evil)
	access := newFakeAccess()
	for _, id := range []string{"crm", "sink", "evil"} {
		access.grant(id, 7, false)
	}
	a := &EventAuthorizer{Plugins: plugins, Access: access}
	sub := subscriberRecord()
	data := json.RawMessage(`{"deal_id":"d1"}`)

	cases := map[string]struct {
		eventType string
		env       EventEnvelope
	}{
		"publisher does not own the namespace": {"plugin.crm.deal.won.v1", EventEnvelope{Event: "plugin.crm.deal.won.v1", Publisher: "evil", Subject: mailbox7, Data: data}},
		"event id differs from delivery type":  {"plugin.crm.deal.won.v1", EventEnvelope{Event: "plugin.crm.other.v1", Publisher: "crm", Subject: mailbox7, Data: data}},
		"undeclared event":                     {"plugin.crm.deal.lost.v1", EventEnvelope{Event: "plugin.crm.deal.lost.v1", Publisher: "crm", Subject: mailbox7, Data: data}},
		"subject kind differs from manifest":   {"plugin.crm.deal.won.v1", EventEnvelope{Event: "plugin.crm.deal.won.v1", Publisher: "crm", Subject: EventSubject{Kind: contracts.EventSubjectAdmin}, Data: data}},
		"mailbox subject without mailbox":      {"plugin.crm.deal.won.v1", EventEnvelope{Event: "plugin.crm.deal.won.v1", Publisher: "crm", Subject: EventSubject{Kind: contracts.EventSubjectMailbox}, Data: data}},
		"unknown publisher":                    {"plugin.ghost.x.v1", EventEnvelope{Event: "plugin.ghost.x.v1", Publisher: "ghost", Subject: mailbox7, Data: data}},
		"core event type":                      {"mail.received", EventEnvelope{Event: "mail.received", Publisher: "crm", Subject: mailbox7, Data: data}},
	}
	for name, c := range cases {
		if allowed, err := a.AuthorizeDelivery(ctx, sub, 1, c.eventType, mustJSON(c.env)); allowed || err != nil {
			t.Errorf("%s: allowed=%v err=%v", name, allowed, err)
		}
	}
	if allowed, _ := a.AuthorizeDelivery(ctx, sub, 1, "plugin.crm.deal.won.v1", []byte(`not json`)); allowed {
		t.Error("garbage payload must be rejected")
	}
}

func TestAuthorizeDeliveryAdminSubject(t *testing.T) {
	ctx := context.Background()
	plugins := newFakePlugins(publisherRecord())
	a := &EventAuthorizer{Plugins: plugins, Access: newFakeAccess()}
	const evt = "plugin.crm.audit.sweep.v1"
	payload := mustJSON(EventEnvelope{Event: evt, Publisher: "crm", Subject: EventSubject{Kind: contracts.EventSubjectAdmin}, Depth: 1, Data: json.RawMessage(`{}`)})

	if allowed, _ := a.AuthorizeDelivery(ctx, subscriberRecord(), 1, evt, payload); !allowed {
		t.Fatal("admin event must reach a subscriber with domain_scope=all and ops:read")
	}
	noScope := subscriberRecord()
	noScope.ApprovedScopes = nil
	if allowed, _ := a.AuthorizeDelivery(ctx, noScope, 1, evt, payload); allowed {
		t.Fatal("admin event requires ops:read")
	}
	scoped := subscriberRecord()
	scoped.DomainScope = "selected"
	if allowed, _ := a.AuthorizeDelivery(ctx, scoped, 1, evt, payload); allowed {
		t.Fatal("admin event requires domain_scope=all")
	}
}

func TestDeliveryActivityMetadataOnly(t *testing.T) {
	payload := []byte(`{"event":"plugin.crm.deal.won.v1","publisher":"crm","subject":{"kind":"mailbox","mailbox_id":7},"depth":2,"data":{"secret":"s3cr3t-value"}}`)
	a, ok := DeliveryActivity(0, "sink", "plugin.crm.deal.won.v1", payload, "ok", 15*time.Millisecond)
	if !ok {
		t.Fatal("a well-formed custom event must be recorded")
	}
	if a.Kind != ActivityEventDeliver || a.PluginID != "crm" || a.TargetPluginID != "sink" || a.Subject != "plugin.crm.deal.won.v1" ||
		a.MailboxID != 7 || a.Depth != 2 || a.Outcome != "ok" || a.TenantID != 1 || a.Duration != 15*time.Millisecond || a.Bytes != len(payload) {
		t.Fatalf("activity = %+v", a)
	}
	// 记录里不会出现载荷内容。
	if raw, _ := json.Marshal(a); strings.Contains(string(raw), "s3cr3t-value") {
		t.Fatalf("activity leaks payload content: %s", raw)
	}
	if a, _ = DeliveryActivity(1, "sink", "plugin.crm.deal.won.v1", payload, "", 0); a.Outcome == "" {
		t.Fatal("an empty outcome must be replaced by a stable code")
	}

	for name, tc := range map[string]struct {
		event, sub string
		payload    string
	}{
		"core event":            {"message.received.v1", "sink", `{"event":"message.received.v1","publisher":"crm"}`},
		"unparsable":            {"plugin.crm.deal.won.v1", "sink", `not json`},
		"event/envelope differ": {"plugin.crm.deal.won.v1", "sink", `{"event":"plugin.crm.deal.lost.v1","publisher":"crm"}`},
		"forged publisher":      {"plugin.crm.deal.won.v1", "sink", `{"event":"plugin.crm.deal.won.v1","publisher":"billing"}`},
		"no publisher":          {"plugin.crm.deal.won.v1", "sink", `{"event":"plugin.crm.deal.won.v1"}`},
		"no subscriber":         {"plugin.crm.deal.won.v1", "", `{"event":"plugin.crm.deal.won.v1","publisher":"crm"}`},
	} {
		if _, ok := DeliveryActivity(1, tc.sub, tc.event, []byte(tc.payload), "ok", 0); ok {
			t.Fatalf("%s must not be recorded", name)
		}
	}
}
