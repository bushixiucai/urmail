// Package hookapproval holds the SQL that decides which declared plugin hooks
// are covered by the administrator's approval list, so every reader of
// integration.plugin_hooks (the plugin host's PG watcher, the core's stage
// policy source, and the gateway control plane) applies the same rule.
//
// Approval rule: a hook row (alias h) is approved when integration.plugins.approved_hooks
// (alias p) holds an entry for the same stage whose envelope still contains the
// registered row. The row must not ask for more than the administrator approved:
//
//   - priority is equal (an entry without a priority means the default, 100;
//     priority decides ordering among terminating hooks, so any change needs
//     re-approval);
//   - timeout_ms is not longer than the approved value (an entry without a
//     timeout means the default, 1000);
//   - a security_critical hook needs an approval entry that is security_critical
//     (security_critical unlocks terminating actions, so a manifest upgrade that
//     promotes a hook must not inherit the old, weaker approval);
//   - a fail-closed hook needs an approval entry that is fail-closed (fail-closed
//     makes a missing or failing hook defer mail).
//
// This is the single source of the rule. It mirrors the write-side check
// (integration/plugin hook_approval.go stageHookElevated) so that an upgrade
// which slipped past sync, or a hand-edited row, is still never served on the
// strength of an older approval. Every reader of integration.plugin_hooks (the
// plugin host's PG watcher, the core's stage policy source and the gateway
// control plane / safe-mode queries) must use these fragments instead of
// re-deriving the comparison.
package hookapproval

import "strings"

// RowFailClosedSQL is a boolean SQL expression, over the alias h
// (integration.plugin_hooks), that is true when the row's fail_policy is
// fail-closed ("fail-closed" or "fail_closed", any case, surrounding blanks
// ignored). The column CHECK only admits fail-open/fail-closed.
const RowFailClosedSQL = `lower(replace(btrim(COALESCE(h.fail_policy, '')), '_', '-')) = 'fail-closed'`

// approvalFailClosedSQL is RowFailClosedSQL for the approval entry (alias ah).
const approvalFailClosedSQL = `lower(replace(btrim(COALESCE(ah->>'fail_policy', '')), '_', '-')) = 'fail-closed'`

// ApprovedPredicate is a boolean SQL expression over the aliases h
// (integration.plugin_hooks) and p (integration.plugins). It is true when the
// row is covered by p.approved_hooks as described in the package comment.
const ApprovedPredicate = `EXISTS (
	SELECT 1
	FROM jsonb_array_elements(
		CASE WHEN jsonb_typeof(p.approved_hooks) = 'array' THEN p.approved_hooks ELSE '[]'::jsonb END
	) ah
	WHERE ah->>'stage' = h.stage
	  AND CASE WHEN h.priority = 0 THEN 100 ELSE h.priority END = CASE
	        WHEN ah->>'priority' ~ '^-?[0-9]{1,9}$' AND (ah->>'priority')::int <> 0
	        THEN (ah->>'priority')::int ELSE 100 END
	  AND CASE WHEN h.timeout_ms > 0 THEN h.timeout_ms ELSE 1000 END <= CASE
	        WHEN ah->>'timeout_ms' ~ '^[0-9]{1,9}$' AND (ah->>'timeout_ms')::int > 0
	        THEN (ah->>'timeout_ms')::int ELSE 1000 END
	  AND (NOT h.security_critical OR COALESCE(ah->>'security_critical', 'false') = 'true')
	  AND (NOT (` + RowFailClosedSQL + `) OR ` + approvalFailClosedSQL + `)
)`

// FailClosedStagesSQL selects the hook stages protected by at least one
// enabled, administrator-approved, security_critical fail-closed hook of an
// enabled plugin that has an active package. It mirrors the host's own rule
// (pluginhost.StageFailClosed: enabled && approved && security_critical &&
// fail-closed), so the core and the host agree on which stages must defer when
// the host is unreachable.
const FailClosedStagesSQL = `
	SELECT DISTINCT h.stage
	FROM integration.plugin_hooks h
	JOIN integration.plugins p ON p.id = h.plugin_id
	JOIN integration.plugin_packages pkg
	  ON pkg.plugin_id = p.id AND pkg.version = p.active_version
	WHERE p.enabled = true
	  AND h.enabled = true
	  AND h.security_critical = true
	  AND ` + RowFailClosedSQL + `
	  AND ` + "\n\t  " + ApprovedPredicate + `
	ORDER BY h.stage`

// IsFailClosedPolicy reports whether a fail_policy value means fail-closed. It
// accepts the same spellings as the plugin host.
func IsFailClosedPolicy(policy string) bool {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "fail-closed", "fail_closed":
		return true
	default:
		return false
	}
}
