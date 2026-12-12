package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

func TestRemoteOutboundAuthorizationScopeLocalityAndConsent(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()

	// 1. Revoking remote.service:use must immediately block dispatch without
	// waiting for pluginCacheTTL.
	if _, err := h.store.pool.Exec(h.ctx,
		`UPDATE integration.plugins SET approved_scopes = ARRAY['mcp.tool:expose','search:query'] WHERE id = $1`,
		testPluginID); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := h.call(); !handled || !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked scope: handled=%v err=%v, want ErrUnauthorized", handled, err)
	}
	if len(h.captured()) != 0 {
		t.Fatalf("revoked scope must not send outbound request, saw %d", len(h.captured()))
	}

	// Restore remote.service:use.
	if _, err := h.store.pool.Exec(h.ctx,
		`UPDATE integration.plugins SET approved_scopes = ARRAY['remote.service:use','mcp.tool:expose','search:query'] WHERE id = $1`,
		testPluginID); err != nil {
		t.Fatal(err)
	}

	// 2. Cloud locality with data_classes requires member cloud consent even when
	// the endpoint is on allowlisted loopback.
	cloudManifest := `{
		"schema_version": 5, "id": "crm", "version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
		"config_schema": {},
		"scopes": ["remote.service:use","mcp.tool:expose"],
		"delegated_scopes": ["search:query","mcp.tool:expose"],
		"providers": {
			"search":[{"id":"s","label_key":"crm.search","types":["contact"]}],
			"ai_tasks":[{"task_type":"summary@1","supported_localities":["local","cloud"],"cost_unit":"token"}],
			"ext":{
				"remote.service@1":[{
					"id":"crm",
					"locality":"cloud",
					"data_classes":["mail","ai"],
					"contracts":["search.provider@1","ai.task@1"],
					"max_concurrency":1
				}]
			}
		},
		"host_capabilities": []
	}`
	if _, err := plugin.ParseManifest([]byte(cloudManifest)); err != nil {
		t.Fatalf("cloud manifest invalid: %v", err)
	}
	if _, err := h.store.pool.Exec(h.ctx, `UPDATE integration.plugins SET manifest = $2 WHERE id = $1`, testPluginID, cloudManifest); err != nil {
		t.Fatal(err)
	}
	h.svc.forgetPlugin(testPluginID)

	ov, err := h.svc.Overview(h.ctx, testPluginID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Services) != 1 || ov.Services[0].Locality != plugingo.RemoteLocalityCloud || !slices.Equal(ov.Services[0].DataClasses, []string{"mail", "ai"}) {
		t.Fatalf("overview locality/data_classes = %+v", ov.Services)
	}

	// Seed brand, tenant 1, domain, and mailbox so workspace.ai_cloud_consents FK is satisfied.
	var mailboxID int64
	if _, err := h.store.pool.Exec(h.ctx, `
		INSERT INTO public.brands (slug, name) VALUES ('remote-auth', 'RemoteAuth') ON CONFLICT DO NOTHING;
		INSERT INTO public.tenants (id, brand_id, name, slug, status)
		OVERRIDING SYSTEM VALUE
		SELECT 1, id, 'RemoteAuth', 'remote-auth', 'active' FROM public.brands WHERE slug = 'remote-auth'
		ON CONFLICT (id) DO UPDATE SET status = 'active';
		INSERT INTO public.domains (tenant_id, fqdn, mode, status, verification_token, verified_at)
		VALUES (1, 'remote-auth.example', 'delegated', 'active', 'x', now());
	`); err != nil {
		t.Fatal(err)
	}
	if err := h.store.pool.QueryRow(h.ctx,
		`INSERT INTO public.mailboxes (tenant_id, domain_id, local_part, address, password_hash)
		 SELECT 1, id, 'alice', 'alice@remote-auth.example', 'x' FROM public.domains WHERE fqdn = 'remote-auth.example'
		 RETURNING id`).Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}
	callForMailbox := func() (plugingo.ProviderResponse, bool, error) {
		return h.svc.CallRemote(h.ctx, testPluginID, plugingo.ProviderRequest{
			Contract: "search.provider@1", ID: "s", RequestID: "r1", MailboxID: mailboxID, Payload: json.RawMessage(`{"q":"x"}`),
		})
	}

	// Without cloud consent, both search and AI remote calls (even if AI payload
	// claims locality=local) must be rejected with ErrConsentRequired.
	if _, handled, err := callForMailbox(); !handled || !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("cloud without consent: handled=%v err=%v, want ErrConsentRequired", handled, err)
	}
	aiReq := plugingo.ProviderRequest{
		Contract:  plugingo.ProviderAITask,
		ID:        "summary@1",
		Operation: "execute",
		RequestID: "ai-1",
		MailboxID: mailboxID,
		Payload:   json.RawMessage(`{"resolution":{"locality":"local"},"input":{"text":"secret"}}`),
	}
	if _, handled, err := h.svc.CallRemote(h.ctx, testPluginID, aiReq); !handled || !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("AI remote call without consent: handled=%v err=%v, want ErrConsentRequired", handled, err)
	}
	if len(h.captured()) != 0 {
		t.Fatalf("unconsented cloud calls must not reach upstream, saw %d", len(h.captured()))
	}

	// Grant cloud consent for mailbox -> succeeds.
	if _, err := h.store.pool.Exec(h.ctx,
		`INSERT INTO workspace.ai_cloud_consents (tenant_id, mailbox_id, app_id, granted) VALUES (1, $1, $2, true)
		 ON CONFLICT (tenant_id, mailbox_id, app_id) DO UPDATE SET granted = true`, mailboxID, testPluginID); err != nil {
		t.Fatal(err)
	}
	if resp, handled, err := h.svc.CallRemote(h.ctx, testPluginID, aiReq); err != nil || !handled || !resp.OK {
		t.Fatalf("AI remote call with consent: resp=%+v handled=%v err=%v", resp, handled, err)
	}
	if len(h.captured()) != 1 {
		t.Fatalf("expected 1 upstream call after consent, got %d", len(h.captured()))
	}

	// Revoke cloud consent -> immediately blocked again.
	if _, err := h.store.pool.Exec(h.ctx,
		`UPDATE workspace.ai_cloud_consents SET granted = false WHERE tenant_id = 1 AND mailbox_id = $1 AND app_id = $2`,
		mailboxID, testPluginID); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := callForMailbox(); !handled || !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("after consent revoked: handled=%v err=%v, want ErrConsentRequired", handled, err)
	}

	// 3. locality=local must still require cloud consent if the actual resolved
	// destination is a public IP.
	localManifest := `{
		"schema_version": 5, "id": "crm", "version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
		"config_schema": {},
		"scopes": ["remote.service:use"],
		"delegated_scopes": ["search:query"],
		"providers": {
			"search":[{"id":"s","label_key":"crm.search","types":["contact"]}],
			"ext":{
				"remote.service@1":[{
					"id":"crm",
					"locality":"local",
					"data_classes":["mail"],
					"contracts":["search.provider@1"],
					"max_concurrency":1
				}]
			}
		},
		"host_capabilities": []
	}`
	if _, err := h.store.pool.Exec(h.ctx, `UPDATE integration.plugins SET manifest = $2 WHERE id = $1`, testPluginID, localManifest); err != nil {
		t.Fatal(err)
	}
	h.svc.forgetPlugin(testPluginID)
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", "https://remote.public.example/urmail", 1); err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.Client.Lookup = func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	if _, handled, err := h.call(); !handled || !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("locality=local to public IP without consent: handled=%v err=%v, want ErrConsentRequired", handled, err)
	}
}
