package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bushixiucai/urmail/internal/composev2"
	"github.com/bushixiucai/urmail/internal/maintenance"
)

type unwiredComposeRunner struct{}

func (unwiredComposeRunner) PS(string) (map[string]string, error) {
	return nil, errors.New("compose-control: runner not wired in local-offline mode")
}
func (unwiredComposeRunner) Stop(string, []string) error {
	return errors.New("compose-control: runner not wired in local-offline mode")
}
func (unwiredComposeRunner) Start(string, []string) error {
	return errors.New("compose-control: runner not wired in local-offline mode")
}

// activeComposeControlRunner is the injectable Runner seam for R4.2.
// It is ONLY consulted in the explicit synthetic-injection mode; the
// evidence path assembles a ConstrainedExecRunner (or stays unwired).
var activeComposeControlRunner composev2.Runner = unwiredComposeRunner{}

// errSyntheticInjectionGated refuses caller-asserted credential flags unless
// the explicit synthetic-injection gate is open (tests only).
var errSyntheticInjectionGated = errors.New("compose-control: caller-asserted credential flags require --allow-synthetic-injections (evidence mode is active)")

type composeControlOptions struct {
	Project           string
	AllowedProject    string
	Verb              string
	Services          []string
	LockHeld          bool
	ReadOnly          bool
	HoldActive        bool
	TempStartApproved []string
	JSON              bool
	// Evidence-mode assembly (wiring items 1–3, 7):
	ComposeDir     string
	SidecarDir     string
	Generation     uint64
	AllowSynthetic bool
}

type composeControlResult struct {
	Project  string            `json:"project"`
	Verb     string            `json:"verb"`
	Services []string          `json:"services,omitempty"`
	States   map[string]string `json:"states,omitempty"`
	Log      []string          `json:"log"`
}

func runUpgradeComposeControl(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("compose-control", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", composev2.SyntheticProject, "compose project name")
	verb := fs.String("verb", "", "restricted verb: ps|stop|start")
	servicesRaw := fs.String("services", "", "comma-separated whitelisted writer services")
	lockHeld := fs.Bool("lock-held", false, "SYNTHETIC ONLY: caller holds the operation lock credential")
	readOnly := fs.Bool("read-only", false, "SYNTHETIC ONLY: hold-watch heartbeat stalled (read-only mode)")
	holdActive := fs.Bool("hold-active", false, "SYNTHETIC ONLY: hold fence active")
	tempApprovedRaw := fs.String("temp-start-approved", "", "SYNTHETIC ONLY: comma-separated per-round TEMP-START approved services")
	jsonOut := fs.Bool("json", false, "emit JSON output")
	composeDir := fs.String("compose-dir", "", "evidence mode: compose project directory (wires the constrained exec runner; scan-gated)")
	sidecarDir := fs.String("sidecar-dir", "", "evidence mode: hold sidecar directory (required for write verbs)")
	generation := fs.Uint64("generation", 0, "evidence mode: expected TEMP-START round generation")
	allowSynthetic := fs.Bool("allow-synthetic-injections", false, "open the synthetic-injection gate (tests only; production evidence mode is the default)")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("compose-control: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional args %v", composev2.ErrUnsupportedVerb, fs.Args())
	}

	opts := composeControlOptions{
		Project:           strings.TrimSpace(*project),
		AllowedProject:    composev2.SyntheticProject,
		Verb:              strings.TrimSpace(*verb),
		Services:          splitCSV(*servicesRaw),
		LockHeld:          *lockHeld,
		ReadOnly:          *readOnly,
		HoldActive:        *holdActive,
		TempStartApproved: splitCSV(*tempApprovedRaw),
		JSON:              *jsonOut,
		ComposeDir:        strings.TrimSpace(*composeDir),
		SidecarDir:        strings.TrimSpace(*sidecarDir),
		Generation:        *generation,
		AllowSynthetic:    *allowSynthetic,
	}

	// P1 fix: the default-built CLI can NEVER execute real Docker — even
	// with every path supplied, the only reachable executor refuses (the
	// real adaptation path is verified via test injection only; no
	// non-test opt-out exists).
	res, err := assembleAndDispatchComposeControl(opts, composev2.UnapprovedExecutor{})
	if err != nil {
		return err
	}
	if opts.JSON {
		b, mErr := json.MarshalIndent(res, "", "  ")
		if mErr != nil {
			return mErr
		}
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("compose-control %s project=%s\n", res.Verb, res.Project)
	return nil
}

// assembleAndDispatchComposeControl is the CLI path: evidence (default) or
// gated-synthetic assembly, then verb dispatch.
func assembleAndDispatchComposeControl(opts composeControlOptions, exec composev2.ComposeExecutor) (*composeControlResult, error) {
	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		return nil, err
	}
	if release != nil {
		defer func() { _ = release() }()
	}
	return dispatchComposeControl(opts, entry)
}

// assembleComposeControl wires the control entry credentials and the compose
// runner from evidence (default) or — ONLY with AllowSynthetic — from the
// caller-asserted flags (QA §5 受控注入态). Evidence mode: real lock-holding
// probe, real watchdog, hold sidecar, per-round TEMP-START file; the runner
// is a scan-gated ConstrainedExecRunner when ComposeDir is provided and the
// unwired fail-closed runner otherwise. Returns before ANY runner execution.
// assembleComposeControl returns the entry plus the lock-credential release
// handle (func() error; nil in synthetic mode; non-nil in evidence mode — the CALLER owns
// the lifecycle and must release after dispatch completes).
func assembleComposeControl(opts composeControlOptions, exec composev2.ComposeExecutor) (*composev2.ControlEntry, func() error, error) {
	writers := splitCSV(composev2.SyntheticWriters)

	if !opts.AllowSynthetic {
		// Evidence mode: caller-asserted credential flags are refused.
		if opts.LockHeld || opts.ReadOnly || opts.HoldActive || len(opts.TempStartApproved) > 0 {
			return nil, nil, errSyntheticInjectionGated
		}
		// Write verbs need a knowable hold/temp-start state (fail-closed).
		if (opts.Verb == "stop" || opts.Verb == "start") && opts.SidecarDir == "" {
			return nil, nil, fmt.Errorf("%w: --sidecar-dir required for %s in evidence mode", composev2.ErrSidecarRequired, opts.Verb)
		}
		lockPath := filepath.Join(currentMaintenanceRoot(), maintenance.DefaultLockName)
		log := &composev2.ControlLog{}
		// Observation only: whether anyone (not necessarily this caller)
		// holds the lock — recorded for transcripts, NEVER used to authorize.
		log.Add("lock observation held-by-anyone=%v (observation only, not an authorization)", composev2.LockHeldObservation(lockPath))

		// Runner assembly: scan-gated exec runner or unwired default. The
		// verified compose.yaml is pinned via --file (absolute) so the
		// executed config IS the scanned one.
		var runner composev2.Runner
		if opts.ComposeDir != "" {
			cfgPath := filepath.Join(opts.ComposeDir, "compose.yaml")
			data, err := os.ReadFile(filepath.Clean(cfgPath))
			if err != nil {
				return nil, nil, fmt.Errorf("compose-control: read compose config: %w", err)
			}
			scan, err := composev2.ScanComposeConfigForWriters(data, writers)
			if err != nil {
				return nil, nil, fmt.Errorf("compose-control: config scan refused: %w", err)
			}
			if !scan.OK() {
				return nil, nil, fmt.Errorf("compose-control: config scan violations: %v", scan.Violations)
			}
			absCfg, absErr := filepath.Abs(cfgPath)
			if absErr != nil {
				return nil, nil, fmt.Errorf("compose-control: pin compose file: %w", absErr)
			}
			runner = &composev2.ConstrainedExecRunner{
				Project:     opts.AllowedProject,
				ComposeDir:  opts.ComposeDir,
				ComposeFile: absCfg,
				Exec:        exec,
			}
		} else {
			runner = unwiredComposeRunner{}
		}

		// Write credential = THIS caller continuously holding the operation
		// lock (P1 fix: held-by-someone is observation, not authorization).
		creds := composev2.EvidenceCredentials{
			LockPath:   lockPath,
			SidecarDir: opts.SidecarDir,
			Generation: opts.Generation,
		}
		hasOpLock, release, lockErr := creds.AcquireOpLock()
		if lockErr != nil {
			// No credential for this caller: every verb rejects at the entry
			// gate (ErrNoOpLock); the refusal reason stays in the error and
			// the observation line above records the lock state.
			log.Add("lock credential acquire FAILED: %v", lockErr)
			hasOpLock = func() bool { return false }
			release = nil
		}
		entry := &composev2.ControlEntry{
			Runner:           runner,
			Project:          opts.Project,
			AllowedProject:   opts.AllowedProject,
			Writers:          writers,
			ReadOnly:         creds.ReadOnly(),
			HasOpLock:        hasOpLock,
			HoldActive:       creds.HoldActive(),
			TempStartAllowed: creds.TempStartAllowed(),
			Log:              log,
		}
		return entry, release, nil
	}

	// Synthetic-injection mode (tests only).
	log := &composev2.ControlLog{}
	approved := make(map[string]bool, len(opts.TempStartApproved))
	for _, s := range opts.TempStartApproved {
		approved[s] = true
	}
	entry := &composev2.ControlEntry{
		Runner:         activeComposeControlRunner,
		Project:        opts.Project,
		AllowedProject: opts.AllowedProject,
		Writers:        writers,
		ReadOnly:       func() bool { return opts.ReadOnly },
		HasOpLock:      func() bool { return opts.LockHeld },
		HoldActive:     func() bool { return opts.HoldActive },
		TempStartAllowed: func(services []string) bool {
			if len(services) == 0 {
				return false
			}
			for _, s := range services {
				if !approved[strings.TrimSpace(s)] {
					return false
				}
			}
			return true
		},
		Log: log,
	}
	return entry, nil, nil
}

// executeComposeControl is the injected test seam: flag-driven entry over
// the provided runner (library level; no evidence assembly).
func executeComposeControl(opts composeControlOptions, runner composev2.Runner) (*composeControlResult, error) {
	if runner == nil {
		return nil, errors.New("compose-control: runner nil")
	}
	log := &composev2.ControlLog{}
	approved := make(map[string]bool, len(opts.TempStartApproved))
	for _, s := range opts.TempStartApproved {
		approved[s] = true
	}
	entry := &composev2.ControlEntry{
		Runner:         runner,
		Project:        opts.Project,
		AllowedProject: opts.AllowedProject,
		Writers:        splitCSV(composev2.SyntheticWriters),
		ReadOnly:       func() bool { return opts.ReadOnly },
		HasOpLock:      func() bool { return opts.LockHeld },
		HoldActive:     func() bool { return opts.HoldActive },
		TempStartAllowed: func(services []string) bool {
			if len(services) == 0 {
				return false
			}
			for _, s := range services {
				if !approved[strings.TrimSpace(s)] {
					return false
				}
			}
			return true
		},
		Log: log,
	}
	return dispatchComposeControl(opts, entry)
}

// dispatchComposeControl runs the restricted verb set against a built entry.
func dispatchComposeControl(opts composeControlOptions, entry *composev2.ControlEntry) (*composeControlResult, error) {
	res := &composeControlResult{
		Project:  opts.Project,
		Verb:     opts.Verb,
		Services: opts.Services,
	}
	switch opts.Verb {
	case "ps":
		st, err := entry.PS()
		res.Log = append([]string(nil), entry.Log.Events...)
		if err != nil {
			return res, err
		}
		res.States = st
		return res, nil
	case "stop":
		if len(opts.Services) == 0 {
			res.Log = append([]string(nil), entry.Log.Events...)
			return res, errors.New("compose-control stop: --services required")
		}
		err := entry.Stop(opts.Services)
		res.Log = append([]string(nil), entry.Log.Events...)
		return res, err
	case "start":
		if len(opts.Services) == 0 {
			res.Log = append([]string(nil), entry.Log.Events...)
			return res, errors.New("compose-control start: --services required")
		}
		err := entry.Start(opts.Services)
		res.Log = append([]string(nil), entry.Log.Events...)
		return res, err
	default:
		entry.Log.Add("verb REJECTED %q: %v", opts.Verb, composev2.ErrUnsupportedVerb)
		res.Log = append([]string(nil), entry.Log.Events...)
		return res, fmt.Errorf("%w: %q", composev2.ErrUnsupportedVerb, opts.Verb)
	}
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
