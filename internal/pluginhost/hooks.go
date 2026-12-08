package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

const (
	// MaxSingleHookTimeout bounds the execution time of a single plugin hook call.
	MaxSingleHookTimeout = 1500 * time.Millisecond
	// MaxHookPipelineTimeout bounds the total execution time of a hook stage pipeline.
	MaxHookPipelineTimeout = 3000 * time.Millisecond
)

// SafeModeChecker reports whether a hook stage has been placed in unacknowledged safe mode.
type SafeModeChecker interface {
	IsStageInSafeMode(ctx context.Context, stage string) (active bool, reason string, err error)
}

// HookInvoker invokes a plugin's on_hook handler. Used in production via WASM and overridable in tests.
type HookInvoker func(ctx context.Context, rt *PluginRuntime, req plugingo.HookRequest, timeout time.Duration) (plugingo.HookResponse, error)

// SetSafeModeChecker configures the safe-mode checker consulted by ExecuteHookPipeline.
func (m *HostManager) SetSafeModeChecker(c SafeModeChecker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.safeModeChecker = c
}

// SetHookInvoker overrides the per-plugin hook invocation function (intended for tests).
func (m *HostManager) SetHookInvoker(fn HookInvoker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hookInvoker = fn
}

type hookCandidate struct {
	pluginID string
	rt       *PluginRuntime
	hook     ApprovedHookSpec
}

// ExecuteHookPipeline runs all enabled, domain-matching plugins registered for stage
// in deterministic (priority ASC, plugin_id ASC) order.
func (m *HostManager) ExecuteHookPipeline(ctx context.Context, stage string, req plugingo.HookRequest) plugingo.HookPipelineResponse {
	m.mu.RLock()
	checker := m.safeModeChecker
	invoker := m.hookInvoker
	m.mu.RUnlock()

	if checker != nil {
		active, reason, err := checker.IsStageInSafeMode(ctx, stage)
		if err != nil {
			m.logger.Warn("safe mode check failed", "stage", stage, "error", err)
		} else if active {
			m.logger.Warn("hook stage in safe mode, bypassing plugins", "stage", stage, "reason", reason)
			return safeModeResponse(stage)
		}
	}

	candidates := m.collectHookCandidates(stage, req.Domain, req.Metadata)
	resp := plugingo.HookPipelineResponse{
		Action: "allow",
	}
	if len(candidates) == 0 {
		return resp
	}

	req.Stage = stage
	if len(req.Headers) > 0 {
		req.Headers = append([][2]string(nil), req.Headers...)
	}

	pipelineCtx, cancelPipeline := context.WithTimeout(ctx, MaxHookPipelineTimeout)
	defer cancelPipeline()

	seenTags := make(map[string]struct{})

	for _, cand := range candidates {
		if pipelineCtx.Err() != nil {
			if isFailClosed(cand.hook) {
				return failClosedResponse(stage, resp)
			}
			resp.DegradedPlugins = append(resp.DegradedPlugins, cand.pluginID)
			continue
		}

		callTimeout := MaxSingleHookTimeout
		if cand.hook.TimeoutMS > 0 {
			configured := time.Duration(cand.hook.TimeoutMS) * time.Millisecond
			if configured < callTimeout {
				callTimeout = configured
			}
		}

		var (
			hookResp plugingo.HookResponse
			err      error
		)
		if invoker != nil {
			callCtx, cancelCall := context.WithTimeout(pipelineCtx, callTimeout)
			hookResp, err = invoker(callCtx, cand.rt, req, callTimeout)
			cancelCall()
		} else {
			hookResp, err = invokeWasmHook(pipelineCtx, cand.rt, req, callTimeout)
		}

		if err != nil {
			m.logger.Warn("hook invocation failed",
				"stage", stage,
				"plugin_id", cand.pluginID,
				"security_critical", cand.hook.SecurityCritical,
				"fail_policy", cand.hook.FailPolicy,
				"error", err,
			)
			if isFailClosed(cand.hook) {
				return failClosedResponse(stage, resp)
			}
			resp.DegradedPlugins = append(resp.DegradedPlugins, cand.pluginID)
			continue
		}

		if len(hookResp.Headers) > 0 {
			resp.AddHeaders = append(resp.AddHeaders, hookResp.Headers...)
			req.Headers = append(req.Headers, hookResp.Headers...)
		}
		if len(hookResp.SetHeaders) > 0 {
			resp.SetHeaders = append(resp.SetHeaders, hookResp.SetHeaders...)
			req.Headers = applySetHeaders(req.Headers, hookResp.SetHeaders)
		}
		for _, tag := range hookResp.Tags {
			if tag == "" {
				continue
			}
			if _, ok := seenTags[tag]; !ok {
				seenTags[tag] = struct{}{}
				resp.Tags = append(resp.Tags, tag)
			}
		}
		if hookResp.Folder != "" {
			resp.Folder = hookResp.Folder
		}

		if isTerminalHookAction(hookResp.Action) {
			resp.Action = hookResp.Action
			resp.Reason = hookResp.Reason
			resp.ChallengeID = hookResp.ChallengeID
			resp.ShortCircuitedBy = cand.pluginID
			return resp
		}
	}

	return resp
}

func (m *HostManager) collectHookCandidates(stage, domain string, metadata map[string]any) []hookCandidate {
	visibleAllowlist, hasVisibleAllowlist := extractVisiblePluginAllowlist(metadata)

	m.mu.RLock()
	defer m.mu.RUnlock()

	var candidates []hookCandidate
	for pluginID, rt := range m.plugins {
		if hasVisibleAllowlist {
			if _, ok := visibleAllowlist[pluginID]; !ok {
				continue
			}
		}
		if !pluginMatchesDomain(rt.spec, domain) {
			continue
		}
		for _, hook := range rt.spec.ApprovedHooks {
			if !hook.Enabled || hook.Stage != stage {
				continue
			}
			candidates = append(candidates, hookCandidate{
				pluginID: pluginID,
				rt:       rt,
				hook:     hook,
			})
			break
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].hook.Priority != candidates[j].hook.Priority {
			return candidates[i].hook.Priority < candidates[j].hook.Priority
		}
		return candidates[i].pluginID < candidates[j].pluginID
	})
	return candidates
}

func extractVisiblePluginAllowlist(metadata map[string]any) (map[string]struct{}, bool) {
	if metadata == nil {
		return nil, false
	}
	raw, exists := metadata["visible_plugin_ids"]
	if !exists {
		return nil, false
	}
	out := make(map[string]struct{})
	switch v := raw.(type) {
	case []string:
		for _, id := range v {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				out[trimmed] = struct{}{}
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out[trimmed] = struct{}{}
				}
			}
		}
	case string:
		for _, part := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out[trimmed] = struct{}{}
			}
		}
	}
	return out, true
}

func pluginMatchesDomain(spec PluginSpec, domain string) bool {
	if spec.DomainScope == "" || spec.DomainScope == "all" {
		return true
	}
	if domain == "" {
		return false
	}
	for _, allowed := range spec.AllowedDomains {
		if strings.EqualFold(allowed, domain) {
			return true
		}
	}
	return false
}

func invokeWasmHook(ctx context.Context, rt *PluginRuntime, req plugingo.HookRequest, timeout time.Duration) (plugingo.HookResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.HookResponse{}, err
	}
	out, err := rt.Call(ctx, "on_hook", raw, timeout)
	if err != nil {
		return plugingo.HookResponse{}, err
	}
	var resp plugingo.HookResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.HookResponse{}, fmt.Errorf("pluginhost: decode on_hook response: %w", err)
	}
	return resp, nil
}

func applySetHeaders(existing [][2]string, updates [][2]string) [][2]string {
	out := append([][2]string(nil), existing...)
	for _, kv := range updates {
		replaced := false
		for i := range out {
			if strings.EqualFold(out[i][0], kv[0]) {
				out[i][1] = kv[1]
				replaced = true
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	return out
}

func isTerminalHookAction(action string) bool {
	switch action {
	case "reject", "defer", "deny", "require_challenge", "quarantine":
		return true
	default:
		return false
	}
}

func isFailClosed(hook ApprovedHookSpec) bool {
	return hook.SecurityCritical && (hook.FailPolicy == "fail-closed" || hook.FailPolicy == "fail_closed")
}

func isSMTPStage(stage string) bool {
	switch stage {
	case "smtp.inbound@1", "smtp.submission@1", "message.before_store@1":
		return true
	default:
		return false
	}
}

func safeModeResponse(stage string) plugingo.HookPipelineResponse {
	if isSMTPStage(stage) {
		return plugingo.HookPipelineResponse{
			Action: "defer",
			Reason: "451 4.7.1 Temporary plugin failure (safe mode)",
		}
	}
	return plugingo.HookPipelineResponse{
		Action: "allow",
	}
}

func failClosedResponse(stage string, acc plugingo.HookPipelineResponse) plugingo.HookPipelineResponse {
	if stage == "auth.before_login@1" {
		acc.Action = "deny"
		acc.Reason = "security hook unavailable"
		return acc
	}
	acc.Action = "defer"
	acc.Reason = "451 4.7.1 Temporary plugin failure"
	return acc
}
