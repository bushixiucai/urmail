// Package composev2 implements the offline Compose v2 control library:
// config scan, lock credential, issuance, heartbeat/watchdog, release state
// machine and the three probe seams.
package composev2

// Unified test-reachable wiring entry (PM r2 corrective item: trace watcher,
// by-ID lookup, issuance and the three probes FROM their definitions TO one
// assembly entry that tests can reach). This is the LIBRARY-level assembly:
// it binds the real components — compose Runner, SQLBackupLookup, receipt
// signer, NewSMTPProbe/NewIMAPProbe/NewHealthzProbe, StallWatchdog, Watcher —
// into one bundle a single test can drive end-to-end. HOST-level assembly (a
// production binary entrypoint wiring these against real hosts) is OUT OF
// SCOPE of this offline package and stays [L] NOT_EXECUTED — the components
// here are wired and test-reachable, not host-connected.

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var (
	// ErrProjectIdentityMismatch refuses assembly on identity mismatch.
	ErrProjectIdentityMismatch = errors.New("composev2 assembly: project identity mismatch")
	// ErrRunnerUnwired refuses assembly without a runner seam.
	ErrRunnerUnwired = errors.New("composev2 assembly: runner unwired")
	// ErrLedgerUnwired refuses assembly without a backup ledger query.
	ErrLedgerUnwired = errors.New("composev2 assembly: backup ledger unwired")
	// ErrProbeTargetMissing refuses assembly with incomplete probe targets.
	ErrProbeTargetMissing = errors.New("composev2 assembly: probe targets incomplete")
)

// ProbeSet carries the three real probes bound to concrete targets.
type ProbeSet struct {
	Healthz HealthzProbeFunc
	IMAP    IMAPProbeFunc
	SMTP    SMTPProbeFunc
}

// WiringBundle is the assembled unit: one entry, one state machine, one
// watcher, all sharing the same sidecar, lock credential, ledger lookup and
// probes.
type WiringBundle struct {
	Entry    *ControlEntry
	SM       *ReleaseStateMachine
	Watcher  *Watcher
	Lookup   BackupStateQuery
	Signer   ReceiptSigner // nil = issuance refused (production default)
	ProbeSet ProbeSet
}

// SignerOK reports whether issuance can proceed (fail-closed gate).
func (b *WiringBundle) SignerOK() bool { return b != nil && b.Signer != nil }

// WiringInputs is the assembly input. Every field is an explicit, validated
// injection point (targets/addresses/paths) — no implicit host discovery.
type WiringInputs struct {
	// Project/AllowedProject/Writers: fixed compose project identity.
	Project        string
	AllowedProject string
	Writers        []string
	StayOnline     []string
	TempApproved   []string

	// SidecarDir: heartbeat/hold/temp-start/consumption state.
	SidecarDir string
	Generation uint64

	// LockWitness: continuous-hold write credential (AcquireOpLock or
	// BindOpLockWitness). nil = fail-closed (no credential possible).
	LockWitness func() bool

	// Runner: compose execution seam (test stubs here; the real exec runner
	// is reachable only through the CLI's refusing-executor boundary or an
	// approved window).
	Runner Runner

	// Ledger: by-ID backup state query (SQLBackupLookup over a real ledger).
	Ledger SQLQuerier

	// Probe targets (loopback fixtures in tests).
	SMTPAddr      string
	MailFrom      string
	RefuseRcpt    string
	IMAPAddr      string
	IMAPUser      string
	IMAPPass      string
	IMAPUseTLS    bool
	HealthzURL    string
	HealthzClient *http.Client
	ProbeTimeout  time.Duration

	// Signer: receipt signer (nil = fail-closed issuance; production key
	// supply pending approval).
	Signer ReceiptSigner

	// Watcher interval (default DefaultWatcherInterval).
	WatchInterval time.Duration
}

// AssembleReleaseWiring binds ALL components into one bundle. The assembly
// validates the identity triple (project mismatch → refuse) and leaves the
// signer fail-closed when unapproved.
func AssembleReleaseWiring(in WiringInputs) (*WiringBundle, error) {
	if in.AllowedProject == "" || in.Project != in.AllowedProject {
		return nil, ErrProjectIdentityMismatch
	}
	if in.LockWitness == nil {
		return nil, ErrNoOpLock
	}
	if in.Runner == nil {
		return nil, ErrRunnerUnwired
	}
	if in.Ledger == nil {
		return nil, ErrLedgerUnwired
	}
	if in.SMTPAddr == "" || in.IMAPAddr == "" || in.HealthzURL == "" {
		return nil, ErrProbeTargetMissing
	}

	lookup := SQLBackupLookup(in.Ledger)
	probeTimeout := in.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = 5 * time.Second
	}
	probes := ProbeSet{
		Healthz: NewHealthzProbe(in.HealthzURL, in.HealthzClient),
		IMAP: NewIMAPProbe(IMAPProbeTarget{
			Addr: in.IMAPAddr, Username: in.IMAPUser, Password: in.IMAPPass,
			UseTLS: in.IMAPUseTLS, DialTimeout: probeTimeout, OverallTime: 3 * probeTimeout,
		}),
		SMTP: NewSMTPProbe(SMTPProbeTarget{
			Addr: in.SMTPAddr, MailFrom: in.MailFrom, RefuseRcpt: in.RefuseRcpt,
			DialTimeout: probeTimeout, OverallTime: 3 * probeTimeout,
		}),
	}

	entry := &ControlEntry{
		Runner:           in.Runner,
		Project:          in.Project,
		AllowedProject:   in.AllowedProject,
		Writers:          in.Writers,
		ReadOnly:         EvidenceCredentials{SidecarDir: in.SidecarDir}.ReadOnly(),
		HasOpLock:        in.LockWitness,
		HoldActive:       EvidenceCredentials{SidecarDir: in.SidecarDir}.HoldActive(),
		TempStartAllowed: NewSidecarTempStartSource(in.SidecarDir, in.Generation).Allowed,
		Log:              &ControlLog{},
	}
	sm := &ReleaseStateMachine{
		Entry:        entry,
		Runner:       in.Runner,
		Generation:   in.Generation,
		Healthz:      probes.Healthz,
		IMAPProbe:    probes.IMAP,
		SMTPProbe:    probes.SMTP,
		LookupBackup: func(ctx context.Context, id int64) (string, string, error) { return lookup(ctx, id) },
	}
	watcher := &Watcher{
		Entry:             entry,
		SidecarDir:        in.SidecarDir,
		Interval:          in.WatchInterval,
		HoldSrc:           EvidenceCredentials{SidecarDir: in.SidecarDir}.HoldActive(),
		StayOnline:        in.StayOnline,
		TempApproved:      in.TempApproved,
		OpLockFingerprint: OpLockFingerprint(in.AllowedProject),
	}
	return &WiringBundle{
		Entry:    entry,
		SM:       sm,
		Watcher:  watcher,
		Lookup:   lookup,
		Signer:   in.Signer,
		ProbeSet: probes,
	}, nil
}
