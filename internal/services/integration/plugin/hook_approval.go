package plugin

import (
	"strings"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// defaultStageHookTimeoutMS is the effective timeout of a stage hook that does not
// declare timeout_ms (mirrors the default written by syncPluginHooksTx).
const defaultStageHookTimeoutMS = contracts.DefaultStageHookTimeoutMS

func normalizedStageHookTimeout(ms int) int {
	return contracts.NormalizeStageHookTimeoutMS(ms)
}

func isFailClosed(policy string) bool {
	return strings.EqualFold(strings.TrimSpace(policy), FailPolicyClosed)
}

// stageHookElevated reports whether next grants more than approved for the same
// stage: a different priority, a longer timeout, fail-closed semantics, or the
// security_critical flag (which unlocks terminating actions).
func stageHookElevated(approved, next HookManifest) bool {
	if approved.Priority != next.Priority {
		return true
	}
	if normalizedStageHookTimeout(next.TimeoutMS) > normalizedStageHookTimeout(approved.TimeoutMS) {
		return true
	}
	if isFailClosed(next.FailPolicy) && !isFailClosed(approved.FailPolicy) {
		return true
	}
	return next.SecurityCritical && !approved.SecurityCritical
}

// backendHookElevated is the backend-hook counterpart of stageHookElevated.
func backendHookElevated(approved, next BackendHookManifest) bool {
	if approved.Priority != next.Priority {
		return true
	}
	if normalizedBackendHookTimeout(next.TimeoutMS) > normalizedBackendHookTimeout(approved.TimeoutMS) {
		return true
	}
	if isFailClosed(next.FailPolicy) && !isFailClosed(approved.FailPolicy) {
		return true
	}
	return next.SecurityCritical && !approved.SecurityCritical
}

func backendHookKey(h BackendHookManifest) string {
	return strings.TrimSpace(h.Type) + ":" + strings.TrimSpace(h.Hook)
}

// backendHooksExpanded reports whether next declares any backend hook that is not
// fully covered by prev. Every field (type, hook, priority, timeout, fail policy and
// security_critical) is compared; any enlargement requires operator re-approval.
func backendHooksExpanded(prev, next []BackendHookManifest) bool {
	for _, n := range next {
		if !backendHookCovered(prev, n) {
			return true
		}
	}
	return false
}

func backendHookCovered(approved []BackendHookManifest, n BackendHookManifest) bool {
	key := backendHookKey(n)
	for _, a := range approved {
		if backendHookKey(a) == key && !backendHookElevated(a, n) {
			return true
		}
	}
	return false
}

// effectiveApprovedHooks returns the declared stage hooks that are fully covered by
// the approved list. Hooks that were never approved, or that now ask for more than
// was approved, are dropped (never silently activated).
func effectiveApprovedHooks(declared, approved []HookManifest) []HookManifest {
	out := make([]HookManifest, 0, len(declared))
	for _, d := range declared {
		for _, a := range approved {
			if a.Stage == d.Stage && !stageHookElevated(a, d) {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

// effectiveApprovedBackendHooks is the backend-hook counterpart of effectiveApprovedHooks.
func effectiveApprovedBackendHooks(declared, approved []BackendHookManifest) []BackendHookManifest {
	out := make([]BackendHookManifest, 0, len(declared))
	for _, d := range declared {
		if backendHookCovered(approved, d) {
			out = append(out, d)
		}
	}
	return out
}

// selectBackendHooks picks the declared backend hooks whose (type, hook) is listed in want.
func selectBackendHooks(declared, want []BackendHookManifest) []BackendHookManifest {
	allowed := make(map[string]struct{}, len(want))
	for _, w := range want {
		allowed[backendHookKey(w)] = struct{}{}
	}
	out := make([]BackendHookManifest, 0, len(declared))
	for _, d := range declared {
		if _, ok := allowed[backendHookKey(d)]; ok {
			out = append(out, d)
		}
	}
	return out
}

// hasRecordedHookApproval reports whether the stored approved lists carry an explicit
// operator decision that must be honoured as-is on a later enable without a list:
// either the approval was recorded explicitly (HookApprovalRecorded, which also covers
// "approved zero hooks") or, for rows written before the marker existed, a non-empty
// list is present. An empty list alone is ambiguous only for never-approved rows,
// which ApprovedByOperator already excludes.
func hasRecordedHookApproval(p PluginRecord, listLen int) bool {
	return p.ApprovedByOperator && (p.HookApprovalRecorded || listLen > 0)
}

// resolveApprovedStageHooks computes the stage hooks an enable call approves:
//   - an explicit operator list wins (nil = not provided, an empty non-nil slice =
//     "approve none");
//   - otherwise a previously recorded approval is reused, never expanded, and an
//     earlier "approved zero hooks" decision stays zero;
//   - a first-time enable (nothing recorded yet) approves every declared hook.
func resolveApprovedStageHooks(p PluginRecord, explicit []HookManifest) []HookManifest {
	var out []HookManifest
	switch {
	case explicit != nil:
		allowed := make(map[string]struct{}, len(explicit))
		for _, h := range explicit {
			allowed[h.Stage] = struct{}{}
		}
		for _, mh := range p.Manifest.Hooks {
			if _, ok := allowed[mh.Stage]; ok {
				out = append(out, mh)
			}
		}
	case hasRecordedHookApproval(p, len(p.ApprovedHooks)):
		out = effectiveApprovedHooks(p.Manifest.Hooks, p.ApprovedHooks)
	default:
		out = append(out, p.Manifest.Hooks...)
	}
	if out == nil {
		out = []HookManifest{}
	}
	return out
}

// resolveApprovedBackendHooks is the backend-hook counterpart of resolveApprovedStageHooks.
func resolveApprovedBackendHooks(p PluginRecord, explicit []BackendHookManifest) []BackendHookManifest {
	var out []BackendHookManifest
	switch {
	case explicit != nil:
		out = selectBackendHooks(p.Manifest.BackendHooks, explicit)
	case hasRecordedHookApproval(p, len(p.ApprovedBackendHooks)):
		out = effectiveApprovedBackendHooks(p.Manifest.BackendHooks, p.ApprovedBackendHooks)
	default:
		out = append(out, p.Manifest.BackendHooks...)
	}
	if out == nil {
		out = []BackendHookManifest{}
	}
	return out
}
