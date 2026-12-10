package pluginhost

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func TestCollectHookCandidates_VisiblePluginIDsAllowlist(t *testing.T) {
	mgr := &HostManager{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		plugins: map[string]*PluginRuntime{
			"plugin-a": {
				spec: PluginSpec{
					PluginID:    "plugin-a",
					DomainScope: "all",
					ApprovedHooks: []ApprovedHookSpec{
						{Approved: true, Stage: "message.before_store@1", Enabled: true, Priority: 1},
					},
				},
			},
			"plugin-b": {
				spec: PluginSpec{
					PluginID:    "plugin-b",
					DomainScope: "all",
					ApprovedHooks: []ApprovedHookSpec{
						{Approved: true, Stage: "message.before_store@1", Enabled: true, Priority: 2},
					},
				},
			},
		},
	}

	var invoked []string
	mgr.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		invoked = append(invoked, rt.spec.PluginID)
		return plugingo.HookResponse{Action: "allow"}, nil
	})

	resp := mgr.ExecuteHookPipeline(context.Background(), "message.before_store@1", plugingo.HookRequest{
		Domain: "example.com",
		Metadata: map[string]any{
			"visible_plugin_ids": []string{"plugin-b"},
		},
	})
	if resp.Action != "allow" {
		t.Fatalf("action = %q, want allow", resp.Action)
	}
	if len(invoked) != 1 || invoked[0] != "plugin-b" {
		t.Fatalf("invoked = %v, want [plugin-b]", invoked)
	}

	// Empty visible_plugin_ids allowlist must run zero plugins.
	invoked = nil
	mgr.ExecuteHookPipeline(context.Background(), "message.before_store@1", plugingo.HookRequest{
		Domain: "example.com",
		Metadata: map[string]any{
			"visible_plugin_ids": []string{},
		},
	})
	if len(invoked) != 0 {
		t.Fatalf("expected 0 invocations for empty allowlist, got %v", invoked)
	}
}
