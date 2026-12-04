package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/maintenance"
)

const backupMaintenanceRoot = "/var/lib/urmail-backup"

func currentMaintenanceRoot() string {
	if env := os.Getenv("URMAIL_MAINTENANCE_ROOT"); env != "" {
		return env
	}
	return backupMaintenanceRoot
}

const backupReceiptName = "maintenance.json"

type backupOperationContext struct{}
type backupMaintenanceReceipt struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Units     []string  `json:"original_active_units"`
}
type composeBackupWritersReceipt struct {
	Version               int       `json:"version"`
	Generation            string    `json:"generation"`
	CreatedAt             time.Time `json:"created_at"`
	Project               string    `json:"project"`
	CoordinatorPID        int       `json:"coordinator_pid"`
	CoordinatorStartTicks uint64    `json:"coordinator_start_ticks"`
	StoppedServices       []string  `json:"stopped_services"`
}
type backupUnitAction func(context.Context, string, string) (bool, error)

var activeBackupUnitAction backupUnitAction = systemBackupUnit

// backupWriterUnits excludes the independent job itself, unlike the restore
// allowlist which must also stop backup scheduling and the backup job.
func backupWriterUnits() []string {
	units := []string{}
	for _, unit := range restoreWriterUnits {
		if unit != "urmail-backup-auto.service" && unit != "urmail-backup-auto.timer" {
			units = append(units, unit)
		}
	}
	return units
}

// systemctlExecutable is the fixed systemctl path; tests replace it with a stub.
var systemctlExecutable = "/usr/bin/systemctl"

func systemBackupUnit(ctx context.Context, action, unit string) (bool, error) {
	if action != "state" && action != "start" && action != "stop" {
		return false, errors.New("invalid backup unit action")
	}
	if action == "state" {
		return backupUnitState(ctx, unit)
	}
	err := exec.CommandContext(ctx, systemctlExecutable, action, unit).Run() // #nosec G204 -- action and units are allowlisted, never shell text.
	return false, err
}

// backupUnitStateSettleAttempts bounds how long a transitional unit state is
// tolerated before failing closed; tests lower it to keep runs fast.
var backupUnitStateSettleAttempts = 20

// backupUnitState classifies a unit as active (true) or not active (false).
// Transitional states such as deactivating are re-inspected with a bounded
// settle window: they are normal during stop sequences and must neither be
// treated as stopped nor fail the fence outright. Fail-closed is preserved —
// a state that never settles is still an error.
func backupUnitState(ctx context.Context, unit string) (bool, error) {
	for attempt := 0; ; attempt++ {
		output, err := exec.CommandContext(ctx, systemctlExecutable, "show", "--property=LoadState", "--property=ActiveState", unit).Output() // #nosec G204 -- fixed executable; unit comes from the fixed backup writer allowlist.
		if err != nil {
			return false, fmt.Errorf("inspect backup writer %s: %w", unit, err)
		}
		text := string(output)
		if strings.Contains(text, "LoadState=not-found") {
			return false, nil
		}
		// LoadState=masked is the deliberate retirement state of the six
		// legacy backup writer units, but masking only blocks future starts
		// — it does not stop a process that is still running (systemd
		// semantics; QA blockers2 CB-2). A masked unit therefore skips the
		// loaded-only requirement yet still goes through the same
		// ActiveState evaluation below: masked+active blocks the fence,
		// masked+inactive/failed is the expected retired posture, and
		// masked+deactivating goes through the settle window like any other
		// transitional state.
		loaded := strings.Contains(text, "LoadState=loaded")
		masked := strings.Contains(text, "LoadState=masked")
		if !loaded && !masked {
			return false, fmt.Errorf("backup writer %s has unknown load state", unit)
		}
		for _, state := range []string{"active", "activating", "reloading"} {
			if strings.Contains(text, "ActiveState="+state+"\n") {
				return true, nil
			}
		}
		if strings.Contains(text, "ActiveState=inactive") || strings.Contains(text, "ActiveState=failed") {
			return false, nil
		}
		if attempt >= backupUnitStateSettleAttempts {
			return false, fmt.Errorf("backup writer %s has transitional state", unit)
		}
		select {
		case <-ctx.Done():
			return false, fmt.Errorf("inspect backup writer %s: %w", unit, ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}
func prepareBackupMaintenanceRoot(directory string) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if err := validatePrivateBackupDirectory(directory); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0o700 {
		return errors.New("backup maintenance directory must be root-only 0700")
	}
	if err = syncBackupReceiptDirectory(directory); err != nil {
		return err
	}
	return syncBackupReceiptDirectory(filepath.Dir(directory))
}

func validateComposeReceiptDirectory(directory string) error {
	if os.Getenv("URMAIL_ALLOW_TEST_USER") == "" {
		return validatePrivateBackupDirectory(directory)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	euid := os.Geteuid()
	if !ok || euid < 0 || stat.Uid != uint32(euid) || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 { // #nosec G115 -- euid is non-negative
		return errors.New("test Compose receipt directory must be private and owned by the test user")
	}
	return nil
}
func backupLock(directory, name string) (*os.File, error) {
	if err := prepareBackupMaintenanceRoot(directory); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(directory, name), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		_ = file.Close()
		return nil, errors.New("invalid root backup lock")
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, errors.New("another backup or restore operation is running")
	}
	return file, nil
}
func syncBackupReceiptDirectory(directory string) error {
	dir, err := os.Open(directory) // #nosec G304 -- fixed root-owned receipt directory, validated before every operation.
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
func validateBackupMaintenanceReceipt(receipt backupMaintenanceReceipt) error {
	if receipt.Version != 1 || receipt.CreatedAt.IsZero() || len(receipt.Units) > len(backupWriterUnits()) {
		return errors.New("invalid backup maintenance receipt")
	}
	allowed := map[string]bool{}
	for _, unit := range backupWriterUnits() {
		allowed[unit] = true
	}
	seen := map[string]bool{}
	for _, unit := range receipt.Units {
		if !allowed[unit] || seen[unit] {
			return errors.New("backup receipt contains an unowned or duplicate writer")
		}
		seen[unit] = true
	}
	return nil
}
func readBackupMaintenanceReceipt(directory string) (backupMaintenanceReceipt, error) {
	var receipt backupMaintenanceReceipt
	fd, err := syscall.Open(filepath.Join(directory, backupReceiptName), syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return receipt, err
	}
	file := os.NewFile(uintptr(fd), backupReceiptName)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return receipt, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 16384 {
		return receipt, errors.New("invalid backup receipt owner, mode or size")
	}
	decoder := json.NewDecoder(io.LimitReader(file, 16385))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&receipt); err != nil {
		return receipt, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return receipt, errors.New("invalid backup receipt trailing content")
	}
	return receipt, validateBackupMaintenanceReceipt(receipt)
}
func resumeBackupWritersLocked(ctx context.Context, directory string, action backupUnitAction) error {
	receipt, err := readBackupMaintenanceReceipt(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if backupWritersHeld() {
		return errors.New("restore quarantine prevents automatic backup writer restart; receipt retained")
	}
	failures := []error{}
	for i := len(receipt.Units) - 1; i >= 0; i-- {
		if backupWritersHeld() {
			return errors.New("maintenance hold appeared while resuming; receipt retained")
		}
		if _, err = action(ctx, "start", receipt.Units[i]); err != nil {
			failures = append(failures, fmt.Errorf("resume backup writer %s: %w", receipt.Units[i], err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if err = os.Remove(filepath.Join(directory, backupReceiptName)); err != nil {
		return err
	}
	return syncBackupReceiptDirectory(directory)
}

// pauseBackupWritersForGeneration keeps the native systemd stop-and-receipt
// path. Compose containers cannot be controlled by the systemd allowlist; a
// Compose backup may proceed only when its external coordinator leaves a
// private, generation-bound receipt proving all data writers are stopped.
func pauseBackupWritersForGeneration(ctx context.Context, cfg *config.Config, generation string) (func() error, error) {
	if !composeBackupRuntime(cfg) {
		return pauseBackupWriters(ctx)
	}
	if err := verifyComposeBackupWritersReceipt(currentMaintenanceRoot(), generation, time.Now()); err != nil {
		return nil, err
	}
	// The Compose coordinator owns the stopped services and restarts them after
	// this command returns. Recheck the generation receipt at exit; this process
	// never starts/stops Compose services or claims they resumed.
	directory := currentMaintenanceRoot()
	return func() error {
		return verifyComposeBackupWritersReceipt(directory, generation, time.Now())
	}, nil
}

func composeBackupRuntime(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	root := filepath.Clean(cfg.StorageRoot)
	if root == "/home/user-data" {
		return true
	}
	return (root == "/srv/urmail/data" || root == "/srv/urmail/data/mail") && filepath.Clean(os.Getenv("URMAIL_CONFIG_DIR")) == "/srv/urmail/config"
}

var composeProjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func verifyComposeBackupWritersReceipt(directory, generation string, now time.Time) error {
	return verifyComposeBackupWritersReceiptWithProcess(directory, generation, now, os.Getpid(), os.Getppid(), linuxProcessStartTicks)
}

func verifyComposeBackupWritersReceiptWithProcess(directory, generation string, now time.Time, processPID, parentPID int, processStartTicks func(int) (uint64, error)) error {
	if _, err := time.Parse("20060102T150405Z", generation); err != nil {
		return errors.New("compose backup generation is invalid")
	}
	if err := validateComposeReceiptDirectory(directory); err != nil {
		return errors.New("compose backup maintenance directory is not private")
	}
	fd, err := syscall.Open(filepath.Join(directory, "compose-writers-stopped.json"), syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errors.New("compose backup requires a generation-bound writers-stopped receipt")
	}
	file := os.NewFile(uintptr(fd), "compose-writers-stopped.json")
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return errors.New("compose backup writers-stopped receipt cannot be inspected")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (stat.Uid != 0 && os.Getenv("URMAIL_ALLOW_TEST_USER") == "") || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 16384 {
		return errors.New("compose backup writers-stopped receipt has unsafe ownership, mode or size")
	}
	var receipt composeBackupWritersReceipt
	decoder := json.NewDecoder(io.LimitReader(file, 16385))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("compose backup writers-stopped receipt is invalid")
	}
	if receipt.Version != 1 || receipt.Generation != generation || receipt.CreatedAt.IsZero() ||
		receipt.CreatedAt.After(now.Add(30*time.Second)) ||
		!composeProjectName.MatchString(receipt.Project) || receipt.CoordinatorPID < 2 || receipt.CoordinatorStartTicks == 0 {
		return errors.New("compose backup writers-stopped receipt is invalid or belongs to another generation")
	}
	if receipt.CoordinatorPID != parentPID || processPID == receipt.CoordinatorPID {
		return errors.New("compose backup coordinator is not the current parent process")
	}
	startTicks, err := processStartTicks(receipt.CoordinatorPID)
	if err != nil || startTicks != receipt.CoordinatorStartTicks {
		return errors.New("compose backup coordinator process identity is stale or unavailable")
	}
	need := map[string]bool{"urmaild": true, "postfix": true, "dovecot": true, "urmail-signer": true}
	for _, service := range receipt.StoppedServices {
		if !need[service] {
			return errors.New("compose backup writers-stopped receipt has an unexpected service")
		}
		delete(need, service)
	}
	if len(need) != 0 {
		return errors.New("compose backup writers-stopped receipt does not cover every data writer")
	}
	return nil
}

func linuxProcessStartTicks(pid int) (uint64, error) {
	if pid < 2 {
		return 0, errors.New("invalid coordinator PID")
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	// The comm field is parenthesized and may itself contain spaces or ')'.
	// Parse fields after its final ')' (field 2); starttime is field 22.
	closeParen := strings.LastIndexByte(string(raw), ')')
	if closeParen < 0 || closeParen+1 >= len(raw) {
		return 0, errors.New("malformed proc stat")
	}
	fields := strings.Fields(string(raw[closeParen+1:]))
	if len(fields) <= 19 {
		return 0, errors.New("short proc stat")
	}
	return strconv.ParseUint(fields[19], 10, 64)
}

func pauseBackupWritersDurable(ctx context.Context, directory string, action backupUnitAction) (func() error, error) {
	lock, err := backupLock(directory, "maintenance.lock")
	if err != nil {
		return nil, err
	}
	failed := true
	defer func() {
		if failed {
			_ = lock.Close()
		}
	}()
	if backupWritersHeld() {
		return nil, errors.New("restore quarantine prevents backup maintenance")
	}
	if err = resumeBackupWritersLocked(ctx, directory, action); err != nil {
		return nil, err
	}
	receipt := backupMaintenanceReceipt{Version: 1, CreatedAt: time.Now().UTC(), Units: []string{}}
	for _, unit := range backupWriterUnits() {
		active, e := action(ctx, "state", unit)
		if e != nil {
			return nil, e
		}
		if active {
			receipt.Units = append(receipt.Units, unit)
		}
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(directory, backupReceiptName), syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), backupReceiptName)
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return nil, err
	}
	if err = syncBackupReceiptDirectory(directory); err != nil {
		return nil, err
	}
	resume := func() error {
		resumeCtx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		defer func() { _ = lock.Close() }()
		return resumeBackupWritersLocked(resumeCtx, directory, action)
	}
	for _, unit := range receipt.Units {
		if _, err = action(ctx, "stop", unit); err != nil {
			return nil, errors.Join(fmt.Errorf("stop backup writer %s: %w", unit, err), resume())
		}
	}
	failed = false
	return resume, nil
}
func runBackupAutoResume(ctx context.Context, args []string) error {
	if len(args) != 0 || os.Geteuid() != 0 {
		return errors.New("backup-auto-resume requires root and no arguments")
	}
	root := currentMaintenanceRoot()
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := backupLock(root, "maintenance.lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	return resumeBackupWritersLocked(ctx, root, systemBackupUnit)
}

// Test seams for the hold probes; tests replace them to inject permission
// errors and glob failures.
var (
	stableWorkerHoldPath = "/run/urmail-stable-worker-hold.env"
	stableUpgradeGlob    = "/var/lib/urmail-stable-upgrade-*.hold"
	backupHoldLstat      = os.Lstat
	backupHoldGlob       = filepath.Glob
)

// backupWritersHeldChecked distinguishes a real hold from an undeterminable
// state. A real hold means "skip by policy"; a read error or insufficient
// permission means the caller must fail non-zero, never silently succeed.
func backupWritersHeldChecked() (bool, error) {
	if config.RestoreQuarantined() || config.ParseBool(os.Getenv("URMAIL_WORKERS_HELD")) || config.ParseBool(os.Getenv("URMAIL_QUARANTINED")) {
		return true, nil
	}
	if _, err := backupHoldLstat(stableWorkerHoldPath); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect stable worker hold: %w", err)
	}
	held, err := maintenance.UpgradeHoldState(currentMaintenanceRoot())
	if err != nil {
		return false, fmt.Errorf("inspect upgrade hold: %w", err)
	}
	if held {
		return true, nil
	}
	matches, err := backupHoldGlob(stableUpgradeGlob)
	if err != nil {
		return false, fmt.Errorf("inspect stable upgrade holds: %w", err)
	}
	return len(matches) > 0, nil
}

// backupWritersHeld keeps the conservative boolean for callers whose only
// safe reaction to an undeterminable state is to skip their operation.
func backupWritersHeld() bool {
	held, err := backupWritersHeldChecked()
	return held || err != nil
}
