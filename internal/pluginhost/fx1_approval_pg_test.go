package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// M10(b): approval matching compares the stage AND the security semantics
// (security_critical, fail-closed) of the declared hook against the
// administrator's approved_hooks entry. A manifest upgrade that promotes a hook
// must not inherit an older, weaker approval.
func TestWatcherApprovalComparesStageSecurityCriticalAndFailPolicy(t *testing.T) {
	// Migration 0179 REVOKE...FROM urmail_roundcube after 0075 dropped the
	// role. Pin a placeholder object in the maintenance database so DROP ROLE
	// in 0075 keeps the inert role around for later migrations.
	ensureRetiredRoundcubeRole(t)
	platform, _ := testdb.OpenMigrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	type entry struct {
		Stage            string `json:"stage"`
		SecurityCritical bool   `json:"security_critical"`
		FailPolicy       string `json:"fail_policy,omitempty"`
	}
	cases := []struct {
		name         string
		declared     entry // integration.plugin_hooks row
		approved     []entry
		wantApproved bool
	}{
		{"exact security_critical fail-closed", entry{"case-a@1", true, "fail-closed"}, []entry{{"case-a@1", true, "fail-closed"}}, true},
		{"declared promoted to security_critical, approval is not", entry{"case-b@1", true, "fail-open"}, []entry{{"case-b@1", false, "fail-open"}}, false},
		{"declared promoted to fail-closed, approval is fail-open", entry{"case-c@1", false, "fail-closed"}, []entry{{"case-c@1", false, "fail-open"}}, false},
		{"declared fail-closed, approval has no fail_policy", entry{"case-d@1", false, "fail-closed"}, []entry{{"case-d@1", false, ""}}, false},
		{"approval is stronger than declared", entry{"case-e@1", false, "fail-open"}, []entry{{"case-e@1", true, "fail-closed"}}, true},
		{"plain hook, plain approval", entry{"case-f@1", false, "fail-open"}, []entry{{"case-f@1", false, "fail-open"}}, true},
		{"other stage approved only", entry{"case-g@1", false, "fail-open"}, []entry{{"case-other@1", false, "fail-open"}}, false},
		{"no approvals at all", entry{"case-h@1", false, "fail-open"}, nil, false},
		{"fail_closed spelling is accepted", entry{"case-i@1", true, "fail-closed"}, []entry{{"case-i@1", true, "fail_closed"}}, true},
	}

	wantFailClosedStages := []string{}
	for i, tc := range cases {
		id := fmt.Sprintf("fx1-plug-%d", i)
		approved := tc.approved
		if approved == nil {
			approved = []entry{}
		}
		approvedJSON, _ := json.Marshal(approved)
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
			INSERT INTO integration.plugin_hooks (plugin_id, stage, fail_policy, security_critical, enabled)
			VALUES ($1, $2, $3, $4, true)`, id, tc.declared.Stage, tc.declared.FailPolicy, tc.declared.SecurityCritical); err != nil {
			t.Fatalf("%s: insert hook: %v", tc.name, err)
		}
		if tc.wantApproved && tc.declared.SecurityCritical && hookapproval.IsFailClosedPolicy(tc.declared.FailPolicy) {
			wantFailClosedStages = append(wantFailClosedStages, tc.declared.Stage)
		}
	}

	src := &PGPluginSource{Pool: platform.Pool}
	specs, err := src.ListEnabledPlugins(ctx)
	if err != nil {
		t.Fatalf("ListEnabledPlugins: %v", err)
	}
	byID := map[string]PluginSpec{}
	for _, s := range specs {
		byID[s.PluginID] = s
	}
	for i, tc := range cases {
		spec, ok := byID[fmt.Sprintf("fx1-plug-%d", i)]
		if !ok || len(spec.ApprovedHooks) != 1 {
			t.Fatalf("%s: spec missing or wrong hook count: %+v", tc.name, spec)
		}
		if got := spec.ApprovedHooks[0].Approved; got != tc.wantApproved {
			t.Errorf("%s: approved = %v, want %v", tc.name, got, tc.wantApproved)
		}
	}

	// The core's stage-policy query applies the same predicate, so the core and
	// the host agree on which stages must defer when the host is down.
	rows, err := platform.Query(ctx, hookapproval.FailClosedStagesSQL)
	if err != nil {
		t.Fatalf("FailClosedStagesSQL: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var stage string
		if err := rows.Scan(&stage); err != nil {
			t.Fatal(err)
		}
		got = append(got, stage)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	sort.Strings(wantFailClosedStages)
	if strings.Join(got, ",") != strings.Join(wantFailClosedStages, ",") {
		t.Fatalf("FailClosedStagesSQL = %v, want %v", got, wantFailClosedStages)
	}
}

// ensureRetiredRoundcubeRole creates the retired urmail_roundcube role (and a
// retaining object in the maintenance database) so a fresh fixture can apply
// every migration, including 0179 which still names the role in a REVOKE.
func ensureRetiredRoundcubeRole(t *testing.T) {
	t.Helper()
	dsn := testdb.RequireDatabaseURL(t)
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = "postgres"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect maintenance db: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, `
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_roundcube') THEN
  CREATE ROLE urmail_roundcube NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
 END IF;
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_migrate')
    AND NOT pg_has_role('urmail_migrate', 'urmail_roundcube', 'MEMBER') THEN
  GRANT urmail_roundcube TO urmail_migrate;
 END IF;
END $$`); err != nil {
		t.Fatal(err)
	}
	// An object owned by the role in a sibling database keeps DROP ROLE from
	// succeeding in migration 0075 (dependent_objects_still_exist).
	if _, err := conn.Exec(ctx, `
CREATE SCHEMA IF NOT EXISTS fx1_roundcube_hold AUTHORIZATION urmail_roundcube`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		_, _ = conn.Exec(cctx, `DROP SCHEMA IF EXISTS fx1_roundcube_hold CASCADE`)
	})
}
