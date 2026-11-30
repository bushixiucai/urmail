package eas

// SQLite slice storage for the EAS sync state, a 1:1 mirror of
// sync_store.go/store.go (pm-eas-sqlite-impl-1, contract v4 §1/§2): the six
// SyncStateStore operations plus device, ping-config and folder-snapshot
// operations, every statement naming tenant_id and mailbox_id explicitly
// (?N placeholders) and every scan a plain column — no pgtype. PG files are
// untouched; the slice runtime uses this file only.

import (
	"context"
	"database/sql"
	"errors"
)

// sqliteStore is the slice-runtime storage handle. The handle carries the
// sqlitedb pragma contract (foreign_keys enforced) from sqlitedb.Open.
type sqliteStore struct {
	h *sql.DB
}

func newSQLiteStore(h *sql.DB) *sqliteStore { return &sqliteStore{h: h} }

// sqliteTx mirrors the pgx.Tx seam the guarded P3 write needs.
type sqliteTx struct{ tx *sql.Tx }

func (s *sqliteStore) beginImmediate(ctx context.Context) (*sqliteTx, error) {
	// database/sql opens its own transaction; SQLite serializes writers at
	// commit time, and the sqlitedb busy_timeout (5s) plus the caller-side
	// bounded retry (contract §4 BUSY row) covers contention. The P3 guarded
	// write stays atomic inside this single transaction.
	tx, err := s.h.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &sqliteTx{tx: tx}, nil
}

func sqliteNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// ---- collection state (six-operation seam, contract §2) ----

func (s *sqliteStore) loadCollectionState(ctx context.Context, sess Session, deviceID, folderID string) (collectionState, error) {
	var st collectionState
	err := s.h.QueryRowContext(ctx,
		`SELECT sync_epoch, change_seq, uid_validity
			  FROM mailbox_eas_collection_state
			 WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3 AND folder_id = ?4`,
		sess.TenantID, sess.MailboxID, deviceID, folderID).Scan(&st.Epoch, &st.ChangeSeq, &st.UIDValidity)
	if sqliteNoRows(err) {
		return collectionState{}, ErrNotFound
	}
	return st, err
}

func (s *sqliteStore) saveCollectionState(ctx context.Context, sess Session, deviceID, folderID string, st collectionState) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if err := s.saveCollectionStateTx(ctx, tx, sess, deviceID, folderID, st, nil); err != nil {
		return err
	}
	return tx.tx.Commit()
}

// saveCollectionStateGuarded is the P3 fingerprint write (contract §2
// SaveCollectionStateGuarded): one immediate transaction; a superseded
// generation drops the whole snapshot (ErrGenerationSuperseded, fail-closed).
func (s *sqliteStore) saveCollectionStateGuarded(ctx context.Context, sess Session, deviceID, folderID string, st collectionState, guard collectionState) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if err := s.saveCollectionStateTx(ctx, tx, sess, deviceID, folderID, st, &guard); err != nil {
		return err
	}
	return tx.tx.Commit()
}

func (s *sqliteStore) saveCollectionStateTx(ctx context.Context, tx *sqliteTx, sess Session, deviceID, folderID string, st collectionState, guard *collectionState) error {
	// 1:1 mirror of the guarded write: with a generation guard the snapshot
	// only lands while the claiming generation still owns the row; a
	// superseded write is dropped entirely (ErrGenerationSuperseded).
	if guard == nil {
		_, err := tx.tx.ExecContext(ctx,
			`INSERT INTO mailbox_eas_collection_state
				   (tenant_id, mailbox_id, device_id, folder_id, sync_epoch, change_seq, uid_validity)
				 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
				 ON CONFLICT (tenant_id, mailbox_id, device_id, folder_id) DO UPDATE SET
				   sync_epoch = EXCLUDED.sync_epoch,
				   change_seq = EXCLUDED.change_seq,
				   uid_validity = EXCLUDED.uid_validity,
				   updated_at = CAST(strftime('%s','now') AS INTEGER)*1000000`,
			sess.TenantID, sess.MailboxID, deviceID, folderID, st.Epoch, st.ChangeSeq, st.UIDValidity)
		return err
	}
	res, err := tx.tx.ExecContext(ctx,
		`INSERT INTO mailbox_eas_collection_state
			   (tenant_id, mailbox_id, device_id, folder_id, sync_epoch, change_seq, uid_validity)
			 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
			 ON CONFLICT (tenant_id, mailbox_id, device_id, folder_id) DO UPDATE SET
			   sync_epoch = EXCLUDED.sync_epoch,
			   change_seq = EXCLUDED.change_seq,
			   uid_validity = EXCLUDED.uid_validity,
			   updated_at = CAST(strftime('%s','now') AS INTEGER)*1000000
			 WHERE mailbox_eas_collection_state.sync_epoch = ?8
			   AND mailbox_eas_collection_state.change_seq = ?9`,
		sess.TenantID, sess.MailboxID, deviceID, folderID, st.Epoch, st.ChangeSeq, st.UIDValidity,
		guard.Epoch, guard.ChangeSeq)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrGenerationSuperseded
	}
	return nil
}

func (s *sqliteStore) loadItems(ctx context.Context, sess Session, deviceID, folderID string) (map[string]itemRow, error) {
	rows, err := s.h.QueryContext(ctx,
		`SELECT item_id, fingerprint
			   FROM mailbox_eas_item_state
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3 AND folder_id = ?4`,
		sess.TenantID, sess.MailboxID, deviceID, folderID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]itemRow{}
	for rows.Next() {
		var r itemRow
		if err := rows.Scan(&r.ItemID, &r.Fingerprint); err != nil {
			return nil, err
		}
		out[r.ItemID] = r
	}
	return out, rows.Err()
}

func (s *sqliteStore) replaceItems(ctx context.Context, sess Session, deviceID, folderID string, items map[string]itemRow) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if err := s.replaceItemsTx(ctx, tx, sess, deviceID, folderID, items); err != nil {
		return err
	}
	return tx.tx.Commit()
}

func (s *sqliteStore) replaceItemsTx(ctx context.Context, tx *sqliteTx, sess Session, deviceID, folderID string, items map[string]itemRow) error {
	// delete-all + insert, same semantics as the PG mirror (contract §2).
	if _, err := tx.tx.ExecContext(ctx,
		`DELETE FROM mailbox_eas_item_state
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3 AND folder_id = ?4`,
		sess.TenantID, sess.MailboxID, deviceID, folderID); err != nil {
		return err
	}
	for id, r := range items {
		if _, err := tx.tx.ExecContext(ctx,
			`INSERT INTO mailbox_eas_item_state
				   (tenant_id, mailbox_id, device_id, folder_id, item_id, fingerprint)
				 VALUES (?1, ?2, ?3, ?4, ?5, ?6)`,
			sess.TenantID, sess.MailboxID, deviceID, folderID, id, r.Fingerprint); err != nil {
			return err
		}
	}
	return nil
}

func (s *sqliteStore) deleteItems(ctx context.Context, sess Session, deviceID, folderID string, ids []string) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if err := s.deleteItemsTx(ctx, tx, sess, deviceID, folderID, ids); err != nil {
		return err
	}
	return tx.tx.Commit()
}

func (s *sqliteStore) deleteItemsTx(ctx context.Context, tx *sqliteTx, sess Session, deviceID, folderID string, ids []string) error {
	for _, id := range ids {
		if _, err := tx.tx.ExecContext(ctx,
			`DELETE FROM mailbox_eas_item_state
				  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3 AND folder_id = ?4 AND item_id = ?5`,
			sess.TenantID, sess.MailboxID, deviceID, folderID, id); err != nil {
			return err
		}
	}
	return nil
}

// claimSyncGeneration is the #180 concurrency anti-duplication CAS: the
// generation is consumed iff the caller's (epoch, seq) still owns the row —
// committed or not, a replay of the same key finds 0 rows (InvalidKey).
func (s *sqliteStore) claimSyncGeneration(ctx context.Context, sess Session, deviceID, folderID string, oldEpoch, oldSeq, newSeq int64) (bool, error) {
	res, err := s.h.ExecContext(ctx,
		`UPDATE mailbox_eas_collection_state
		    SET change_seq = ?5, updated_at = CAST(strftime('%s','now') AS INTEGER)*1000000
		  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3 AND folder_id = ?4
		    AND sync_epoch = ?6 AND change_seq = ?7`,
		sess.TenantID, sess.MailboxID, deviceID, folderID, newSeq, oldEpoch, oldSeq)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ---- devices (contract §1: provisioning/policy/ping state, application-
// layer tenant binding replacing PG current_setting/RLS) ----

func (s *sqliteStore) upsertDevice(ctx context.Context, sess Session, d Device) error {
	_, err := s.h.ExecContext(ctx,
		`INSERT INTO mailbox_eas_devices
			   (tenant_id, mailbox_id, device_id, protocol_version, user_agent, last_seen_at)
			 VALUES (?1, ?2, ?3, ?4, ?5, CAST(strftime('%s','now') AS INTEGER)*1000000)
			 ON CONFLICT (tenant_id, mailbox_id, device_id) DO UPDATE SET
			   protocol_version = EXCLUDED.protocol_version,
			   user_agent = EXCLUDED.user_agent,
			   last_seen_at = CAST(strftime('%s','now') AS INTEGER)*1000000`,
		sess.TenantID, sess.MailboxID, d.DeviceID, d.ProtocolVersion, d.UserAgent)
	return err
}

func (s *sqliteStore) getDevice(ctx context.Context, sess Session, deviceID string) (Device, error) {
	var d Device
	err := s.h.QueryRowContext(ctx,
		`SELECT device_id, protocol_version, user_agent, policy_key, provisioned
			   FROM mailbox_eas_devices
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID).Scan(&d.DeviceID, &d.ProtocolVersion, &d.UserAgent, &d.PolicyKey, &d.Provisioned)
	if sqliteNoRows(err) {
		return Device{}, ErrNotFound
	}
	return d, err
}

func (s *sqliteStore) setPolicyKey(ctx context.Context, sess Session, deviceID string, key int64, provisioned bool) error {
	res, err := s.h.ExecContext(ctx,
		`UPDATE mailbox_eas_devices
		    SET policy_key = ?4, provisioned = ?5, last_seen_at = CAST(strftime('%s','now') AS INTEGER)*1000000
		  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID, key, provisioned)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// getPingConfig / setPingConfig are the Ping storage operations the QA freeze
// required to be enumerated (store.go:96 UPDATE anchor = SetMailboxEASPingConfig:
// heartbeat + registered folders ride the devices row).
func (s *sqliteStore) getPingConfig(ctx context.Context, sess Session, deviceID string) (heartbeat int64, foldersJSON string, err error) {
	err = s.h.QueryRowContext(ctx,
		`SELECT ping_heartbeat, ping_folders
			   FROM mailbox_eas_devices
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID).Scan(&heartbeat, &foldersJSON)
	if sqliteNoRows(err) {
		return 0, "", ErrNotFound
	}
	return heartbeat, foldersJSON, err
}

func (s *sqliteStore) setPingConfig(ctx context.Context, sess Session, deviceID string, heartbeat int64, foldersJSON string) error {
	res, err := s.h.ExecContext(ctx,
		`UPDATE mailbox_eas_devices
		    SET ping_heartbeat = ?4, ping_folders = ?5, last_seen_at = CAST(strftime('%s','now') AS INTEGER)*1000000
		  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID, heartbeat, foldersJSON)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- folder snapshot (FSync: full-hierarchy resync per contract §1) ----

func (s *sqliteStore) loadFolderSnapshot(ctx context.Context, sess Session, deviceID string) ([]Folder, error) {
	rows, err := s.h.QueryContext(ctx,
		`SELECT folder_id, parent_id, display_name, folder_type, folder_class
			   FROM mailbox_eas_folder_state
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3
			  ORDER BY id`,
		sess.TenantID, sess.MailboxID, deviceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Folder
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.DisplayName, &f.Type, &f.Class); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *sqliteStore) replaceFolderSnapshot(ctx context.Context, sess Session, deviceID string, folders []Folder, changeSeq int64) error {
	tx, err := s.beginImmediate(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.tx.Rollback() }()
	if _, err := tx.tx.ExecContext(ctx,
		`DELETE FROM mailbox_eas_folder_state
			  WHERE tenant_id = ?1 AND mailbox_id = ?2 AND device_id = ?3`,
		sess.TenantID, sess.MailboxID, deviceID); err != nil {
		return err
	}
	for _, f := range folders {
		if _, err := tx.tx.ExecContext(ctx,
			`INSERT INTO mailbox_eas_folder_state
				   (tenant_id, mailbox_id, device_id, folder_id, parent_id,
				    display_name, folder_type, folder_class, change_seq)
				 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`,
			sess.TenantID, sess.MailboxID, deviceID, f.ID, f.ParentID, f.DisplayName, f.Type, f.Class, changeSeq); err != nil {
			return err
		}
	}
	return tx.tx.Commit()
}

// pragmaCheck re-asserts the sqlitedb pragma contract on the handle (the
// slice store must never run without foreign_keys; sqlitedb.Open enforces
// the hook, and this guard makes a bare handle fail loudly in tests).
func (s *sqliteStore) pragmaCheck(ctx context.Context) error {
	var fk string
	if err := s.h.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		return err
	}
	if fk != "1" {
		return errors.New("sqlite eas store: foreign_keys not enforced (want 1; use sqlitedb.Open)")
	}
	return nil
}
