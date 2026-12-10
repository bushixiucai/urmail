package hookapproval

import (
	"strings"
	"testing"
)

func TestIsFailClosedPolicy(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"fail-closed", true},
		{"fail_closed", true},
		{" Fail-Closed ", true},
		{"fail-open", false},
		{"", false},
		{"closed", false},
	} {
		if got := IsFailClosedPolicy(tc.in); got != tc.want {
			t.Errorf("IsFailClosedPolicy(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// The predicate is shared SQL: it must compare the stage and both security
// flags, otherwise a manifest upgrade could inherit a weaker approval.
func TestApprovedPredicateComparesStageAndSecurityFlags(t *testing.T) {
	for _, want := range []string{"ah->>'stage' = h.stage", "h.security_critical", "ah->>'security_critical'", "h.fail_policy", "ah->>'fail_policy'",
		// approved envelope (FX2 semantics merged into the single predicate)
		"h.priority", "ah->>'priority'", "h.timeout_ms", "ah->>'timeout_ms'"} {
		if !strings.Contains(ApprovedPredicate, want) {
			t.Errorf("ApprovedPredicate must contain %q", want)
		}
	}
	if !strings.Contains(FailClosedStagesSQL, "h.security_critical = true") || !strings.Contains(FailClosedStagesSQL, ApprovedPredicate) {
		t.Error("FailClosedStagesSQL must reuse ApprovedPredicate and require security_critical")
	}
}
