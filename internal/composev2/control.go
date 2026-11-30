package composev2

// Synthetic Compose v2 control entry and hold-watch (contract r3 R1/R4,
// route (b) local-offline). The compose runner is an interface: production
// wiring is deferred (requires approval); tests inject a synthetic runner
// whose state is a plain map. The control entry enforces: fixed project and
// writer whitelist, verbs limited to ps/stop/start, an operation-lock
// credential (callers must prove they hold the lock), and a read-only mode
// engaged while the hold-watch heartbeat is stalled. Every invocation is
// recorded to the control log.

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

const (
	// SyntheticProject is the fixed synthetic-only compose project name.
	SyntheticProject = "urmail-v2iso"
	// SyntheticWriters are the three writer services (r3 R1.4: restart "no").
	SyntheticWriters = "urmaild,postfix,dovecot"
)

// Runner is the compose execution seam (synthetic stub in tests).
type Runner interface {
	PS(project string) (map[string]string, error) // service -> state (running/stopped/...)
	Stop(project string, services []string) error
	Start(project string, services []string) error
}

// ControlEntry is the restricted host-side control surface (r3 R4.2).
type ControlEntry struct {
	Runner           Runner
	Project          string
	Writers          []string
	AllowedProject   string                       // 固定项目名——空或错项目在任何 Runner 调用前 fail-closed 拒绝（PM r2 补正）
	ReadOnly         func() bool                  // true = heartbeat stalled → read-only mode
	HasOpLock        func() bool                  // caller holds the same operation lock (nil = no credential possible → fail-closed reject)
	HoldActive       func() bool                  // true = a hold fence is active (Start then requires per-round TEMP-START authorization)
	TempStartAllowed func(services []string) bool // per-round TEMP-START exact authorization (same lock does NOT substitute)
	Log              *ControlLog
	mu               sync.Mutex
}

// Control-policy errors (r2/R4 corrections, PM 84335817).
var (
	ErrStartPolicyViolation = errors.New("composev2 control entry: start outside the per-round TEMP-START authorization (START-POLICY-VIOLATION)")
)

// ControlLog is the append-only invocation record (r4.2 evidence).
type ControlLog struct {
	mu     sync.Mutex
	Events []string
}

// Add appends one event line.
func (l *ControlLog) Add(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Events = append(l.Events, fmt.Sprintf(format, args...))
}

// Control errors (fail-closed, distinguishable for the transcripts).
var (
	ErrNotReadOnlyAllowed = errors.New("composev2 control entry: read-only mode (hold-watch heartbeat stalled)")
	ErrNoOpLock           = errors.New("composev2 control entry: operation lock credential missing")
	ErrUnknownService     = errors.New("composev2 control entry: service outside whitelist")
	ErrUnsupportedVerb    = errors.New("composev2 control entry: unsupported verb")
)

func (c *ControlEntry) check() error {
	// PM r2 补正: AllowedProject 固定项目校验——空项目或错项目在任何 Runner 调用前拒绝
	if c.AllowedProject == "" || c.Project != c.AllowedProject {
		return fmt.Errorf("composev2 control entry: project mismatch (got %q, want %q)", c.Project, c.AllowedProject)
	}

	// PM 84335817: a nil lock callback means no credential CAN be proven —
	// fail-closed (previously nil silently passed, an unsafe default).
	if c.HasOpLock == nil {
		return ErrNoOpLock
	}
	if !c.HasOpLock() {
		return ErrNoOpLock
	}
	if c.ReadOnly != nil && c.ReadOnly() {
		return ErrNotReadOnlyAllowed
	}
	return nil
}

// PS lists writer states (allowed in read-only mode; still lock-gated? ps is
// the documented read-only verb available even in read-only mode).
func (c *ControlEntry) PS() (map[string]string, error) {
	if c.AllowedProject == "" || c.Project != c.AllowedProject {
		return nil, fmt.Errorf("composev2 control entry: project mismatch (got %q, want %q)", c.Project, c.AllowedProject)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.HasOpLock == nil {
		return nil, ErrNoOpLock
	}
	if !c.HasOpLock() {
		return nil, ErrNoOpLock
	}
	st, err := c.Runner.PS(c.Project)
	c.Log.Add("ps => %v err=%v", st, err)
	return st, err
}

// Stop stops whitelisted writer services (requires op lock, read-write mode).
func (c *ControlEntry) Stop(services []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check(); err != nil {
		c.Log.Add("stop REJECTED %v: %v", services, err)
		return err
	}
	if err := c.whitelisted(services); err != nil {
		c.Log.Add("stop REJECTED %v: %v", services, err)
		return err
	}
	err := c.Runner.Stop(c.Project, services)
	c.Log.Add("stop %v => err=%v", services, err)
	return err
}

// Start starts whitelisted writer services (requires op lock, read-write
// mode). During an active hold this is only reachable by the release state
// machine holding the same operation lock (r3 R1.5 double defense).
func (c *ControlEntry) Start(services []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check(); err != nil {
		c.Log.Add("start REJECTED %v: %v", services, err)
		return err
	}
	if err := c.whitelisted(services); err != nil {
		c.Log.Add("start REJECTED %v: %v", services, err)
		return err
	}
	// PM 84335817: holding the same operation lock does NOT substitute the
	// per-round TEMP-START authorization — during an active hold every start
	// must be covered by the current round's exact approved service set.
	if c.HoldActive != nil && c.HoldActive() {
		if c.TempStartAllowed == nil || !c.TempStartAllowed(services) {
			err := fmt.Errorf("%w: %v", ErrStartPolicyViolation, services)
			c.Log.Add("start REJECTED START-POLICY-VIOLATION (hold active, outside per-round TEMP-START authorization) %v", services)
			return err
		}
	}
	err := c.Runner.Start(c.Project, services)
	c.Log.Add("start %v => err=%v", services, err)
	return err
}

func (c *ControlEntry) whitelisted(services []string) error {
	allowed := map[string]bool{}
	for _, w := range c.Writers {
		allowed[w] = true
	}
	for _, s := range services {
		if !allowed[strings.TrimSpace(s)] {
			return fmt.Errorf("%w: %q", ErrUnknownService, s)
		}
	}
	return nil
}
