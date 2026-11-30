package eas

// SyncStateStore is the storage seam extracted per contract v4 §2/§8: the
// sync machine (sync.go/sync_email.go/foldersync.go/provision.go/ping.go)
// talks to this interface so the PG implementation stays untouched while the
// slice runtime supplies a SQLite mirror. The PG adapter delegates to the
// existing package functions — zero behavior change on the PG path.

import (
	"context"

	"github.com/bushixiucai/urmail/internal/db"
)

// SyncStorage is the storage seam for the EAS sync machine.
type SyncStorage interface {
	// LoadCollectionState returns the stored generation state or ErrNotFound.
	LoadCollectionState(ctx context.Context, sess Session, deviceID, folderID string) (collectionState, error)
	// SaveCollectionState upserts the state row without a generation guard.
	SaveCollectionState(ctx context.Context, sess Session, deviceID, folderID string, st collectionState) error
	// LoadItems lists stored per-device item snapshots.
	LoadItems(ctx context.Context, sess Session, deviceID, folderID string) (map[string]itemRow, error)
	// ReplaceItemsAll rewrites the whole item set for a collection.
	ReplaceItemsAll(ctx context.Context, sess Session, deviceID, folderID string, items map[string]itemRow) error
	// DeleteItems removes stored item rows (tombstones after emission).
	DeleteItems(ctx context.Context, sess Session, deviceID, folderID string, ids []string) error
	// ClaimGeneration is the #180 CAS: consume iff (epoch, seq) still owned.
	ClaimGeneration(ctx context.Context, sess Session, deviceID, folderID string, oldEpoch, oldSeq, newSeq int64) (bool, error)
	// CommitPhase3 is the atomic P3 write: guarded state + item replace +
	// item deletes land together or not at all. guard == nil means unguarded.
	CommitPhase3(ctx context.Context, sess Session, deviceID, folderID string, st collectionState, guard *collectionState, items map[string]itemRow, deleteIDs []string) error
	// UpsertDevice / GetDevice / SetPolicyKey: provisioning state.
	UpsertDevice(ctx context.Context, sess Session, d Device) error
	GetDevice(ctx context.Context, sess Session, deviceID string) (Device, error)
	SetPolicyKey(ctx context.Context, sess Session, deviceID string, key int64, provisioned bool) error
	// Ping config (QA freeze §1 enumeration: store.go:96 UPDATE anchor).
	GetPingConfig(ctx context.Context, sess Session, deviceID string) (heartbeat int64, foldersJSON string, err error)
	SetPingConfig(ctx context.Context, sess Session, deviceID string, heartbeat int64, foldersJSON string) error
	// Folder snapshot (FSync full-hierarchy resync on the slice runtime).
	LoadFolderSnapshot(ctx context.Context, sess Session, deviceID string) ([]Folder, error)
	ReplaceFolderSnapshot(ctx context.Context, sess Session, deviceID string, folders []Folder, changeSeq int64) error
	// NextFolderChangeSeq is the monotonic FSync sync-key source.
	NextFolderChangeSeq(ctx context.Context, sess Session, deviceID string) (int64, error)
}

// PGSyncStorage delegates to the existing package functions unchanged — the
// PG implementation is not modified (contract §8). Compile-time proof:
var _ SyncStorage = (*PGSyncStorage)(nil)

// CollectionState names the storage-seam folder state value returned by PGSyncStorage.
type CollectionState = collectionState

// ItemRow names one storage-seam snapshot row returned by PGSyncStorage.
type ItemRow = itemRow

// PGSyncStorage adapts *db.Pool to the seam via the original package functions.
type PGSyncStorage struct{ Pool *db.Pool }

// NewPGSyncStorage wraps a PG pool.
func NewPGSyncStorage(pool *db.Pool) *PGSyncStorage { return &PGSyncStorage{Pool: pool} }

// LoadCollectionState reads the generation-guarded folder state.
func (s *PGSyncStorage) LoadCollectionState(ctx context.Context, sess Session, deviceID, folderID string) (CollectionState, error) {
	return loadCollectionState(ctx, s.Pool, sess, deviceID, folderID)
}

// SaveCollectionState writes the generation-guarded folder state.
func (s *PGSyncStorage) SaveCollectionState(ctx context.Context, sess Session, deviceID, folderID string, st collectionState) error {
	return saveCollectionState(ctx, s.Pool, sess, deviceID, folderID, st)
}

// LoadItems reads the current item snapshot keyed by server id.
func (s *PGSyncStorage) LoadItems(ctx context.Context, sess Session, deviceID, folderID string) (map[string]ItemRow, error) {
	return loadItems(ctx, s.Pool, sess, deviceID, folderID)
}

// ReplaceItemsAll atomically replaces the folder snapshot items.
func (s *PGSyncStorage) ReplaceItemsAll(ctx context.Context, sess Session, deviceID, folderID string, items map[string]itemRow) error {
	return replaceItemsAll(ctx, s.Pool, sess, deviceID, folderID, items)
}

// DeleteItems mirrors removeItems' delete face (tombstones after emission).
func (s *PGSyncStorage) DeleteItems(ctx context.Context, sess Session, deviceID, folderID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := deleteItemsTx(ctx, tx, sess, deviceID, folderID, ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ClaimGeneration atomically claims the next sync generation.
func (s *PGSyncStorage) ClaimGeneration(ctx context.Context, sess Session, deviceID, folderID string, oldEpoch, oldSeq, newSeq int64) (bool, error) {
	return claimSyncGeneration(ctx, s.Pool, sess, deviceID, folderID, oldEpoch, oldSeq, newSeq)
}

// CommitPhase3 mirrors the P3 transaction from sync_email.go: guarded state
// write + item replace + item deletes inside ONE MailboxTx.
func (s *PGSyncStorage) CommitPhase3(ctx context.Context, sess Session, deviceID, folderID string, st collectionState, guard *collectionState, items map[string]itemRow, deleteIDs []string) error {
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = saveCollectionStateTx(ctx, tx, sess, deviceID, folderID, st, guard); err != nil {
		return err
	}
	if items != nil {
		if err = replaceItemsTx(ctx, tx, sess, deviceID, folderID, items); err != nil {
			return err
		}
	}
	if len(deleteIDs) > 0 {
		if err = deleteItemsTx(ctx, tx, sess, deviceID, folderID, deleteIDs); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UpsertDevice refreshes the device protocol/user-agent state.
func (s *PGSyncStorage) UpsertDevice(ctx context.Context, sess Session, d Device) error {
	return UpsertDevice(ctx, s.Pool, sess, d)
}

// GetDevice reads one device row.
func (s *PGSyncStorage) GetDevice(ctx context.Context, sess Session, deviceID string) (Device, error) {
	return GetDevice(ctx, s.Pool, sess, deviceID)
}

// SetPolicyKey writes the Provision/PolicyKey state.
func (s *PGSyncStorage) SetPolicyKey(ctx context.Context, sess Session, deviceID string, key int64, provisioned bool) error {
	return SetPolicyKey(ctx, s.Pool, sess, deviceID, key, provisioned)
}

// GetPingConfig reads the persisted Ping heartbeat/folders.
func (s *PGSyncStorage) GetPingConfig(ctx context.Context, sess Session, deviceID string) (int64, string, error) {
	return getPingConfigPG(ctx, s.Pool, sess, deviceID)
}

// SetPingConfig writes the persisted Ping heartbeat/folders.
func (s *PGSyncStorage) SetPingConfig(ctx context.Context, sess Session, deviceID string, heartbeat int64, foldersJSON string) error {
	return setPingConfigPG(ctx, s.Pool, sess, deviceID, heartbeat, foldersJSON)
}

// LoadFolderSnapshot returns the current folder snapshot.
func (s *PGSyncStorage) LoadFolderSnapshot(ctx context.Context, sess Session, deviceID string) ([]Folder, error) {
	return LoadFolderSnapshot(ctx, s.Pool, sess, deviceID)
}

// ReplaceFolderSnapshot atomically replaces the folder snapshot.
func (s *PGSyncStorage) ReplaceFolderSnapshot(ctx context.Context, sess Session, deviceID string, folders []Folder, changeSeq int64) error {
	return ReplaceFolderSnapshot(ctx, s.Pool, sess, deviceID, folders, changeSeq)
}

// NextFolderChangeSeq delegates to the PG change-log face (MaxChangeID).
func (s *PGSyncStorage) NextFolderChangeSeq(ctx context.Context, sess Session, _ string) (int64, error) {
	return MaxChangeID(ctx, s.Pool, sess)
}
