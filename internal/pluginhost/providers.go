package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

var errProviderNotDeclared = errors.New("pluginhost: provider not declared")

type aiProviderCallKey struct{}

type aiProviderCall struct {
	phase    string
	locality string
}

func aiProviderCallFrom(ctx context.Context) (aiProviderCall, bool) {
	call, ok := ctx.Value(aiProviderCallKey{}).(aiProviderCall)
	return call, ok
}

// CallProvider runs an application export declared for the requested contract.
func (m *HostManager) CallProvider(ctx context.Context, pluginID string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.ProviderResponse{}, ErrPluginNotFound
	}
	export := contracts.ProviderExport(req.Contract)
	if export == "" || rt.manifest.SchemaVersion != contracts.AppPlatformManifestVersion ||
		rt.manifest.Providers == nil || !rt.manifest.Providers.Declares(req.Contract, req.ID) {
		return plugingo.ProviderResponse{}, errProviderNotDeclared
	}
	if req.Contract == plugingo.ProviderAITask {
		var input struct {
			Resolution struct {
				Locality       string `json:"locality"`
				ConfigRevision string `json:"config_revision"`
			} `json:"resolution"`
		}
		call := aiProviderCall{phase: req.Operation}
		switch req.Operation {
		case "resolve", "reconcile":
		case "execute":
			if json.Unmarshal(req.Payload, &input) != nil || input.Resolution.ConfigRevision == "" {
				return plugingo.ProviderResponse{Error: "INVALID_AI_CONFIGURATION"}, nil
			}
			call.locality = input.Resolution.Locality
			for _, task := range rt.manifest.Providers.AITasks {
				if task.TaskType == req.ID && !slices.Contains(task.SupportedLocalities, call.locality) {
					return plugingo.ProviderResponse{Error: "UNSUPPORTED_AI_LOCALITY"}, nil
				}
			}
		default:
			return plugingo.ProviderResponse{Error: "UNKNOWN_AI_OPERATION"}, nil
		}
		ctx = context.WithValue(ctx, aiProviderCallKey{}, call)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	if req.MailboxID > 0 {
		// 邮箱来自核心对插件宿主的调用（control 密钥鉴权），随 ctx 传给该次调用内的 host_call，
		// 由宿主签名后转发（EX-31）；应用自己无法设置。
		ctx = WithCoreCallContext(ctx, CoreCallContext{MailboxID: req.MailboxID})
	}
	if req.Contract == plugingo.ProviderRuleCondition {
		// M4：规则条件是受限同步调用（失败即不匹配），与同步钩子共用 SYNC_HOOK_FORBIDDEN 约束（EX-32）：
		// 只读 host_call 可用，写入 / 任务 / 能力调用 / 发信一律拒绝。
		ctx = WithSyncHookContext(ctx)
	}
	ctx = WithFailureScope(ctx, "provider:"+req.Contract)
	out, err := rt.Call(ctx, export, raw, providerCallTimeout(rt, req.Contract))
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	var resp plugingo.ProviderResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.ProviderResponse{}, fmt.Errorf("pluginhost: invalid %s result: %w", req.Contract, err)
	}
	if !resp.OK && resp.Error == "" {
		return plugingo.ProviderResponse{}, fmt.Errorf("pluginhost: %s returned neither success nor an error code", req.Contract)
	}
	return resp, nil
}

// providerCallTimeout computes the effective timeout for a provider invocation.
// When wasm.call_timeout_ms is omitted (leaving rt.callTimeout at the generic
// 5s default), contracts with a larger budget such as ai.task@1 receive their
// full contract timeout; an explicit manifest call_timeout_ms still caps it.
func providerCallTimeout(rt *PluginRuntime, contract string) time.Duration {
	contractTimeout := contracts.ProviderTimeout(contract)
	if rt.manifest.Wasm.CallTimeoutMS > 0 {
		return min(rt.callTimeout, contractTimeout)
	}
	if rt.callTimeout > 0 && rt.callTimeout != defaultCallTimeout {
		return min(rt.callTimeout, contractTimeout)
	}
	return contractTimeout
}

func (s *Server) handleProviderCall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyControlSecret(r) {
		writeJSON(w, http.StatusUnauthorized, plugingo.ProviderResponse{Error: "UNAUTHORIZED"})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, plugingo.ProviderResponse{Error: "INVALID_BODY"})
		return
	}
	var req plugingo.ProviderRequest
	if json.Unmarshal(body, &req) != nil || req.MailboxID <= 0 || req.ID == "" || req.Contract == "" {
		writeJSON(w, http.StatusBadRequest, plugingo.ProviderResponse{Error: "INVALID_PROVIDER_REQUEST"})
		return
	}
	resp, err := s.manager.CallProvider(r.Context(), r.PathValue("plugin_id"), req)
	switch {
	case errors.Is(err, ErrPluginNotFound), errors.Is(err, errProviderNotDeclared):
		writeJSON(w, http.StatusNotFound, plugingo.ProviderResponse{Error: "PROVIDER_NOT_FOUND"})
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, plugingo.ProviderResponse{Error: "PROVIDER_TIMEOUT"})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, plugingo.ProviderResponse{Error: "PROVIDER_FAILED"})
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}
