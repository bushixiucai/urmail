package composev2

// Constrained compose execution runner (wiring item 1, CV2-R3-LIVE-WIRING-GAP
// §1 line 1). The production Runner over the docker compose CLI: argv is a
// FIXED template per verb — no passthrough, no shell, project locked at
// construction — and every actual execution goes through the injectable
// ComposeExecutor seam so tests run a recording fake and never touch real
// Docker. Without wiring (ComposeDir empty), callers keep the unwired
// fail-closed runner; this type is only constructed by explicit assembly.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrRunnerProjectMismatch is returned when a call targets a project other
// than the one the runner was constructed for (fail-closed, pre-exec).
var ErrRunnerProjectMismatch = errors.New("composev2 exec runner: project mismatch")

// ErrRunnerBadService rejects service names outside the compose charset —
// defense in depth under the ControlEntry whitelist.
var ErrRunnerBadService = errors.New("composev2 exec runner: service name outside compose charset")

// ErrComposeFileRequired fails closed when a command would run without the
// verified config file pinned (P1 fix: no scan → no execution).
var ErrComposeFileRequired = errors.New("composev2 exec runner: verified --file not pinned (fail-closed)")

// composeServiceNameRe bounds service names passed as argv elements.
var composeServiceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ComposeExecutor is the process-execution seam. The default implementation
// shells out via os/exec (no shell); tests inject a recording fake so no
// real Docker is ever invoked.
type ComposeExecutor interface {
	CombinedOutput(ctx context.Context, name string, args ...string) ([]byte, error)
}

// OSExecutor runs the real binary via os/exec. Production face only — it is
// NEVER reachable from default-built CLIs (see UnapprovedExecutor).
type OSExecutor struct{}

// ErrRealExecutionNotReachable is returned by UnapprovedExecutor for every
// invocation (P1 fix: default-built CLIs cannot execute real Docker even
// with every path supplied; no non-test opt-out may relax this).
var ErrRealExecutionNotReachable = errors.New("composev2: real compose execution is not reachable from local builds (requires the authorized on-site window)")

// UnapprovedExecutor refuses every execution. It is the ONLY executor the
// CLI assembly may pass in local builds; the real adaptation path is
// verified exclusively through test injection of recording fakes.
type UnapprovedExecutor struct{}

// CombinedOutput implements ComposeExecutor by refusing.
func (UnapprovedExecutor) CombinedOutput(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return nil, ErrRealExecutionNotReachable
}

// CombinedOutput implements ComposeExecutor with os/exec.
func (OSExecutor) CombinedOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- fixed template, no shell, args bounded by charset guard
	return cmd.CombinedOutput()
}

// ConstrainedExecRunner is the production compose v2 Runner. Fields are
// fixed at construction; verbs map to fixed argv templates.
type ConstrainedExecRunner struct {
	// Project is the locked compose project (fail-closed on any mismatch).
	Project string
	// ComposeDir is passed as --project-directory (empty = caller cwd).
	ComposeDir string
	// ComposeFile is the EXACT verified config file pinned into every
	// command via --file (P1 fix: the executed config must be the scanned
	// one — docker compose otherwise auto-loads compose.override.yaml
	// siblings that were never validated). Required and absolute.
	ComposeFile string
	// Bin defaults to "docker".
	Bin string
	// Exec defaults to OSExecutor. Tests MUST inject a fake here.
	Exec ComposeExecutor
}

func (r *ConstrainedExecRunner) executor() ComposeExecutor {
	if r.Exec != nil {
		return r.Exec
	}
	return OSExecutor{}
}

func (r *ConstrainedExecRunner) binary() string {
	if b := strings.TrimSpace(r.Bin); b != "" {
		return b
	}
	return "docker"
}

// baseArgs builds the fixed prefix: compose flags bound to the locked
// project. Called only after the project-mismatch guard.
func (r *ConstrainedExecRunner) baseArgs(project string) ([]string, error) {
	if strings.TrimSpace(r.Project) == "" {
		return nil, errors.New("composev2 exec runner: empty locked project")
	}
	if project != r.Project {
		return nil, fmt.Errorf("%w: got %q want %q", ErrRunnerProjectMismatch, project, r.Project)
	}
	args := []string{"compose", "--project-name", r.Project}
	// P1 fix: pin the verified config. Without an explicit --file, docker
	// compose would auto-load unvalidated override siblings next to it.
	f := strings.TrimSpace(r.ComposeFile)
	if f == "" {
		return nil, ErrComposeFileRequired
	}
	if !filepath.IsAbs(f) {
		return nil, fmt.Errorf("%w: %q is not absolute", ErrComposeFileRequired, f)
	}
	args = append(args, "--file", f)
	if d := strings.TrimSpace(r.ComposeDir); d != "" {
		args = append(args, "--project-directory", d)
	}
	return args, nil
}

func (r *ConstrainedExecRunner) checkServices(services []string) error {
	if len(services) == 0 {
		return errors.New("composev2 exec runner: no services requested")
	}
	for _, s := range services {
		if !composeServiceNameRe.MatchString(strings.TrimSpace(s)) {
			return fmt.Errorf("%w: %q", ErrRunnerBadService, s)
		}
	}
	return nil
}

// PS implements Runner: `docker compose --project-name P ps --format json --all`.
func (r *ConstrainedExecRunner) PS(project string) (map[string]string, error) {
	args, err := r.baseArgs(project)
	if err != nil {
		return nil, err
	}
	args = append(args, "ps", "--format", "json", "--all")
	out, execErr := r.executor().CombinedOutput(context.Background(), r.binary(), args...)
	if execErr != nil {
		return nil, fmt.Errorf("compose ps: %w: %s", execErr, strings.TrimSpace(string(out)))
	}
	states, parseErr := parseComposePSJSON(out)
	if parseErr != nil {
		return nil, fmt.Errorf("compose ps: %w", parseErr)
	}
	return states, nil
}

// composePSLine is one object of `docker compose ps --format json` output.
type composePSLine struct {
	Service string `json:"Service"`
	State   string `json:"State"`
}

func parseComposePSJSON(out []byte) (map[string]string, error) {
	states := map[string]string{}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	sawObject := false
	for dec.More() {
		var line composePSLine
		if err := dec.Decode(&line); err != nil {
			// docker compose emits one JSON object per line; a stream with
			// trailing junk must not be parsed leniently (fail-closed).
			return nil, fmt.Errorf("ps output not a JSON object stream: %v", err)
		}
		if strings.TrimSpace(line.Service) == "" || strings.TrimSpace(line.State) == "" {
			return nil, errors.New("ps output object missing Service or State")
		}
		states[line.Service] = line.State
		sawObject = true
	}
	if !sawObject {
		return nil, errors.New("ps output contained no objects")
	}
	return states, nil
}

// Stop implements Runner: `docker compose --project-name P stop <services…>`.
func (r *ConstrainedExecRunner) Stop(project string, services []string) error {
	if err := r.checkServices(services); err != nil {
		return err
	}
	args, err := r.baseArgs(project)
	if err != nil {
		return err
	}
	args = append(args, "stop")
	for _, s := range services {
		args = append(args, strings.TrimSpace(s))
	}
	out, execErr := r.executor().CombinedOutput(context.Background(), r.binary(), args...)
	if execErr != nil {
		return fmt.Errorf("compose stop: %w: %s", execErr, strings.TrimSpace(string(out)))
	}
	return nil
}

// Start implements Runner: `docker compose --project-name P start <services…>`.
func (r *ConstrainedExecRunner) Start(project string, services []string) error {
	if err := r.checkServices(services); err != nil {
		return err
	}
	args, err := r.baseArgs(project)
	if err != nil {
		return err
	}
	args = append(args, "start")
	for _, s := range services {
		args = append(args, strings.TrimSpace(s))
	}
	out, execErr := r.executor().CombinedOutput(context.Background(), r.binary(), args...)
	if execErr != nil {
		return fmt.Errorf("compose start: %w: %s", execErr, strings.TrimSpace(string(out)))
	}
	return nil
}
