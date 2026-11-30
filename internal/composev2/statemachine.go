package composev2

// Five-state release state machine (contract r3 R2):
//   HOLD → PRESTART-VERIFY → TEMP-START → PROBE → RELEASE-COMMIT
//                                             ↘ FAIL → STEADY-STOP
//
// Fail-closed invariants (r3 R2/R3 + PM 0b05876e):
//   - PRESTART-VERIFY consumes the signed receipt through VerifyReceipt +
//     ConsumeReceiptChecks + the atomic ConsumptionRegistry (replay / clock
//     skew / registry unreadable / manifest drift → fail-closed);
//   - TEMP-START starts ONLY the per-round approved list through the
//     ControlEntry (which re-enforces per-round authorization — double
//     defense); every started service lands in the started-set;
//   - any probe failure/timeout → FAIL → STEADY-STOP: every started service
//     is stopped and individually confirmed stopped; hold restored; non-zero
//     exit + full transcript;
//   - RELEASE-COMMIT seals a release receipt (probe digests + started-set)
//     only when every probe is green.
//
// Synthetic faces (route (b) local-offline): SMTP/IMAP probes are function
// seams — tests inject synthetic responders; production implementations over
// real connections are deferred until the authorized window (matrix R2-4 [L]).
import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SMState is one release state-machine state.
type SMState string

// Release state-machine states, in lifecycle order.
const (
	StateHold           SMState = "HOLD"
	StatePrestartVerify SMState = "PRESTART-VERIFY"
	StateTempStart      SMState = "TEMP-START"
	StateProbe          SMState = "PROBE"
	StateReleaseCommit  SMState = "RELEASE-COMMIT"
	StateSteadyStop     SMState = "STEADY-STOP"
)

// SMTPProbeFunc performs the SMTP probe and returns its transcript summary.
// Implementations are synthetic in tests; real implementations stay [L].
type SMTPProbeFunc func() (string, error) // EHLO/MAIL/RCPT 拒收探针后 QUIT transcript
// IMAPProbeFunc performs the IMAP probe and returns its transcript summary.
type IMAPProbeFunc func() (string, error) // LOGIN/SELECT INBOX/STATUS transcript
// HealthzProbeFunc performs one healthz probe.
type HealthzProbeFunc func() (string, error)

// ProbeDigest summarizes one probe into the transcript (digest only —
// r3 R2: sessions/logs never hold credentials).
type ProbeDigest struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Digest string `json:"digest"`
	Err    string `json:"err,omitempty"`
}

// Transcript is the append-only per-round evidence trail.
type Transcript struct {
	Events []string `json:"events"`
}

// Add appends one formatted evidence event to the transcript.
func (t *Transcript) Add(format string, args ...any) {
	t.Events = append(t.Events, fmt.Sprintf(format, args...))
}

// Marshal renders the transcript as indented JSON for evidence bundles.
func (t *Transcript) Marshal() []byte {
	b, _ := json.MarshalIndent(t, "", "  ")
	return b
}

// ReleaseInputs carries the frozen per-round material for PRESTART-VERIFY.
type ReleaseInputs struct {
	ReceiptJSON            []byte // signed receipt bytes (exact)
	SigHex                 []byte // detached signature
	PubKey                 ed25519.PublicKey
	Generation             uint64
	Candidate              string
	ManifestOnDisk         []byte // actual manifest bytes (full-byte recomputation)
	ManifestExist          bool
	TempStartApproved      []string             // 本轮 TEMP-START 精确授权清单（逐服务）
	Registry               *ConsumptionRegistry // nil = fail-closed
	ExpectedSourceIdentity string               // r2: 绑定源身份
	OpLockFingerprint      string               // r2: 操作锁指纹（空即拒）
}

// ReleaseResult is the terminal outcome of one attempt.
type ReleaseResult struct {
	State        SMState
	StartedSet   []string
	ProbeDigests []ProbeDigest
	ReleaseNote  string
	Err          error
}

// ReleaseStateMachine drives one release attempt against the restricted
// control entry.
type ReleaseStateMachine struct {
	Entry        *ControlEntry
	Runner       Runner // ps/stop seam for stopped-state confirmation
	Generation   uint64
	Candidate    string
	Now          func() time.Time
	Healthz      HealthzProbeFunc
	IMAPProbe    IMAPProbeFunc
	SMTPProbe    SMTPProbeFunc
	LookupBackup func(ctx context.Context, backupRunID int64) (backupState string, offsiteState string, err error)
	Transcript   Transcript
}

func (sm *ReleaseStateMachine) now() time.Time {
	if sm.Now != nil {
		return sm.Now()
	}
	return time.Now()
}

// Run drives the full five-state attempt.
func (sm *ReleaseStateMachine) Run(pub ed25519.PublicKey, inputs ReleaseInputs) (ReleaseResult, error) {
	var res ReleaseResult
	defer func() {
		if sm.Entry != nil {
			sm.Entry.TempStartAllowed = nil
		}
	}()
	if sm.Entry == nil {
		res.Err = errors.New("ReleaseStateMachine: Entry nil (fail-closed)")
		return res, res.Err
	}
	now := sm.now()
	ctx2 := context.Background()

	// ---- HOLD → PRESTART-VERIFY ----
	res.State = StatePrestartVerify
	sm.Transcript.Add("PRESTART-VERIFY: consuming signed preflight receipt (generation=%d candidate=%s)", inputs.Generation, inputs.Candidate)

	// R3.2/R3.3: verify signature + freshness over the exact bytes.
	r, err := VerifyReceipt(pub, inputs.ReceiptJSON, inputs.SigHex, now)
	if err != nil {
		res.Err = err
		sm.Transcript.Add("PRESTART-VERIFY REJECT: %v", err)
		return res, fmt.Errorf("prestart-verify: %w", err)
	}
	// R3.3: generation/candidate binding.
	if r.Generation != inputs.Generation {
		res.Err = fmt.Errorf("%w: receipt=%d want=%d", ErrGenerationMatch, r.Generation, inputs.Generation)
		sm.Transcript.Add("PRESTART-VERIFY REJECT: %v", res.Err)
		return res, res.Err
	}
	if inputs.Candidate != "" && r.Candidate != inputs.Candidate {
		res.Err = fmt.Errorf("%w: receipt=%s want=%s", ErrGenerationMatch, r.Candidate, inputs.Candidate)
		sm.Transcript.Add("PRESTART-VERIFY REJECT: %v", res.Err)
		return res, res.Err
	}
	// R3.3: full-byte manifest recomputation（无最小头部读降级路径）.
	if err := ConsumeReceiptChecks(r, inputs.Generation, map[string]bool{}, inputs.ManifestOnDisk, inputs.ManifestExist); err != nil {
		res.Err = err
		sm.Transcript.Add("PRESTART-VERIFY REJECT: %v", err)
		return res, err
	}
	// R3.3: registry non-nil check before pre-checks.
	if inputs.Registry == nil {
		res.Err = errors.New("PRESTART-VERIFY: registry nil (fail-closed)")
		return res, res.Err
	}
	// R3-3/R3-4: LookupBackup BEFORE consuming nonce so failed pre-checks do not burn nonce.
	if sm.LookupBackup == nil {
		res.Err = errors.New("LookupBackup nil (fail-closed)")
		return res, res.Err
	}
	bs, offsite, lbErr := sm.LookupBackup(ctx2, r.BackupRunID)
	if lbErr != nil {
		res.Err = fmt.Errorf("LookupBackup: %w", lbErr)
		return res, res.Err
	}
	if bs != "success" || offsite != "uploaded" {
		res.Err = fmt.Errorf("backup %s/%s (want success+uploaded)", bs, offsite)
		return res, res.Err
	}
	// ExpectedSourceIdentity: empty or mismatch both fail-closed.
	if inputs.ExpectedSourceIdentity == "" || r.SourceIdentity == "" || r.SourceIdentity != inputs.ExpectedSourceIdentity {
		res.Err = fmt.Errorf("source identity mismatch or empty: receipt=%q want=%q", r.SourceIdentity, inputs.ExpectedSourceIdentity)
		return res, res.Err
	}
	// OpLockFingerprint 空即拒
	if inputs.OpLockFingerprint == "" {
		res.Err = errors.New("OpLockFingerprint empty (fail-closed)")
		return res, res.Err
	}
	// Probes must be non-nil BEFORE Consume and BEFORE TEMP-START.
	if sm.Healthz == nil || sm.IMAPProbe == nil || sm.SMTPProbe == nil {
		res.Err = errors.New("probe nil (fail-closed)")
		return res, res.Err
	}
	// All pre-checks passed: atomically consume nonce and persist OpLockFingerprint.
	if err := inputs.Registry.Consume(ConsumptionRecord{
		Nonce:             r.Nonce,
		Generation:        r.Generation,
		Candidate:         r.Candidate,
		SourceIdentity:    r.SourceIdentity,
		BackupRunID:       r.BackupRunID,
		OpLockFingerprint: inputs.OpLockFingerprint,
	}); err != nil {
		res.Err = err
		sm.Transcript.Add("PRESTART-VERIFY REJECT (registry): %v", err)
		return res, err
	}
	sm.Transcript.Add("PRESTART-VERIFY: receipt consumed (nonce=%s)", r.Nonce)
	sm.Transcript.Add("PRESTART-VERIFY OK")

	// ---- TEMP-START ----
	res.State = StateTempStart
	// 每轮 TEMP-START 精确授权清单——状态机是唯一合法来源（r3 R4.3）；
	// ControlEntry 再次逐服务校验（双重防线：同锁不替代每轮授权）。
	approved := map[string]bool{}
	for _, svc := range inputs.TempStartApproved {
		approved[svc] = true
	}
	sm.Entry.HoldActive = func() bool { return true }
	sm.Entry.TempStartAllowed = func(services []string) bool {
		if len(services) == 0 {
			return false
		}
		for _, s := range services {
			if !approved[strings.TrimSpace(s)] {
				return false
			}
		}
		return true
	}
	for _, svc := range inputs.TempStartApproved {
		if err := sm.Entry.Start([]string{svc}); err != nil {
			res.Err = fmt.Errorf("temp-start %s: %w", svc, err)
			sm.Transcript.Add("TEMP-START FAIL: %v", err)
			sm.steadyStop(&res, res.Err)
			return res, res.Err
		}
		res.StartedSet = append(res.StartedSet, svc)
		sm.Transcript.Add("TEMP-START started: %s", svc)
	}
	sm.Transcript.Add("TEMP-START OK started-set=%v", res.StartedSet)

	// ---- PROBE ----
	res.State = StateProbe
	// ①healthz 快速存活门（非验收——PASS 必须 IMAP+SMTP 真协议双绿）
	{
		out, hErr := sm.Healthz()
		res.ProbeDigests = append(res.ProbeDigests, ProbeDigest{Name: "healthz", OK: hErr == nil, Digest: digestOf(out), Err: errStr(hErr)})
		if hErr != nil {
			res.Err = fmt.Errorf("probe healthz: %w", hErr)
			sm.Transcript.Add("PROBE healthz FAIL: %v", hErr)
			sm.steadyStop(&res, res.Err)
			return res, res.Err
		}
	}
	// ②IMAP 真协议形态（合成桩）：响应原文摘要入 transcript
	{
		out, pErr := sm.IMAPProbe()
		ok := pErr == nil
		res.ProbeDigests = append(res.ProbeDigests, ProbeDigest{Name: "imap", OK: ok, Digest: digestOf(out), Err: errStr(pErr)})
		if !ok {
			res.Err = fmt.Errorf("probe imap: %w", pErr)
			sm.Transcript.Add("PROBE imap FAIL: %v", pErr)
			sm.steadyStop(&res, res.Err)
			return res, res.Err
		}
		sm.Transcript.Add("PROBE imap digest=%s", digestOf(out))
	}
	// ③SMTP 真协议形态（合成桩）：EHLO/MAIL/RCPT 拒收探针后 QUIT——不下发真实投递
	{
		out, pErr := sm.SMTPProbe()
		ok := pErr == nil
		res.ProbeDigests = append(res.ProbeDigests, ProbeDigest{Name: "smtp", OK: ok, Digest: digestOf(out), Err: errStr(pErr)})
		if !ok {
			res.Err = fmt.Errorf("probe smtp: %w", pErr)
			sm.Transcript.Add("PROBE smtp FAIL: %v", pErr)
			sm.steadyStop(&res, res.Err)
			return res, res.Err
		}
		sm.Transcript.Add("PROBE smtp digest=%s", digestOf(out))
	}
	sm.Transcript.Add("PROBE OK（全探针绿）")

	// ---- RELEASE-COMMIT ----
	res.State = StateReleaseCommit
	res.ReleaseNote = fmt.Sprintf("released generation=%d candidate=%s started-set=%v probes=imap+smtp+healthz", inputs.Generation, inputs.Candidate, res.StartedSet)
	sm.Transcript.Add("RELEASE-COMMIT: %s", res.ReleaseNote)
	return res, nil
}

// steadyStop implements FAIL → STEADY-STOP: stop every started service and
// individually confirm stopped via sm.Entry.PS(); aggregates all stop/confirm
// failures so no started writer is left running; hold restored/kept.
func (sm *ReleaseStateMachine) steadyStop(res *ReleaseResult, cause error) {
	res.State = StateSteadyStop
	sm.Transcript.Add("STEADY-STOP: stopping started-set %v (逐服务确认 stopped)", res.StartedSet)
	var errs []error
	for _, svc := range res.StartedSet {
		if err := sm.Entry.Stop([]string{svc}); err != nil {
			sm.Transcript.Add("STEADY-STOP stop %s FAIL: %v（FAIL-PLUS 升级）", svc, err)
			errs = append(errs, fmt.Errorf("steady-stop %s: %w", svc, err))
			continue
		}
		st, err := sm.Entry.PS()
		if err != nil || st[svc] != "stopped" {
			sm.Transcript.Add("STEADY-STOP confirm %s FAIL (state=%v err=%v)", svc, st[svc], err)
			errs = append(errs, fmt.Errorf("steady-stop %s not confirmed stopped (state=%v err=%w)", svc, st[svc], err))
			continue
		}
		sm.Transcript.Add("STEADY-STOP %s confirmed stopped", svc)
	}
	sm.Transcript.Add("STEADY-STOP hold restored/kept（不裸清 hold）")
	if len(errs) > 0 {
		res.Err = fmt.Errorf("%w; %w", cause, errors.Join(errs...))
		return
	}
	res.Err = cause
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
