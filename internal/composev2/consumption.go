package composev2

// Atomic persistent consumption registry for signed preflight receipts
// (contract r3 R3.3: 防复用消费登记，写 hold sidecar/持久面；二次 fence 拒绝).
//
// Fail-closed semantics (r3 R3.4 / PM 0b05876e):
//   - registry unreadable/corrupt → every consume REJECTS (no pass-through);
//   - same nonce consumed again (concurrent or cross-restart) → reject;
//   - any record stamped in the future beyond the skew allowance → clock
//     skew rejected (fail-closed);
//   - writes are atomic (temp file + rename) so a crash cannot half-record.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var (
	// ErrRegistryUnreadable marks a registry that exists but cannot be parsed.
	ErrRegistryUnreadable = errors.New("composev2: consumption registry unreadable (fail-closed)")
	// ErrReceiptReplay rejects an already-consumed receipt nonce.
	ErrReceiptReplay = errors.New("composev2: receipt nonce already consumed (replay rejected)")
	// ErrClockSkew rejects a registry record timestamp in the future.
	ErrClockSkew = errors.New("composev2: registry record timestamp in the future (clock skew rejected)")
)

// ConsumptionRecord binds one consumed receipt to the upgrade generation,
// source/candidate identities, the live backup run and the operation-lock
// fingerprint (who consumed it under which exclusive lock).
type ConsumptionRecord struct {
	Nonce             string    `json:"nonce"`
	Generation        uint64    `json:"generation"`
	Candidate         string    `json:"candidate"`
	SourceIdentity    string    `json:"source_identity"`
	BackupRunID       int64     `json:"backup_run_id"`
	OpLockFingerprint string    `json:"op_lock_fingerprint"`
	ConsumedAt        time.Time `json:"consumed_at"`
}

type consumptionFile struct {
	Records []ConsumptionRecord `json:"records"`
}

// Clock skew allowance: records up to 2 minutes in the future tolerate small
// multi-clock drift; anything beyond is rejected as skewed.
const maxFutureSkew = 2 * time.Minute

// ConsumptionRegistry is the file-backed, atomically-updated consumption
// store. All methods are safe for concurrent use; a single process and
// separate processes serialize through the atomic rename.
type ConsumptionRegistry struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}

// NewConsumptionRegistry binds the registry file to the wall-clock admission.
func NewConsumptionRegistry(path string) *ConsumptionRegistry {
	return &ConsumptionRegistry{path: path, now: time.Now}
}

func (r *ConsumptionRegistry) loadLocked() ([]ConsumptionRecord, error) {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // first use: empty registry is legal
		}
		return nil, fmt.Errorf("%w: %w", ErrRegistryUnreadable, err)
	}
	var f consumptionFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%w: corrupt: %w", ErrRegistryUnreadable, err)
	}
	now := r.now()
	for _, rec := range f.Records {
		if rec.ConsumedAt.After(now.Add(maxFutureSkew)) {
			return nil, fmt.Errorf("%w: record %s stamped %s", ErrClockSkew, rec.Nonce, rec.ConsumedAt.Format(time.RFC3339))
		}
	}
	return f.Records, nil
}

func (r *ConsumptionRegistry) saveLocked(recs []ConsumptionRecord) error {
	b, err := json.MarshalIndent(consumptionFile{Records: recs}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(r.path)
	tmp, tmpErr := os.CreateTemp(dir, ".consumption-*.tmp")
	if tmpErr != nil {
		return tmpErr
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, writeErr := tmp.Write(b); writeErr != nil {
		_ = tmp.Close()
		return writeErr
	}
	if chmodErr := tmp.Chmod(0o600); chmodErr != nil {
		_ = tmp.Close()
		return chmodErr
	}
	if syncErr := tmp.Sync(); syncErr != nil {
		_ = tmp.Close()
		return syncErr
	}
	if closeErr := tmp.Close(); closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), r.path) // atomic on the same filesystem
}

func (r *ConsumptionRegistry) withFileLock(fn func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	lockPath := r.path + ".lock"
	lockFile, lfErr := os.OpenFile(filepath.Clean(lockPath), os.O_CREATE|os.O_RDWR, 0o600)
	if lfErr != nil {
		return fmt.Errorf("registry lock open: %w", lfErr)
	}
	defer func() { _ = lockFile.Close() }()
	if flErr := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); flErr != nil {
		return fmt.Errorf("registry flock: %w", flErr)
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// Consume records one receipt consumption atomically. Replays (same nonce
// already present — from a concurrent caller or a previous process run) are
// rejected; a registry that cannot be read/decoded fails closed.
func (r *ConsumptionRegistry) Consume(rec ConsumptionRecord) error {
	return r.withFileLock(func() error {
		recs, err := r.loadLocked()
		if err != nil {
			return err
		}
		for _, existing := range recs {
			if existing.Nonce == rec.Nonce {
				return fmt.Errorf("%w: nonce %s (recorded %s)", ErrReceiptReused, rec.Nonce, existing.ConsumedAt.Format(time.RFC3339))
			}
		}
		rec.ConsumedAt = r.now()
		recs = append(recs, rec)
		return r.saveLocked(recs)
	})
}

// Find returns a copy of the admission record under the registry lock.
func (r *ConsumptionRegistry) Find(nonce string) (*ConsumptionRecord, error) {
	var found *ConsumptionRecord
	err := r.withFileLock(func() error {
		records, err := r.loadLocked()
		if err != nil {
			return err
		}
		for _, rec := range records {
			if rec.Nonce == nonce {
				found = &rec
				break
			}
		}
		return nil
	})
	return found, err
}

// Has reports whether a nonce was already consumed (under the same .lock flock
// as Consume to prevent concurrent read/write races).
func (r *ConsumptionRegistry) Has(nonce string) (bool, error) {
	var found bool
	err := r.withFileLock(func() error {
		recs, err := r.loadLocked()
		if err != nil {
			return err
		}
		for _, existing := range recs {
			if existing.Nonce == nonce {
				found = true
				break
			}
		}
		return nil
	})
	return found, err
}

// OpLockFingerprint derives the operation-lock fingerprint recorded with
// every consumption (who consumed it under which exclusive lock).
func OpLockFingerprint(lockSecret string) string {
	sum := sha256.Sum256([]byte(lockSecret))
	return hex.EncodeToString(sum[:16])
}
