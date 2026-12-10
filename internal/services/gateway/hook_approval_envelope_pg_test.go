package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// FX6: the gateway's host-control listing, the safe-mode query and the core's
// stage-policy query all use hookapproval.ApprovedPredicate. The rule is the
// stage match PLUS the approved envelope: priority equal, timeout not longer,
// security_critical / fail-closed not beyond what was approved.
func TestPGHookApprovalEnvelopeSharedPredicate(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)

	type hookRow struct {
		Stage            string
		Priority         int
		TimeoutMS        int
		FailPolicy       string
		SecurityCritical bool
	}
	// approvedEntry is a raw JSON object so cases can omit fields.
	type approvedEntry = map[string]any

	crit := hookRow{"c@1", 10, 500, "fail-closed", true}
	cases := []struct {
		name string
		row  hookRow
		// approved is the raw approved_hooks JSON (nil => empty list).
		approved any
		want     bool
	}{
		{"exact envelope",
			crit, []approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, true},
		{"timeout lowered by upgrade stays inside the envelope",
			hookRow{"c@1", 10, 300, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, true},
		{"timeout raised beyond approval",
			hookRow{"c@1", 10, 1500, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, false},
		{"priority changed",
			hookRow{"c@1", 5, 500, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, false},
		{"hook promoted to security_critical after a plain approval",
			hookRow{"c@1", 10, 500, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": false}}, false},
		{"hook promoted to fail-closed after a fail-open approval",
			hookRow{"c@1", 10, 500, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-open", "security_critical": true}}, false},
		{"only a different stage approved",
			crit, []approvedEntry{{"stage": "other@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, false},
		{"empty approval list", crit, []approvedEntry{}, false},
		{"approved_hooks is not an array", crit, map[string]any{"stage": "c@1"}, false},
		{"approval omits priority/timeout: defaults 100/1000 apply",
			hookRow{"c@1", 100, 1000, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "fail_policy": "fail-closed", "security_critical": true}}, true},
		{"approval omits timeout but the hook asks for more than the default",
			hookRow{"c@1", 100, 2000, "fail-closed", true},
			[]approvedEntry{{"stage": "c@1", "fail_policy": "fail-closed", "security_critical": true}}, false},
		{"fail_closed spelling in the approval",
			crit, []approvedEntry{{"stage": "c@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail_closed", "security_critical": true}}, true},
		{"approval is stronger than the plain hook",
			hookRow{"c@1", 20, 100, "fail-open", false},
			[]approvedEntry{{"stage": "c@1", "priority": 20, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}}, true},
	}

	for i, tc := range cases {
		id := fmt.Sprintf("fx6-env-%d", i)
		// Distinct stage per case so the core stage-policy result is attributable.
		stage := fmt.Sprintf("fx6-case-%d@1", i)
		if tc.row.Stage != "" {
			tc.row.Stage = stage
		}
		approvedJSON := []byte("[]")
		if tc.approved != nil {
			if entries, ok := tc.approved.([]approvedEntry); ok {
				for _, e := range entries {
					if e["stage"] == "c@1" {
						e["stage"] = stage
					}
				}
			}
			var err error
			if approvedJSON, err = json.Marshal(tc.approved); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := platform.Exec(ctx, `
			INSERT INTO integration.plugins (id, version, image_digest, manifest, enabled, active_version, approved_hooks)
			VALUES ($1, '1.0.0', 'd', '{}'::jsonb, true, '1.0.0', $2::jsonb)`, id, string(approvedJSON)); err != nil {
			t.Fatalf("%s: insert plugin: %v", tc.name, err)
		}
		if _, err := platform.Exec(ctx, `
			INSERT INTO integration.plugin_packages (plugin_id, version, digest, package_bytes, signature, publisher, manifest)
			VALUES ($1, '1.0.0', 'd', '\x00', 's', 'p', '{}'::jsonb)`, id); err != nil {
			t.Fatalf("%s: insert package: %v", tc.name, err)
		}
		if _, err := platform.Exec(ctx, `
			INSERT INTO integration.plugin_hooks (plugin_id, stage, priority, timeout_ms, fail_policy, security_critical, enabled)
			VALUES ($1, $2, $3, $4, $5, $6, true)`,
			id, tc.row.Stage, tc.row.Priority, tc.row.TimeoutMS, tc.row.FailPolicy, tc.row.SecurityCritical); err != nil {
			t.Fatalf("%s: insert hook: %v", tc.name, err)
		}
	}

	// 1. Host control listing (gateway -> plugin host).
	ctrl := &pgPluginHostControlStore{logger: zap.NewNop(), pool: platform.Pool}
	resp, err := ctrl.ListEnabledHostPlugins(ctx)
	if err != nil {
		t.Fatalf("ListEnabledHostPlugins: %v", err)
	}
	listed := map[string]int{}
	for _, p := range resp.Plugins {
		listed[p.ID] = len(p.ApprovedHooks)
	}

	// 2. Safe-mode query (gateway).
	ids := make([]string, 0, len(cases))
	for i := range cases {
		ids = append(ids, fmt.Sprintf("fx6-env-%d", i))
	}
	protected, err := criticalFailClosedStagesFor(ctx, platform.Pool, false, ids)
	if err != nil {
		t.Fatalf("criticalFailClosedStagesFor: %v", err)
	}

	// 3. Core stage policy.
	rows, err := platform.Query(ctx, hookapproval.FailClosedStagesSQL)
	if err != nil {
		t.Fatalf("FailClosedStagesSQL: %v", err)
	}
	var coreStages []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		coreStages = append(coreStages, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	for i, tc := range cases {
		id := fmt.Sprintf("fx6-env-%d", i)
		stage := fmt.Sprintf("fx6-case-%d@1", i)
		if got := listed[id] == 1; got != tc.want {
			t.Errorf("%s: host control listing approved=%v, want %v", tc.name, got, tc.want)
		}
		// Only critical fail-closed rows can be protected stages.
		wantProtected := tc.want && tc.row.SecurityCritical && tc.row.FailPolicy == "fail-closed"
		if got := slices.Contains(protected[id], stage); got != wantProtected {
			t.Errorf("%s: safe-mode protected=%v, want %v", tc.name, got, wantProtected)
		}
		if got := slices.Contains(coreStages, stage); got != wantProtected {
			t.Errorf("%s: core stage policy=%v, want %v", tc.name, got, wantProtected)
		}
	}
}
