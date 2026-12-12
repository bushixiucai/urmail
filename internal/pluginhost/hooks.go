package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
)

const (
	// DefaultSingleHookTimeout is the default execution budget for a single plugin hook call.
	DefaultSingleHookTimeout = 500 * time.Millisecond
	// MaxSingleHookTimeout bounds the execution time of a single plugin hook call (for security_critical hooks).
	MaxSingleHookTimeout = 1500 * time.Millisecond
	// MaxHookPipelineTimeout bounds the total execution time of a hook stage pipeline.
	MaxHookPipelineTimeout = 3000 * time.Millisecond
)

// SafeModeChecker reports whether a hook stage has been placed in unacknowledged safe mode.
type SafeModeChecker interface {
	IsStageInSafeMode(ctx context.Context, stage string) (active bool, reason string, err error)
}

// RecoveryModeChecker reports whether the host is currently in recovery mode.
type RecoveryModeChecker interface {
	IsRecoveryModeActive(ctx context.Context) (active bool, reason string, err error)
}

// HookInvoker invokes a plugin's on_hook handler. Used in production via WASM and overridable in tests.
type HookInvoker func(ctx context.Context, rt *PluginRuntime, req plugingo.HookRequest, timeout time.Duration) (plugingo.HookResponse, error)

// SetSafeModeChecker configures the safe-mode checker consulted by ExecuteHookPipeline.
func (m *HostManager) SetSafeModeChecker(c SafeModeChecker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.safeModeChecker = c
}

// SetRecoveryModeChecker configures the recovery-mode checker consulted by hook pipelines.
func (m *HostManager) SetRecoveryModeChecker(c RecoveryModeChecker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recoveryModeChecker = c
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
	recChecker := m.recoveryModeChecker
	invoker := m.hookInvoker
	m.mu.RUnlock()

	if recChecker != nil && isAuthOrConsoleHook(stage) {
		if active, reason, err := recChecker.IsRecoveryModeActive(ctx); err == nil && active {
			m.logger.Warn("recovery mode active, bypassing auth/console hooks", "stage", stage, "reason", reason)
			return safeModeResponse(stage)
		}
	}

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

	guard := m.guard()

	for _, cand := range candidates {
		if pipelineCtx.Err() != nil {
			// The shared pipeline budget (or the caller) ended before this
			// plugin got to run. The plugin is healthy as far as we know, so it
			// is neither blamed nor reported as degraded.
			m.logger.Warn("hook pipeline budget exhausted before plugin ran",
				"stage", stage,
				"plugin_id", cand.pluginID,
				"security_critical", cand.hook.SecurityCritical,
			)
			if isFailClosed(cand.hook) {
				return failClosedResponse(stage, resp)
			}
			continue
		}

		key := hookKey{pluginID: cand.pluginID, stage: stage}
		// An approved security_critical hook on an SMTP ingestion stage holds an
		// interception right explicitly granted by an administrator (for example
		// an anti-spam filter). A reject flood is exactly what it exists for, so
		// the reject-rate breaker must never bypass it. auth.* / console.* /
		// login.* stages stay protected so a hook can never lock people out.
		exempt := breakerExempt(stage, cand.hook)
		if !exempt {
			bypassed, recovered := guard.checkBypass(key)
			if bypassed {
				hookGuardBypassed.WithLabelValues(cand.pluginID, stage).Inc()
				continue
			}
			if recovered {
				m.logger.Info("hook reject-rate breaker closed; plugin hook active again",
					"stage", stage,
					"plugin_id", cand.pluginID,
				)
			}
		}

		callTimeout := resolveHookTimeout(cand.hook)

		var (
			hookResp plugingo.HookResponse
			err      error
		)
		// An approved security_critical fail-closed hook is always attempted:
		// a failure is answered fail-closed for that one message, but it must
		// not open a stage-level backoff window during which every message
		// (including benign ones) is deferred because of one poison message.
		hookCtx := candidateCallContext(pipelineCtx, cand.hook)
		// M4: attachment bytes only reach hooks the administrator explicitly
		// granted content access to; everybody else sees metadata + sha256.
		callReq := scopeRequestForHook(stage, cand.hook, req)
		if invoker != nil {
			callCtx, cancelCall := context.WithTimeout(hookCtx, callTimeout)
			hookResp, err = invoker(callCtx, cand.rt, callReq, callTimeout)
			cancelCall()
		} else {
			hookResp, err = invokeWasmHook(hookCtx, cand.rt, callReq, callTimeout)
		}

		if err != nil {
			if pipelineCtx.Err() != nil {
				// The pipeline budget ran out (or the caller went away) while
				// this plugin was running. rt.Call does not charge such
				// failures to the plugin, and neither do we.
				m.logger.Warn("hook aborted by pipeline budget or caller cancellation",
					"stage", stage,
					"plugin_id", cand.pluginID,
					"security_critical", cand.hook.SecurityCritical,
					"error", err,
				)
			} else {
				if !exempt {
					guard.record(key, false)
				}
				m.logger.Warn("hook invocation failed",
					"stage", stage,
					"plugin_id", cand.pluginID,
					"security_critical", cand.hook.SecurityCritical,
					"fail_policy", cand.hook.FailPolicy,
					"error", err,
				)
			}
			if isFailClosed(cand.hook) {
				return failClosedResponse(stage, resp)
			}
			if pipelineCtx.Err() == nil {
				resp.DegradedPlugins = append(resp.DegradedPlugins, cand.pluginID)
			}
			continue
		}

		terminal := isTerminalHookAction(hookResp.Action)
		tripped := false
		if !exempt {
			tripped = guard.record(key, terminal)
		}
		if tripped {
			hookGuardTrips.WithLabelValues(cand.pluginID, stage).Inc()
			m.logger.Warn("hook reject-rate breaker tripped; bypassing plugin hook",
				"audit", true,
				"stage", stage,
				"plugin_id", cand.pluginID,
				"bypass_for", rateBypassFor.String(),
				"window", rateWindow.String(),
			)
		}

		// Terminal actions (reject/defer/deny/require_challenge/quarantine) are
		// only honored for approved security_critical hooks (decision D5). A
		// hook that asks for one without holding that right is downgraded to a
		// plain allow, and its WHOLE response is discarded (headers, tags,
		// folder): an unapproved plugin must not be able to alter the message
		// through the very response whose decision was refused.
		if terminal && !cand.hook.canTerminate() {
			if !tripped {
				hookTerminalDowngraded.WithLabelValues(cand.pluginID, stage, hookResp.Action).Inc()
				m.logger.Warn("terminal hook action downgraded to allow and its side effects discarded: hook is not approved security_critical",
					"audit", true,
					"stage", stage,
					"plugin_id", cand.pluginID,
					"action", hookResp.Action,
					"security_critical", cand.hook.SecurityCritical,
					"approved", cand.hook.Approved,
					"discarded_headers", len(hookResp.Headers)+len(hookResp.SetHeaders),
					"discarded_tags", len(hookResp.Tags),
					"discarded_folder", hookResp.Folder != "",
				)
			}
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

		// A hook with the terminal right whose reject rate tripped the breaker
		// keeps its non-terminal outputs but its decision is bypassed.
		if !terminal || tripped {
			continue
		}

		resp.Action = hookResp.Action
		resp.Reason = hookResp.Reason
		resp.ChallengeID = hookResp.ChallengeID
		resp.ShortCircuitedBy = cand.pluginID
		return resp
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
			if !hook.Enabled || !hook.Approved || hook.Stage != stage {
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

const maxHookResponseBytes = 256 << 10 // 256 KiB

func isAuthOrConsoleHook(stage string) bool {
	return strings.HasPrefix(stage, "auth.") || strings.HasPrefix(stage, "console.") || strings.HasPrefix(stage, "login.")
}

func invokeWasmHook(ctx context.Context, rt *PluginRuntime, req plugingo.HookRequest, timeout time.Duration) (plugingo.HookResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.HookResponse{}, err
	}
	out, err := rt.Call(WithFailureScope(WithSyncHookContext(ctx), "hook:"+req.Stage), "on_hook", raw, timeout)
	if err != nil {
		return plugingo.HookResponse{}, err
	}
	if len(out) > maxHookResponseBytes {
		return plugingo.HookResponse{}, fmt.Errorf("pluginhost: on_hook response exceeds %d bytes", maxHookResponseBytes)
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

// candidateCallContext derives the context of one hook call. For an approved
// security_critical fail-closed hook it opts out of failure backoff (see
// WithoutBackoff); every other hook keeps the normal backoff.
func candidateCallContext(ctx context.Context, hook ApprovedHookSpec) context.Context {
	if hook.Approved && isFailClosed(hook) {
		return WithoutBackoff(ctx)
	}
	return ctx
}

func isFailClosed(hook ApprovedHookSpec) bool {
	return hook.SecurityCritical && hookapproval.IsFailClosedPolicy(hook.FailPolicy)
}

// breakerExempt reports whether hook is exempt from the reject-rate breaker:
// approved security_critical hooks on SMTP ingestion stages (smtp.inbound@1,
// smtp.submission@1, message.before_store@1). Hooks on any other stage,
// including auth.*, console.* and login.*, stay subject to the breaker.
func breakerExempt(stage string, hook ApprovedHookSpec) bool {
	return isSMTPStage(stage) && hook.canTerminate()
}

func isSMTPStage(stage string) bool {
	switch stage {
	case "smtp.inbound@1", "smtp.submission@1", "message.before_store@1":
		return true
	default:
		return false
	}
}

// safeModeResponse is the host's answer while a stage is bypassed because of
// safe mode: an unacknowledged integration.hook_stage_safe_mode row (any stage)
// or global recovery mode (`urmailctl safe-mode`, which only bypasses the
// auth/console/login stages; SMTP stages are never deferred by recovery mode
// alone). No plugin runs. The semantics are intentionally asymmetric:
//
//   - SMTP / storage stages (smtp.inbound@1, smtp.submission@1,
//     message.before_store@1) answer defer (451): senders retry, no mail is lost.
//   - every other stage, including auth.*, console.* and login.*, answers
//     allow so a broken or disabled plugin can never lock users or admins out.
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

func resolveHookTimeout(hook ApprovedHookSpec) time.Duration {
	maxBudget := DefaultSingleHookTimeout
	if hook.SecurityCritical {
		maxBudget = MaxSingleHookTimeout
	}
	if hook.TimeoutMS <= 0 {
		return DefaultSingleHookTimeout
	}
	configured := time.Duration(hook.TimeoutMS) * time.Millisecond
	if configured > maxBudget {
		return maxBudget
	}
	return configured
}
