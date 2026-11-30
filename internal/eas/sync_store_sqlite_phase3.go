package eas

// P3 composite write for the SQLite mirror (contract §2): guarded state +
// item replace + item deletes inside ONE SQLite transaction. Split from the
// M1 file to keep that file byte-stable.

import (
	"context"
	"database/sql"
)

// CommitPhase3 is the atomic P3 write: guarded state + item replace + item
// deletes land together or not at all. guard == nil means unguarded.
func (s *sqliteStore) CommitPhase3(ctx context.Context, sess Session, deviceID, folderID string, st collectionState, guard *collectionState, items map[string]itemRow, deleteIDs []string) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if err := s.saveCollectionStateTx(ctx, tx, sess, deviceID, folderID, st, guard); err != nil {
		return err
	}
	// items != nil semantics (matching the PG mirror): an empty-but-present
	// map MUST clear the folder's items (a folder emptied by deletes), while
	// nil leaves the stored set untouched.
	if items != nil {
		if err := s.replaceItemsTx(ctx, tx, sess, deviceID, folderID, items); err != nil {
			return err
		}
	}
	if len(deleteIDs) > 0 {
		if err := s.deleteItemsTx(ctx, tx, sess, deviceID, folderID, deleteIDs); err != nil {
			return err
		}
	}
	return tx.tx.Commit()
}

// LoadCollectionState mirrors the collection-state read (sync_store.go).
func (s *sqliteStore) LoadCollectionState(ctx context.Context, sess Session, deviceID, folderID string) (collectionState, error) {
	return s.loadCollectionState(ctx, sess, deviceID, folderID)
}

// SaveCollectionState mirrors the unguarded upsert (sync_store.go).
func (s *sqliteStore) SaveCollectionState(ctx context.Context, sess Session, deviceID, folderID string, st collectionState) error {
	return s.saveCollectionState(ctx, sess, deviceID, folderID, st)
}

// LoadItems mirrors the item snapshot read (sync_store.go).
func (s *sqliteStore) LoadItems(ctx context.Context, sess Session, deviceID, folderID string) (map[string]itemRow, error) {
	return s.loadItems(ctx, sess, deviceID, folderID)
}

// ReplaceItemsAll mirrors the whole-set rewrite (sync_store.go).
func (s *sqliteStore) ReplaceItemsAll(ctx context.Context, sess Session, deviceID, folderID string, items map[string]itemRow) error {
	return s.replaceItems(ctx, sess, deviceID, folderID, items)
}

// DeleteItems mirrors the scoped item delete (sync_store.go).
func (s *sqliteStore) DeleteItems(ctx context.Context, sess Session, deviceID, folderID string, ids []string) error {
	return s.deleteItems(ctx, sess, deviceID, folderID, ids)
}

// ClaimGeneration is the seam-exposed #180 CAS (mirrors claimSyncGeneration
// from the M1 mirror file).
func (s *sqliteStore) ClaimGeneration(ctx context.Context, sess Session, deviceID, folderID string, oldEpoch, oldSeq, newSeq int64) (bool, error) {
	return s.claimSyncGeneration(ctx, sess, deviceID, folderID, oldEpoch, oldSeq, newSeq)
}

// UpsertDevice mirrors the device-store operation (store.go).
func (s *sqliteStore) UpsertDevice(ctx context.Context, sess Session, d Device) error {
	return s.upsertDevice(ctx, sess, d)
}

// GetDevice mirrors the device-store read (store.go).
func (s *sqliteStore) GetDevice(ctx context.Context, sess Session, deviceID string) (Device, error) {
	return s.getDevice(ctx, sess, deviceID)
}

// SetPolicyKey mirrors the provisioning acknowledge write (store.go).
func (s *sqliteStore) SetPolicyKey(ctx context.Context, sess Session, deviceID string, key int64, provisioned bool) error {
	return s.setPolicyKey(ctx, sess, deviceID, key, provisioned)
}

// GetPingConfig mirrors the Ping read (QA freeze §1 enumeration).
func (s *sqliteStore) GetPingConfig(ctx context.Context, sess Session, deviceID string) (int64, string, error) {
	return s.getPingConfig(ctx, sess, deviceID)
}

// SetPingConfig mirrors the Ping write (QA freeze §1 enumeration).
func (s *sqliteStore) SetPingConfig(ctx context.Context, sess Session, deviceID string, heartbeat int64, foldersJSON string) error {
	return s.setPingConfig(ctx, sess, deviceID, heartbeat, foldersJSON)
}

// LoadFolderSnapshot mirrors the FSync snapshot read (store.go).
func (s *sqliteStore) LoadFolderSnapshot(ctx context.Context, sess Session, deviceID string) ([]Folder, error) {
	return s.loadFolderSnapshot(ctx, sess, deviceID)
}

// ReplaceFolderSnapshot mirrors the FSync atomic snapshot write (store.go).
func (s *sqliteStore) ReplaceFolderSnapshot(ctx context.Context, sess Session, deviceID string, folders []Folder, changeSeq int64) error {
	return s.replaceFolderSnapshot(ctx, sess, deviceID, folders, changeSeq)
}

// NewSQLiteSyncStorage wraps a sqlitedb handle (sqlitedb.Open contract:
// foreign_keys enforced, busy timeout set) as the slice SyncStorage.
func NewSQLiteSyncStorage(h *sql.DB) SyncStorage {
	return newSQLiteStore(h)
}

// compile-time proof that the SQLite store satisfies the storage seam.
var _ SyncStorage = (*sqliteStore)(nil)

// NextFolderChangeSeq returns the next monotonic change_seq for a device's
// folder snapshot (max stored + 1; 1 when the device has no snapshot).
func (s *sqliteStore) NextFolderChangeSeq(ctx context.Context, sess Session, deviceID string) (int64, error) {
	var seq *int64
	if err := s.h.QueryRowContext(ctx,
		`SELECT max(change_seq) FROM mailbox_eas_folder_state
		  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID).Scan(&seq); err != nil {
		return 0, err
	}
	if seq == nil {
		return 1, nil
	}
	return *seq + 1, nil
}
