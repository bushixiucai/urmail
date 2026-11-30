package eas

// PG Ping storage adapter over the generated sqlc queries (QA freeze §1
// enumeration: the Ping write anchor is SetMailboxEASPingConfig — heartbeat
// and registered folders ride the devices row; the read anchor is
// GetMailboxEASPingConfig). MailboxEASPingCollectionChanged stays PG-only
// (mailbox_changes face, not ported per contract §1 — slice Ping change
// detection uses the MailSource fingerprint comparison).

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
)

func easPingScope(ctx context.Context, sess Session) context.Context {
	return isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopeTenant, TenantID: sess.TenantID})
}

func getPingConfigPG(ctx context.Context, pool *db.Pool, sess Session, deviceID string) (int64, string, error) {
	row, err := db.Queries(pool.Pool).GetMailboxEASPingConfig(easPingScope(ctx, sess), store.GetMailboxEASPingConfigParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, DeviceID: deviceID})
	if err != nil {
		return 0, "", err
	}
	return int64(row.PingHeartbeat), string(row.PingFolders), nil
}

func setPingConfigPG(ctx context.Context, pool *db.Pool, sess Session, deviceID string, heartbeat int64, foldersJSON string) error {
	hb, err := validatePingHeartbeat(heartbeat)
	if err != nil {
		return err
	}
	_, err = db.Queries(pool.Pool).SetMailboxEASPingConfig(easPingScope(ctx, sess), store.SetMailboxEASPingConfigParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, DeviceID: deviceID, PingHeartbeat: hb, PingFolders: json.RawMessage(foldersJSON)})
	return err
}

// stringID mirrors the guard-lock string encoding of tenant/mailbox ids used
// by the generated EAS queries.

// validatePingHeartbeat mirrors the Ping protocol clamp (1..3600) at the
// storage boundary so the int32 heartbeat column can never be overflowed.
func validatePingHeartbeat(heartbeat int64) (int32, error) {
	if heartbeat < 1 || heartbeat > maxHeartbeatSeconds {
		return 0, fmt.Errorf("eas: ping heartbeat %d outside 1..%d", heartbeat, maxHeartbeatSeconds)
	}
	return int32(heartbeat), nil
}
