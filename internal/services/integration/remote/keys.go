package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 密钥状态。
const (
	KeyActive   = "active"
	KeyRetiring = "retiring"
	KeyRevoked  = "revoked"
)

// DefaultRotationGrace 是轮换后旧公钥仍应被远程服务接受的宽限期。
const DefaultRotationGrace = 24 * time.Hour

// KeyInfo 是密钥的公开视图（不含私钥）。
type KeyInfo struct {
	KeyID     string     `json:"key_id"`
	PublicKey string     `json:"public_key"` // base64（标准编码）
	State     string     `json:"state"`
	RetireAt  *time.Time `json:"retire_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// KeyManager 管理应用 / 租户级的 Ed25519 签名密钥。私钥经 secrets.Box 加密落库。
type KeyManager struct {
	store *Store
	box   *secrets.Box
	now   func() time.Time
}

// ErrNoMasterKey 表示没有主密钥（secrets.Box 为 nil）：签名私钥只能以主密钥封装后落库，
// 因此此时既不生成也不解封任何私钥（fail-closed，绝不明文落库）。
var ErrNoMasterKey = errors.New("remote: master key is required to store or use signing keys")

// NewKeyManager 创建密钥管理器。box 为空时所有需要私钥的操作返回 ErrNoMasterKey（不会降级为明文）；
// 生产装配（cmd/urmaild buildM3Runtime）在没有主密钥时根本不创建远程服务。
func NewKeyManager(store *Store, box *secrets.Box) *KeyManager {
	return &KeyManager{store: store, box: box, now: time.Now}
}

func newKeyID(now time.Time) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "k" + now.UTC().Format("20060102") + "-" + hex.EncodeToString(b[:]), nil
}

func (m *KeyManager) generate(now time.Time) (keyID string, pub ed25519.PublicKey, sealed string, err error) {
	if m.box == nil {
		return "", nil, "", ErrNoMasterKey
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, "", err
	}
	if keyID, err = newKeyID(now); err != nil {
		return "", nil, "", err
	}
	sealed, err = m.box.EncryptString(base64.RawStdEncoding.EncodeToString(priv.Seed()))
	if err != nil {
		return "", nil, "", err
	}
	return keyID, pub, sealed, nil
}

func (m *KeyManager) openPrivate(sealed string) (ed25519.PrivateKey, error) {
	if m.box == nil {
		return nil, ErrNoMasterKey
	}
	plain, err := m.box.DecryptString(sealed)
	if err != nil {
		return nil, err
	}
	seed, err := base64.RawStdEncoding.DecodeString(plain)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("remote: stored signing key is corrupt")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ActiveSigner 返回当前 active 密钥的 ID 与私钥；没有时自动生成第一把。
func (m *KeyManager) ActiveSigner(ctx context.Context, pluginID string) (string, ed25519.PrivateKey, error) {
	var keyID, sealed string
	err := m.store.tx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT key_id, private_sealed FROM integration.app_remote_keys
			WHERE tenant_id = $1 AND plugin_id = $2 AND state = 'active'`, plugin.BuiltinTenantID, pluginID).Scan(&keyID, &sealed)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id, pub, enc, gerr := m.generate(m.now())
		if gerr != nil {
			return gerr
		}
		// 并发首次创建：唯一索引保证只有一把 active，输家重读。
		tag, ierr := tx.Exec(ctx, `INSERT INTO integration.app_remote_keys (tenant_id, plugin_id, key_id, public_key, private_sealed, state)
			VALUES ($1, $2, $3, $4, $5, 'active') ON CONFLICT DO NOTHING`, plugin.BuiltinTenantID, pluginID, id, []byte(pub), enc)
		if ierr != nil {
			return ierr
		}
		if tag.RowsAffected() == 1 {
			keyID, sealed = id, enc
			return nil
		}
		return tx.QueryRow(ctx, `SELECT key_id, private_sealed FROM integration.app_remote_keys
			WHERE tenant_id = $1 AND plugin_id = $2 AND state = 'active'`, plugin.BuiltinTenantID, pluginID).Scan(&keyID, &sealed)
	})
	if err != nil {
		return "", nil, err
	}
	priv, err := m.openPrivate(sealed)
	if err != nil {
		return "", nil, err
	}
	return keyID, priv, nil
}

// List 返回应用的密钥（含 retiring；revoked 也列出便于审计）。
func (m *KeyManager) List(ctx context.Context, pluginID string) ([]KeyInfo, error) {
	if _, _, err := m.ActiveSigner(ctx, pluginID); err != nil {
		return nil, err
	}
	out := []KeyInfo{}
	err := m.store.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key_id, public_key, state, retire_at, revoked_at, created_at FROM integration.app_remote_keys
			WHERE tenant_id = $1 AND plugin_id = $2 ORDER BY id DESC LIMIT 20`, plugin.BuiltinTenantID, pluginID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k KeyInfo
			var pub []byte
			if err := rows.Scan(&k.KeyID, &pub, &k.State, &k.RetireAt, &k.RevokedAt, &k.CreatedAt); err != nil {
				return err
			}
			k.PublicKey = base64.StdEncoding.EncodeToString(pub)
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

// Rotate 生成新 active 密钥；旧 active 变为 retiring，宽限期（grace）后不应再被远程服务接受。
func (m *KeyManager) Rotate(ctx context.Context, pluginID string, by int64, grace time.Duration) (KeyInfo, error) {
	if grace <= 0 {
		grace = DefaultRotationGrace
	}
	now := m.now()
	id, pub, sealed, err := m.generate(now)
	if err != nil {
		return KeyInfo{}, err
	}
	var byArg any
	if by > 0 {
		byArg = by
	}
	info := KeyInfo{KeyID: id, PublicKey: base64.StdEncoding.EncodeToString(pub), State: KeyActive, CreatedAt: now}
	err = m.store.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE integration.app_remote_keys SET state = 'retiring', retire_at = $3
			WHERE tenant_id = $1 AND plugin_id = $2 AND state = 'active'`, plugin.BuiltinTenantID, pluginID, now.Add(grace)); err != nil {
			return err
		}
		// 宽限期已过的 retiring 密钥直接标记撤销，避免长期堆积。
		if _, err := tx.Exec(ctx, `UPDATE integration.app_remote_keys SET state = 'revoked', revoked_at = $3
			WHERE tenant_id = $1 AND plugin_id = $2 AND state = 'retiring' AND retire_at <= $3`, plugin.BuiltinTenantID, pluginID, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO integration.app_remote_keys (tenant_id, plugin_id, key_id, public_key, private_sealed, state, created_by)
			VALUES ($1, $2, $3, $4, $5, 'active', $6)`, plugin.BuiltinTenantID, pluginID, id, []byte(pub), sealed, byArg)
		return err
	})
	return info, err
}

// Revoke 立即撤销一把密钥。撤销 active 密钥后下一次调用会自动生成新密钥。
func (m *KeyManager) Revoke(ctx context.Context, pluginID, keyID string) error {
	return m.store.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.app_remote_keys SET state = 'revoked', revoked_at = now()
			WHERE tenant_id = $1 AND plugin_id = $2 AND key_id = $3 AND state <> 'revoked'`, plugin.BuiltinTenantID, pluginID, keyID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}
