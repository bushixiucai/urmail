package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/maintenance"
)

type readinessTestEnv struct {
	maintDir  string
	dropInDir string
	key       ed25519.PrivateKey
}

func newReadinessTestEnv(t *testing.T) *readinessTestEnv {
	t.Helper()
	allowUpgradeTestUser(t)

	env := &readinessTestEnv{
		maintDir:  t.TempDir(),
		dropInDir: t.TempDir(),
	}
	_, env.key, _ = ed25519.GenerateKey(rand.Reader)
	keyPath := filepath.Join(t.TempDir(), "release-signing.key")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(env.key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("URMAIL_MAINTENANCE_ROOT", env.maintDir)
	envFile := filepath.Join(env.maintDir, "urmail.env")
	if err := os.WriteFile(envFile, []byte("URMAIL_DATABASE_URL=postgres://app@localhost/urmail\nURMAIL_DATABASE_URL_PLATFORM=postgres://platform@localhost/urmail\nURMAIL_QUOTE_HMAC_KEY=test-key\nURMAIL_POLICY_ENABLED=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("URMAIL_ENV_FILE", envFile)

	prevRuntime := activeReleaseRuntimeVerifier
	activeReleaseRuntimeVerifier = func(context.Context, *config.Config, string) error { return nil }
	t.Cleanup(func() { activeReleaseRuntimeVerifier = prevRuntime })
	prevAgent, prevVersion, prevNow, prevWindow, prevKey := activeAgentConfigStatus, activeMigrationVersion, readinessNow, readinessFreshnessWindow, releaseSigningKeyPath
	fixtureGeneration, genErr := latestEmbeddedMigrationVersion()
	if genErr != nil {
		t.Fatal(genErr)
	}
	fixtureDesired := fmt.Sprintf("gen-%d", fixtureGeneration)
	activeAgentConfigStatus = func(_ context.Context) (*readinessAgentSnapshot, error) {
		return &readinessAgentSnapshot{Ready: false, Desired: fixtureDesired, Applied: "old", Step: "prepared", ManifestSHA256: strings.Repeat("a", 64), AppliedAt: time.Now().UTC()}, nil
	}
	activeMigrationVersion = func(_ context.Context) (uint64, error) { return fixtureGeneration, nil }
	readinessNow = func() time.Time { return time.Now().UTC() }
	releaseSigningKeyPath = keyPath
	t.Cleanup(func() {
		activeAgentConfigStatus, activeMigrationVersion, readinessNow, releaseSigningKeyPath = prevAgent, prevVersion, prevNow, prevKey
		readinessFreshnessWindow = prevWindow
	})
	return env
}

func (e *readinessTestEnv) createV2Fence(t *testing.T, units []string) {
	t.Helper()
	meta := maintenance.UpgradeFenceMeta{
		Version:    2,
		CreatedAt:  time.Now().UTC(),
		Reason:     "readiness test fence",
		Operator:   "test-operator",
		Generation: readinessFixtureGeneration(t),
		Units:      units,
	}
	if err := maintenance.CreateUpgradeFence(e.maintDir, meta); err != nil {
		t.Fatalf("CreateUpgradeFence failed: %v", err)
	}
}

func (e *readinessTestEnv) writeReadiness(t *testing.T, key ed25519.PrivateKey, mutate func(*upgradeReadinessDoc)) {
	t.Helper()
	holdRaw, receiptRaw, err := maintenance.ReadUpgradeFenceRaw(e.maintDir)
	if err != nil {
		t.Fatal(err)
	}
	doc := upgradeReadinessDoc{
		Version:       readinessRecordVersion,
		RecordedAt:    readinessNow().UTC(),
		HoldSHA256:    sha256Sum(holdRaw),
		ReceiptSHA256: sha256Sum(receiptRaw),
		Generation:    readinessFixtureGeneration(t),
		AgentStatus:   &readinessAgentSnapshot{Ready: false, Desired: fmt.Sprintf("gen-%d", readinessFixtureGeneration(t)), Applied: "old", Step: "prepared", ManifestSHA256: strings.Repeat("a", 64)},
	}
	if mutate != nil {
		mutate(&doc)
	}
	payload, err := canonicalJSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(e.maintDir, DefaultReadinessRecordName)
	if err = os.WriteFile(recordPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(recordPath+".sig", []byte(hex.EncodeToString(ed25519.Sign(key, payload))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setReadinessUnitMock(t *testing.T, active map[string]bool, failStart string) func() {
	t.Helper()
	return setBackupUnitActionForTest(func(_ context.Context, action, unit string) (bool, error) {
		switch action {
		case "state":
			return active[unit], nil
		case "stop":
			active[unit] = false
			return false, nil
		case "start":
			if unit == failStart {
				return false, errors.New("simulated start failure")
			}
			active[unit] = true
			return true, nil
		default:
			return false, errors.New("unknown unit action")
		}
	})
}

func setMigrationVersionVerifierForTest(t *testing.T) func() {
	t.Helper()
	return setMigrationVerifierForTest(func(_ context.Context, _ string) error { return nil })
}

func readinessFixtureGeneration(t *testing.T) uint64 {
	t.Helper()
	version, err := latestEmbeddedMigrationVersion()
	if err != nil {
		t.Fatal(err)
	}
	return version
}

// readySnapshot builds a converged, ready live agent snapshot for one
// generation string.
func readySnapshot(generation string) *readinessAgentSnapshot {
	return &readinessAgentSnapshot{Ready: true, Degraded: false, Desired: generation, Applied: generation, Step: "ready"}
}

func TestReleaseAfterAgentReadyRewritesReceipt(t *testing.T) {
	env := newReadinessTestEnv(t)
	ctx := t.Context()
	reset := setReadinessUnitMock(t, map[string]bool{}, "")
	defer reset()
	resetVerifier := setMigrationVersionVerifierForTest(t)
	defer resetVerifier()

	env.createV2Fence(t, []string{"postfix.service"})
	env.writeReadiness(t, env.key, nil)

	recordPath := filepath.Join(maintenance.Root(env.maintDir), DefaultReadinessRecordName)
	preparedPayload, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var preparedDoc upgradeReadinessDoc
	if err = json.Unmarshal(preparedPayload, &preparedDoc); err != nil {
		t.Fatal(err)
	}
	if preparedDoc.AgentStatus.Ready || preparedDoc.AgentStatus.Step != "prepared" {
		t.Fatalf("fixture receipt must bind a prepared snapshot, got: %+v", preparedDoc.AgentStatus)
	}

	// The live agent has reached ready on the same desired generation the
	// receipt binds; the release must re-sign the receipt with that state.
	prev := activeLiveAgentStatus
	activeLiveAgentStatus = func(context.Context) (*readinessAgentSnapshot, error) {
		return readySnapshot(preparedDoc.AgentStatus.Desired), nil
	}
	t.Cleanup(func() { activeLiveAgentStatus = prev })

	if err = runUpgrade(ctx, []string{"release", "--root-dir", env.maintDir, "--drop-in-dir", env.dropInDir}); err != nil {
		t.Fatalf("release failed: %v", err)
	}

	payload, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	sigRaw, err := os.ReadFile(recordPath + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	var doc upgradeReadinessDoc
	if err = json.Unmarshal(payload, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.AgentStatus.Ready || doc.AgentStatus.Step != "ready" || doc.AgentStatus.Desired != preparedDoc.AgentStatus.Desired {
		t.Fatalf("receipt must bind the live ready snapshot, got: %+v", doc.AgentStatus)
	}
	if doc.HoldSHA256 != preparedDoc.HoldSHA256 || doc.Generation != preparedDoc.Generation {
		t.Fatal("rewritten receipt must keep the historical fence binding")
	}
	decoded, decodeErr := hex.DecodeString(strings.TrimSpace(string(sigRaw)))
	if decodeErr != nil || len(decoded) != ed25519.SignatureSize {
		t.Fatalf("rewritten signature malformed: %v", decodeErr)
	}
	if !ed25519.Verify(env.key.Public().(ed25519.PublicKey), payload, decoded) {
		t.Fatal("rewritten receipt signature does not verify against the new payload")
	}
}

// TestReleaseWithCrashedAgentKeepsPreparedReceipt covers the crash window: the
// live agent never answers the status query, so the receipt must stay exactly
// as signed (prepared) and the release must still complete with its audit.
func TestReleaseWithCrashedAgentKeepsPreparedReceipt(t *testing.T) {
	env := newReadinessTestEnv(t)
	ctx := t.Context()
	reset := setReadinessUnitMock(t, map[string]bool{}, "")
	defer reset()
	resetVerifier := setMigrationVersionVerifierForTest(t)
	defer resetVerifier()

	env.createV2Fence(t, []string{"postfix.service"})
	env.writeReadiness(t, env.key, nil)

	recordPath := filepath.Join(maintenance.Root(env.maintDir), DefaultReadinessRecordName)
	preparedPayload, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	prev := activeLiveAgentStatus
	activeLiveAgentStatus = func(context.Context) (*readinessAgentSnapshot, error) {
		return nil, os.ErrDeadlineExceeded // agent crashed before answering
	}
	t.Cleanup(func() { activeLiveAgentStatus = prev })

	if err = runUpgrade(ctx, []string{"release", "--root-dir", env.maintDir, "--drop-in-dir", env.dropInDir}); err != nil {
		t.Fatalf("release must not fail when only the receipt rewrite is unavailable: %v", err)
	}
	payload, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != string(preparedPayload) {
		t.Fatal("crashed agent must leave the signed receipt byte-identical (no rewrite)")
	}
}

// TestReleaseAuditFileBindsReleasedState: the completed-release audit file must
// exist after release and its digests must bind the exact hold bytes, signed
// readiness receipt bytes and guard set that were live at release time.
func TestReleaseAuditFileBindsReleasedState(t *testing.T) {
	env := newReadinessTestEnv(t)
	ctx := t.Context()
	reset := setReadinessUnitMock(t, map[string]bool{}, "")
	defer reset()
	resetVerifier := setMigrationVersionVerifierForTest(t)
	defer resetVerifier()

	env.createV2Fence(t, []string{"postfix.service"})
	env.writeReadiness(t, env.key, nil)

	// Install the same drop-in guard a real fenced site has, so the audit's
	// guard summary binds a non-empty, verifiable set.
	if _, err := maintenance.InstallDropInGuards(env.dropInDir, filepath.Join(env.maintDir, maintenance.DefaultUpgradeHoldFile), []string{"postfix.service"}); err != nil {
		t.Fatalf("install fixture guard: %v", err)
	}

	rawHold, rawFenceReceipt, err := maintenance.ReadUpgradeFenceRaw(env.maintDir)
	if err != nil {
		t.Fatal(err)
	}
	readinessPayload, err := os.ReadFile(filepath.Join(maintenance.Root(env.maintDir), DefaultReadinessRecordName))
	if err != nil {
		t.Fatal(err)
	}

	prev := activeLiveAgentStatus
	activeLiveAgentStatus = func(context.Context) (*readinessAgentSnapshot, error) { return nil, os.ErrDeadlineExceeded }
	t.Cleanup(func() { activeLiveAgentStatus = prev })

	if err = runUpgrade(ctx, []string{"release", "--root-dir", env.maintDir, "--drop-in-dir", env.dropInDir}); err != nil {
		t.Fatalf("release failed: %v", err)
	}

	auditPayload, err := os.ReadFile(filepath.Join(env.maintDir, maintenance.DefaultUpgradeAuditFile))
	if err != nil {
		t.Fatalf("completed-release audit file must exist after release: %v", err)
	}
	var entry maintenance.UpgradeAuditEntry
	if err = json.Unmarshal([]byte(strings.TrimSpace(string(auditPayload))), &entry); err != nil {
		t.Fatalf("audit line must parse: %v", err)
	}
	if entry.Action != "release-completed" || entry.Mode != "default" {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
	if entry.HoldSHA256 != sha256Sum(rawHold) {
		t.Fatal("audit hold digest must bind the exact released hold bytes")
	}
	if entry.ReceiptSHA256 != sha256Sum(rawFenceReceipt) {
		t.Fatal("audit receipt digest must bind the exact released fence receipt bytes")
	}
	if entry.ReadinessSHA256 != sha256Sum(readinessPayload) {
		t.Fatal("audit readiness digest must bind the exact signed readiness receipt bytes")
	}
	if len(entry.Guards) != 1 || entry.Guards[0] != "postfix.service" {
		t.Fatalf("audit must record the guarded unit set, got: %v", entry.Guards)
	}
	if entry.Generation != readinessFixtureGeneration(t) {
		t.Fatalf("audit must bind the fence generation, got: %d", entry.Generation)
	}
}

// TestDefaultReleaseAuditFailureRestoresFence: the completed-release record is
// mandatory in every mode; if it cannot be written the fence is restored and
// the release fails closed.
func TestDefaultReleaseAuditFailureRestoresFence(t *testing.T) {
	env := newReadinessTestEnv(t)
	ctx := t.Context()
	reset := setReadinessUnitMock(t, map[string]bool{}, "")
	defer reset()
	resetVerifier := setMigrationVersionVerifierForTest(t)
	defer resetVerifier()

	env.createV2Fence(t, []string{"postfix.service"})
	env.writeReadiness(t, env.key, nil)
	if err := os.Mkdir(filepath.Join(env.maintDir, maintenance.DefaultUpgradeAuditFile), 0o700); err != nil {
		t.Fatal(err)
	}

	err := runUpgrade(ctx, []string{"release", "--root-dir", env.maintDir, "--drop-in-dir", env.dropInDir})
	if err == nil || !strings.Contains(err.Error(), "cannot record completed-release audit") {
		t.Fatalf("expected completed-release audit refusal, got: %v", err)
	}
	if !maintenance.IsUpgradeHeld(env.maintDir) {
		t.Fatal("fence must be restored when the completed-release audit cannot be written")
	}
}
