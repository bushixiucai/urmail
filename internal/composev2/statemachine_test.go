package composev2

// Five-state release state machine tests (r3 R2, PM 0b05876e):
// happy path, PRESTART-VERIFY negative surfaces, TEMP-START policy violation,
// probe failure → STEADY-STOP (started-set confirmed), atom consumption.
import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mkaKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func mkaReceipt(now time.Time, gen uint64, cand string) PreflightReceipt {
	return PreflightReceipt{Version: 1, Nonce: "sm-n-1", Generation: gen, Candidate: cand,
		SourceIdentity: "host-synth/db-synth", BackupRunID: 42,
		BackupState: "success", OffsiteState: "uploaded", CreatedAt: now, FreshWindowSec: 3600}
}

func newSM(t *testing.T, states map[string]string) (*ReleaseStateMachine, *fakeRunner) {
	t.Helper()
	runner := &fakeRunner{state: states}
	e := newTestEntry(runner, false, true)
	return &ReleaseStateMachine{Entry: e, Runner: runner, Now: time.Now}, runner
}

func TestSMHappyPath(t *testing.T) {
	pub, priv := mkaKey(t)
	sm, runner := newSM(t, map[string]string{
		"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped",
	})
	sm.SMTPProbe = func() (string, error) { return "220 closed OK", nil }
	sm.IMAPProbe = func() (string, error) { return "* OK IMAP4rev1 ready", nil }
	sm.Healthz = func() (string, error) { return "ok", nil }

	now := time.Now()
	r := mkaReceipt(now, 7, "cand-joint")
	manifest := []byte("manifest-content")
	manifestSHA := sha256Hex(manifest)
	r.ManifestSHA256 = manifestSHA
	r.ManifestBytes = int64(len(manifest))
	mj, sig, _ := SignReceipt(priv, r)
	inputs := ReleaseInputs{
		ReceiptJSON: mj, SigHex: sig, PubKey: pub,
		Generation: 7, Candidate: "cand-joint",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry:               NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		ExpectedSourceIdentity: "host-synth/db-synth",
		OpLockFingerprint:      "diag-lock-fp",
		TempStartApproved:      []string{"urmaild", "postfix", "dovecot"},
	}
	sm.LookupBackup = func(ctx context.Context, id int64) (string, string, error) { return "success", "uploaded", nil }
	res, err := sm.Run(pub, inputs)
	if err != nil {
		t.Fatalf("happy path err: %v res=%+v", err, res)
	}
	if res.State != StateReleaseCommit {
		t.Fatalf("final state = %s, want RELEASE-COMMIT", res.State)
	}
	if len(res.StartedSet) != 3 {
		t.Fatalf("started-set = %v, want 3 writers", res.StartedSet)
	}
	for _, s := range res.StartedSet {
		if runner.state[s] != "running" {
			t.Fatalf("%s not running after release", s)
		}
	}
	raw, rErr := os.ReadFile(inputs.Registry.path)
	if rErr != nil {
		t.Fatalf("read consumption file: %v", rErr)
	}
	var cf consumptionFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		t.Fatalf("unmarshal consumption: %v", err)
	}
	if len(cf.Records) != 1 || cf.Records[0].OpLockFingerprint != "diag-lock-fp" {
		t.Fatalf("persisted OpLockFingerprint = %+v, want diag-lock-fp", cf.Records)
	}
}

func TestSMWrongGeneration(t *testing.T) {
	pub, priv := mkaKey(t)
	sm, _ := newSM(t, map[string]string{})
	now := time.Now()
	r := mkaReceipt(now, 9, "cand-a")
	manifest := []byte("m")
	r.ManifestSHA256 = sha256Hex(manifest)
	r.ManifestBytes = int64(len(manifest))
	mj, sig, _ := SignReceipt(priv, r)
	inputs := ReleaseInputs{ReceiptJSON: mj, SigHex: sig, PubKey: pub, Generation: 8, Candidate: "cand-a",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry: NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		OpLockFingerprint: "diag-lock-fp",}
	sm.LookupBackup = func(ctx context.Context, id int64) (string, string, error) { return "success", "uploaded", nil }
	_, err := sm.Run(pub, inputs)
	if err == nil || !strings.Contains(err.Error(), "generation") {
		t.Fatalf("generation mismatch err = %v, want generation mismatch", err)
	}
}

func TestSMExpiredReceipt(t *testing.T) {
	pub, priv := mkaKey(t)
	sm, _ := newSM(t, map[string]string{})
	r := mkaReceipt(time.Now().Add(-2*time.Hour), 7, "cand-a")
	manifest := []byte("m")
	r.ManifestSHA256 = sha256Hex(manifest)
	r.ManifestBytes = int64(len(manifest))
	mj, sig, _ := SignReceipt(priv, r)
	inputs := ReleaseInputs{ReceiptJSON: mj, SigHex: sig, PubKey: pub, Generation: 7, Candidate: "cand-a",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry: NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		OpLockFingerprint: "diag-lock-fp",}
	sm.LookupBackup = func(ctx context.Context, id int64) (string, string, error) { return "success", "uploaded", nil }
	_, err := sm.Run(pub, inputs)
	if err == nil || !strings.Contains(err.Error(), "freshness") {
		t.Fatalf("expired err = %v, want freshness", err)
	}
}

func TestSMTempStartPolicyViolation(t *testing.T) {
	pub, priv := mkaKey(t)
	sm, _ := newSM(t, map[string]string{
		"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped",
	})
	sm.SMTPProbe = func() (string, error) { return "OK", nil }
	sm.IMAPProbe = func() (string, error) { return "OK", nil }
	now := time.Now()
	r := mkaReceipt(now, 7, "cand-a")
	mj, sig, _ := SignReceipt(priv, r)
	// 授权清单不含 dove——状态机尝试启动 dove→ControlEntry.TempStartAllowed 拒（START-POLICY-VIOLATION）→STEADY-STOP
	manifest := []byte("policy-manifest")
	r.ManifestSHA256 = sha256Hex(manifest)
	r.ManifestBytes = int64(len(manifest))
	inputs := ReleaseInputs{ReceiptJSON: mj, SigHex: sig, PubKey: pub, Generation: 7, Candidate: "cand-a",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry:               NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		ExpectedSourceIdentity: "host-synth/db-synth",
		OpLockFingerprint:      "diag-lock-fp",
		TempStartApproved:      []string{"urmaild", "rogue-extra"}}
	sm.LookupBackup = func(ctx context.Context, id int64) (string, string, error) { return "success", "uploaded", nil }
	_, err := sm.Run(pub, inputs)
	if err == nil {
		t.Fatal("policy violation must fail")
	}
}

func TestSMProbeFailSteadyStop(t *testing.T) {
	pub, priv := mkaKey(t)
	sm, runner := newSM(t, map[string]string{
		"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped",
	})
	// SMTP 探针失败 → STEADY-STOP
	sm.SMTPProbe = func() (string, error) { return "", &testProbeErr{"connection refused"} }
	sm.Healthz = func() (string, error) { return "ok", nil }
	sm.IMAPProbe = func() (string, error) { return "OK", nil }
	now := time.Now()
	r := mkaReceipt(now, 7, "cand-a")
	manifest := []byte("probe-test-manifest")
	r.ManifestSHA256 = sha256Hex(manifest)
	r.ManifestBytes = int64(len(manifest))
	mj, sig, _ := SignReceipt(priv, r)
	inputs := ReleaseInputs{ReceiptJSON: mj, SigHex: sig, PubKey: pub, Generation: 7, Candidate: "cand-a",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry:               NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		ExpectedSourceIdentity: "host-synth/db-synth",
		OpLockFingerprint:      "diag-lock-fp",
		TempStartApproved:      []string{"urmaild", "postfix", "dovecot"}}
	sm.LookupBackup = func(ctx context.Context, id int64) (string, string, error) { return "success", "uploaded", nil }
	res, err := sm.Run(pub, inputs)
	if err == nil {
		t.Fatal("probe fail must return non-zero")
	}
	if res.State != StateSteadyStop {
		t.Fatalf("final state = %s, want STEADY-STOP", res.State)
	}
	// started-set 全停
	for _, s := range res.StartedSet {
		if runner.state[s] != "stopped" {
			t.Fatalf("%s not stopped after steady-stop: %s", s, runner.state[s])
		}
	}
	// transcript 含探针原文摘要
	if len(res.ProbeDigests) == 0 {
		t.Fatal("probe digests missing from result")
	}
}

func errString2(s string) error { return &testProbeErr{s} }

type testProbeErr struct{ s string }

func (e *testProbeErr) Error() string { return e.s }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSMPrestartChecksFailClosedWithoutConsumingNonce(t *testing.T) {
	pub, priv := mkaKey(t)
	now := time.Now()
	manifest := []byte("precheck-manifest")
	mSHA := sha256Hex(manifest)

	mkInputs := func(nonce string, reg *ConsumptionRegistry) ReleaseInputs {
		r := mkaReceipt(now, 7, "cand-a")
		r.Nonce = nonce
		r.ManifestSHA256 = mSHA
		r.ManifestBytes = int64(len(manifest))
		mj, sig, _ := SignReceipt(priv, r)
		return ReleaseInputs{
			ReceiptJSON: mj, SigHex: sig, PubKey: pub,
			Generation: 7, Candidate: "cand-a",
			ManifestOnDisk: manifest, ManifestExist: true,
			Registry:               reg,
			ExpectedSourceIdentity: "host-synth/db-synth",
			OpLockFingerprint:      "diag-lock-fp",
			TempStartApproved:      []string{"urmaild"},
		}
	}

	okBackup := func(context.Context, int64) (string, string, error) { return "success", "uploaded", nil }

	cases := []struct {
		name  string
		setup func(sm *ReleaseStateMachine, in *ReleaseInputs)
	}{
		{
			name:  "Registry nil",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { in.Registry = nil },
		},
		{
			name:  "LookupBackup nil",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { sm.LookupBackup = nil },
		},
		{
			name: "LookupBackup error",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) {
				sm.LookupBackup = func(context.Context, int64) (string, string, error) {
					return "", "", errors.New("db down")
				}
			},
		},
		{
			name: "LookupBackup not success+uploaded",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) {
				sm.LookupBackup = func(context.Context, int64) (string, string, error) {
					return "failed", "pending", nil
				}
			},
		},
		{
			name:  "ExpectedSourceIdentity empty",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { in.ExpectedSourceIdentity = "" },
		},
		{
			name:  "ExpectedSourceIdentity mismatch",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { in.ExpectedSourceIdentity = "other-host/db" },
		},
		{
			name:  "OpLockFingerprint empty",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { in.OpLockFingerprint = "" },
		},
		{
			name:  "Healthz probe nil",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { sm.Healthz = nil },
		},
		{
			name:  "IMAPProbe nil",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { sm.IMAPProbe = nil },
		},
		{
			name:  "SMTPProbe nil",
			setup: func(sm *ReleaseStateMachine, in *ReleaseInputs) { sm.SMTPProbe = nil },
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyRunner{state: map[string]string{"urmaild": "stopped"}}
			entry := &ControlEntry{
				Runner:         spy,
				Project:        SyntheticProject,
				AllowedProject: SyntheticProject,
				Writers:        []string{"urmaild"},
				ReadOnly:       func() bool { return false },
				HasOpLock:      func() bool { return true },
				Log:            &ControlLog{},
			}
			sm := &ReleaseStateMachine{
				Entry:        entry,
				Runner:       spy,
				Now:          time.Now,
				Healthz:      func() (string, error) { return "ok", nil },
				IMAPProbe:    func() (string, error) { return "ok", nil },
				SMTPProbe:    func() (string, error) { return "ok", nil },
				LookupBackup: okBackup,
			}
			reg := NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json"))
			nonceStr := "pre-" + string(rune('a'+i))
			in := mkInputs(nonceStr, reg)
			tc.setup(sm, &in)

			if _, err := sm.Run(pub, in); err == nil {
				t.Fatalf("%s: expected fail-closed error, got nil", tc.name)
			}
			if spy.startCalls.Load() != 0 {
				t.Fatalf("%s: TEMP-START should not run (startCalls=%d)", tc.name, spy.startCalls.Load())
			}
			if in.Registry != nil {
				has, hErr := in.Registry.Has(nonceStr)
				if hErr != nil {
					t.Fatalf("%s: Has err=%v", tc.name, hErr)
				}
				if has {
					t.Fatalf("%s: failed pre-check must NOT consume nonce", tc.name)
				}
			}
		})
	}
}

type failingStopRunner struct {
	state      map[string]string
	failStopOn string
	psCalls    int
	stopCalls  []string
}

func (r *failingStopRunner) PS(string) (map[string]string, error) {
	r.psCalls++
	cp := make(map[string]string, len(r.state))
	for k, v := range r.state {
		cp[k] = v
	}
	return cp, nil
}
func (r *failingStopRunner) Stop(_ string, services []string) error {
	for _, s := range services {
		r.stopCalls = append(r.stopCalls, s)
		if s == r.failStopOn {
			return errors.New("stop failed for " + s)
		}
		r.state[s] = "stopped"
	}
	return nil
}
func (r *failingStopRunner) Start(_ string, services []string) error {
	for _, s := range services {
		r.state[s] = "running"
	}
	return nil
}

func TestSMSteadyStopAggregatesAllFailuresAndUsesEntryPS(t *testing.T) {
	pub, priv := mkaKey(t)
	runner := &failingStopRunner{
		state:      map[string]string{"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped"},
		failStopOn: "urmaild",
	}
	entry := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},
		ReadOnly:       func() bool { return false },
		HasOpLock:      func() bool { return true },
		Log:            &ControlLog{},
	}
	sm := &ReleaseStateMachine{
		Entry:        entry,
		Runner:       runner,
		Now:          time.Now,
		Healthz:      func() (string, error) { return "ok", nil },
		IMAPProbe:    func() (string, error) { return "ok", nil },
		SMTPProbe:    func() (string, error) { return "", errors.New("smtp probe boom") },
		LookupBackup: func(context.Context, int64) (string, string, error) { return "success", "uploaded", nil },
	}

	now := time.Now()
	r := mkaReceipt(now, 7, "cand-a")
	manifest := []byte("agg-manifest")
	r.ManifestSHA256 = sha256Hex(manifest)
	r.ManifestBytes = int64(len(manifest))
	mj, sig, _ := SignReceipt(priv, r)
	inputs := ReleaseInputs{
		ReceiptJSON: mj, SigHex: sig, PubKey: pub,
		Generation: 7, Candidate: "cand-a",
		ManifestOnDisk: manifest, ManifestExist: true,
		Registry:               NewConsumptionRegistry(filepath.Join(t.TempDir(), "consumption.json")),
		ExpectedSourceIdentity: "host-synth/db-synth",
		OpLockFingerprint:      "diag-lock-fp",
		TempStartApproved:      []string{"urmaild", "postfix", "dovecot"},
	}

	res, err := sm.Run(pub, inputs)
	if err == nil {
		t.Fatal("expected error from steadyStop")
	}
	if res.State != StateSteadyStop {
		t.Fatalf("state = %s, want STEADY-STOP", res.State)
	}
	// All 3 started services must have been attempted even though urmaild failed first.
	if len(runner.stopCalls) != 3 {
		t.Fatalf("stopCalls = %v, want all 3 services attempted", runner.stopCalls)
	}
	if runner.state["postfix"] != "stopped" || runner.state["dovecot"] != "stopped" {
		t.Fatalf("remaining writers not stopped: %+v", runner.state)
	}
	if !strings.Contains(err.Error(), "smtp probe boom") || !strings.Contains(err.Error(), "steady-stop urmaild") {
		t.Fatalf("aggregated error missing cause or steady-stop detail: %v", err)
	}
	// Verify Entry.PS() was used (ControlLog records "ps => ...").
	psLogged := false
	for _, ev := range entry.Log.Events {
		if strings.HasPrefix(ev, "ps =>") {
			psLogged = true
			break
		}
	}
	if !psLogged {
		t.Fatal("steadyStop must query state through sm.Entry.PS() so ControlLog records ps")
	}
}

func TestSMNilEntryFailClosed(t *testing.T) {
	pub, _ := mkaKey(t)
	sm := &ReleaseStateMachine{}
	if _, err := sm.Run(pub, ReleaseInputs{}); err == nil {
		t.Fatal("nil Entry must fail-closed without panic")
	}
}
