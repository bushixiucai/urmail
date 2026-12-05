package usagesync

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/maintenance"
	"github.com/bushixiucai/urmail/internal/store"
)

// Options configures one mailbox storage usage synchronization pass.
type Options struct {
	Pool            *db.Pool
	StorageRoot     string
	MaintenanceRoot string
	SkipHoldCheck   bool
	MeasureMailbox  func(ctx context.Context, storageRoot, address string) (int64, error)
}

// ParseQuotaStorage reads Dovecot's canonical KiB quota accounting.
func ParseQuotaStorage(raw []byte) (int64, error) {
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return 0, err
	}
	for _, row := range rows {
		var kind string
		_ = json.Unmarshal(row["type"], &kind)
		if !strings.EqualFold(kind, "STORAGE") {
			continue
		}
		text := strings.Trim(string(row["value"]), `"`)
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n < 0 || n > (1<<63-1)/1024 {
			return 0, fmt.Errorf("invalid Dovecot storage value")
		}
		return n * 1024, nil
	}
	return 0, fmt.Errorf("dovecot did not return a storage measurement")
}

// ParseMaildirQuotaBytes reads the exact byte ledger used by quota=maildir.
func ParseMaildirQuotaBytes(r io.Reader) (int64, error) {
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return 0, fmt.Errorf("maildir quota header missing")
	}
	var total int64
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			return 0, fmt.Errorf("invalid maildir quota ledger")
		}
		n, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return 0, err
		}
		if (n > 0 && total > (1<<63-1)-n) || (n < 0 && total < (-1<<63)-n) {
			return 0, fmt.Errorf("quota ledger overflow")
		}
		total += n
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	if total < 0 {
		return 0, fmt.Errorf("negative quota ledger")
	}
	return total, nil
}

// validateMailboxPath resolves the storage root and constructs the validated
// Maildir directory path without allowing path traversal or symlinks.
func validateMailboxPath(root, address string) (string, error) {
	local, domain, ok := strings.Cut(address, "@")
	if !ok || local == "" || !validation.IsValidHostname(domain) || local == "." || local == ".." || strings.ContainsAny(local+domain, "/\\") {
		return "", fmt.Errorf("unsafe mailbox storage identity")
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "mail", "mailboxes", domain, local), nil
}

// ReadMaildirQuotaBytes reads maildirsize directly from a shared Maildir volume
// without requiring root privileges or systemd.
func ReadMaildirQuotaBytes(root, address string) (int64, error) {
	maildir, err := validateMailboxPath(root, address)
	if err != nil {
		return 0, err
	}
	filename := filepath.Join(maildir, "maildirsize")
	actual, err := filepath.EvalSymlinks(filename)
	if err != nil || actual != filename {
		return 0, fmt.Errorf("quota ledger path contains a symbolic link")
	}
	info, err := os.Lstat(filename)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("quota ledger is not a regular file")
	}
	file, err := os.Open(filename) // #nosec G304 -- validated mailbox identity, resolved storage root, and regular-file checks constrain this path.
	if err != nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return 0, fmt.Errorf("quota ledger changed while opening")
	}
	return ParseMaildirQuotaBytes(file)
}

// ReadMaildirStorageBytes measures a mailbox's used bytes from maildirsize when
// available, or by scanning Maildir++ cur/new message directories when
// maildirsize is absent, returning 0 when the Maildir directory does not exist.
func ReadMaildirStorageBytes(root, address string) (int64, error) {
	maildir, err := validateMailboxPath(root, address)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(maildir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return 0, fmt.Errorf("mailbox path is not a regular directory")
	}
	actual, err := filepath.EvalSymlinks(maildir)
	if err != nil || actual != maildir {
		return 0, fmt.Errorf("mailbox path contains a symbolic link")
	}
	if _, statErr := os.Lstat(filepath.Join(maildir, "maildirsize")); statErr == nil {
		return ReadMaildirQuotaBytes(root, address)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return 0, statErr
	}

	var total int64
	if err := sumMaildirFolderMessages(maildir, &total); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(maildir)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".") || name == "." || name == ".." {
			continue
		}
		sub := filepath.Join(maildir, name)
		subInfo, err := os.Lstat(sub)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, err
		}
		if subInfo.Mode()&os.ModeSymlink != 0 || !subInfo.IsDir() {
			continue
		}
		if err := sumMaildirFolderMessages(sub, &total); err != nil {
			return 0, err
		}
	}
	return total, nil
}

func sumMaildirFolderMessages(folderDir string, total *int64) error {
	for _, sub := range []string{"cur", "new"} {
		dir := filepath.Join(folderDir, sub)
		dirInfo, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			return fmt.Errorf("maildir %s is not a regular directory", sub)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			msgPath := filepath.Join(dir, entry.Name())
			msgInfo, err := os.Lstat(msgPath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return err
			}
			if !msgInfo.Mode().IsRegular() {
				continue
			}
			sz := maildirMessageSize(entry.Name(), msgInfo.Size())
			if sz < 0 {
				continue
			}
			if *total > (1<<63-1)-sz {
				return fmt.Errorf("maildir storage overflow")
			}
			*total += sz
		}
	}
	return nil
}

func maildirMessageSize(name string, fallback int64) int64 {
	base := name
	if idx := strings.Index(base, ":2,"); idx >= 0 {
		base = base[:idx]
	}
	if idx := strings.LastIndex(base, ",S="); idx >= 0 {
		rest := base[idx+3:]
		if end := strings.IndexByte(rest, ','); end >= 0 {
			rest = rest[:end]
		}
		if parsed, err := strconv.ParseInt(rest, 10, 64); err == nil && parsed >= 0 {
			return parsed
		}
	}
	return fallback
}

// QuotaDisplayKiB rounds exact bytes up to KiB to match Dovecot quota display.
func QuotaDisplayKiB(bytes int64) int64 {
	value := bytes / 1024
	if bytes%1024 != 0 {
		value++
	}
	return value
}

func doveadmQuotaArgs(address string) []string {
	if renderDir := strings.TrimSpace(os.Getenv("URMAIL_RENDERED_CONFIG_DIR")); renderDir != "" {
		return []string{"-c", filepath.Join(renderDir, "dovecot", "dovecot.conf"), "-f", "json", "quota", "get", "-u", address}
	}
	return []string{"-f", "json", "quota", "get", "-u", address}
}

// DefaultMeasureMailbox uses doveadm when present and maildirsize exists,
// and falls back to ReadMaildirStorageBytes (scanning Maildir++ cur/new or
// returning 0 for missing Maildir directories) when doveadm fails or is absent.
func DefaultMeasureMailbox(ctx context.Context, storageRoot, address string) (int64, error) {
	maildir, err := validateMailboxPath(storageRoot, address)
	if err != nil {
		return 0, err
	}
	if _, statErr := os.Stat("/usr/bin/doveadm"); statErr == nil {
		if _, ledgerErr := os.Lstat(filepath.Join(maildir, "maildirsize")); ledgerErr == nil {
			cmd := exec.CommandContext(ctx, "/usr/bin/doveadm", doveadmQuotaArgs(address)...) // #nosec G204 -- fixed binary and flags; mailbox is a separate validated database argument.
			if raw, cmdErr := cmd.Output(); cmdErr == nil {
				if used, parseErr := ParseQuotaStorage(raw); parseErr == nil {
					if exact, readErr := ReadMaildirQuotaBytes(storageRoot, address); readErr == nil && QuotaDisplayKiB(exact) == used/1024 {
						return exact, nil
					}
				}
			}
		}
	}
	return ReadMaildirStorageBytes(storageRoot, address)
}

type usageQuerier interface {
	PlatformUsageMailboxes(ctx context.Context) ([]store.PlatformUsageMailboxesRow, error)
	PlatformRecordMailboxUsage(ctx context.Context, arg store.PlatformRecordMailboxUsageParams) error
	PlatformRecordMailboxUsageError(ctx context.Context, arg store.PlatformRecordMailboxUsageErrorParams) error
}

// Sync measures active mailboxes and records their usage in the platform store.
func Sync(ctx context.Context, opts Options) (int, error) {
	if opts.Pool == nil {
		return 0, errors.New("usage sync requires a platform database pool")
	}
	return syncWithQuerier(ctx, opts, db.Queries(opts.Pool.Pool))
}

func syncWithQuerier(ctx context.Context, opts Options, q usageQuerier) (int, error) {
	if !opts.SkipHoldCheck && opts.MaintenanceRoot != "" {
		if maintenance.IsUpgradeHeld(opts.MaintenanceRoot) {
			return 0, errors.New("usage sync refused during restore or upgrade hold")
		}
		lock, err := maintenance.AcquireLockWithTimeout(ctx, opts.MaintenanceRoot, maintenance.DefaultLockName, 30*time.Second)
		if err != nil {
			return 0, fmt.Errorf("usage sync lock: %w", err)
		}
		defer func() { _ = maintenance.ReleaseLock(lock) }()
		if maintenance.IsUpgradeHeld(opts.MaintenanceRoot) {
			return 0, errors.New("usage sync refused during restore or upgrade hold")
		}
	}

	measure := opts.MeasureMailbox
	if measure == nil {
		measure = DefaultMeasureMailbox
	}

	platCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := q.PlatformUsageMailboxes(platCtx)
	if err != nil {
		return 0, err
	}
	failures := 0
	for _, row := range rows {
		used, measureErr := measure(platCtx, opts.StorageRoot, row.Address)
		if measureErr != nil {
			failures++
			if err = q.PlatformRecordMailboxUsageError(platCtx, store.PlatformRecordMailboxUsageErrorParams{
				TenantID: row.TenantID,
				ID:       row.ID,
			}); err != nil {
				return len(rows), err
			}
			continue
		}
		if err = q.PlatformRecordMailboxUsage(platCtx, store.PlatformRecordMailboxUsageParams{
			TenantID:  row.TenantID,
			ID:        row.ID,
			BytesUsed: used,
		}); err != nil {
			return len(rows), err
		}
	}
	if failures > 0 {
		return len(rows), fmt.Errorf("storage measurements failed for %d mailboxes; usage remains unknown", failures)
	}
	return len(rows), nil
}
