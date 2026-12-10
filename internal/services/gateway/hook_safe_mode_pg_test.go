package gateway

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPGCrashLoopPutsCriticalStagesIntoSafeMode(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	svc, err := plugin.NewService(plugin.NewPGStore(platform.Pool), &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("1.2.0")

	critical := []plugin.HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500, FailPolicy: "fail-closed", SecurityCritical: true}}
	installB1Plugin(t, svc, "guard-plugin", critical)
	// A plugin whose critical hook was never approved must not trigger safe mode.
	installB1Plugin(t, svc, "unapproved-plugin", []plugin.HookManifest{})

	ctrl := &pgPluginHostControlStore{logger: zap.NewNop(), pool: platform.Pool}

	if err := ctrl.ReportPluginStatus(ctx, "unapproved-plugin", "disabled_crashloop", "boom"); err != nil {
		t.Fatalf("ReportPluginStatus(unapproved): %v", err)
	}
	var n int
	if err := platform.QueryRow(ctx, `SELECT count(*) FROM integration.hook_stage_safe_mode`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a crash-looping plugin without approved critical hooks must not enter safe mode, got %d rows", n)
	}

	if err := ctrl.ReportPluginStatus(ctx, "guard-plugin", "disabled_crashloop", "panic: boom"); err != nil {
		t.Fatalf("ReportPluginStatus(guard): %v", err)
	}
	var reason []byte
	if err := platform.QueryRow(ctx, `SELECT reason FROM integration.hook_stage_safe_mode WHERE stage = 'smtp.inbound@1' AND acked_at IS NULL`).Scan(&reason); err != nil {
		t.Fatalf("stage smtp.inbound@1 must be in safe mode: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(reason, &parsed); err != nil || parsed["cause"] != "crash_loop" || parsed["plugin_id"] != "guard-plugin" {
		t.Fatalf("unexpected safe mode reason %s (%v)", reason, err)
	}
	var state string
	if err := platform.QueryRow(ctx, `SELECT state FROM public.operational_alerts WHERE alert_key = 'hook_stage_safe_mode:smtp.inbound@1'`).Scan(&state); err != nil || state != "firing" {
		t.Fatalf("critical operational alert must be firing: state=%q err=%v", state, err)
	}
}

func TestPGCriticalStagesByPublisherIgnoresUnapprovedHooks(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	svc, err := plugin.NewService(plugin.NewPGStore(platform.Pool), &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("1.2.0")
	critical := []plugin.HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500, FailPolicy: "fail-closed", SecurityCritical: true}}
	installB1Plugin(t, svc, "approved-guard", critical)
	installB1Plugin(t, svc, "unapproved-guard", []plugin.HookManifest{})

	got, err := criticalFailClosedStagesFor(ctx, platform.Pool, true, "partner-pub")
	if err != nil {
		t.Fatalf("criticalFailClosedStagesFor: %v", err)
	}
	if !slices.Equal(got["approved-guard"], []string{"smtp.inbound@1"}) {
		t.Fatalf("approved critical hook must be reported, got %v", got)
	}
	if _, ok := got["unapproved-guard"]; ok {
		t.Fatalf("an unapproved hook must not be reported: %v", got)
	}

	store := &pgPluginHookSafeModeStore{pool: platform.Pool}
	activated := activatePublisherRevocationSafeMode(ctx, store, zap.NewNop(), "partner-pub", []string{"approved-guard", "unapproved-guard"}, got)
	if !slices.Equal(activated, []string{"smtp.inbound@1"}) {
		t.Fatalf("activated stages = %v", activated)
	}
	var cause string
	if err := platform.QueryRow(ctx, `SELECT reason->>'cause' FROM integration.hook_stage_safe_mode WHERE stage = 'smtp.inbound@1'`).Scan(&cause); err != nil || cause != "publisher_revoked" {
		t.Fatalf("revocation safe mode reason: cause=%q err=%v", cause, err)
	}
}

type fakeSafeModeStore struct {
	activated []string
	failStage string
}

func (f *fakeSafeModeStore) CriticalStagesByPublisher(context.Context, string) (map[string][]string, error) {
	return map[string][]string{}, nil
}

func (f *fakeSafeModeStore) ActivateStageSafeMode(_ context.Context, stage string, _ json.RawMessage) error {
	if stage == f.failStage {
		return context.DeadlineExceeded
	}
	f.activated = append(f.activated, stage)
	return nil
}

// Revocation already succeeded; a failing safe-mode write must neither panic nor
// hide the stages that were activated.
func TestActivatePublisherRevocationSafeModeIsBestEffortAndDeduplicated(t *testing.T) {
	store := &fakeSafeModeStore{failStage: "smtp.submission@1"}
	critical := map[string][]string{
		"a": {"smtp.inbound@1", "smtp.submission@1"},
		"b": {"smtp.inbound@1", "message.before_store@1"},
		"c": {"auth.login@1"}, // not among the disabled plugins
	}
	got := activatePublisherRevocationSafeMode(context.Background(), store, nil, "pub", []string{"a", "b"}, critical)
	want := []string{"message.before_store@1", "smtp.inbound@1"}
	if !slices.Equal(got, want) {
		t.Fatalf("activated = %v, want %v", got, want)
	}
	if got := activatePublisherRevocationSafeMode(context.Background(), nil, nil, "pub", []string{"a"}, critical); got != nil {
		t.Fatalf("nil store must be a no-op, got %v", got)
	}
}
