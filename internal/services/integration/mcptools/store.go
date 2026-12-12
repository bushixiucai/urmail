package mcptools

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 确认流程的取值。
const (
	ConfirmPending  = "pending"
	ConfirmApproved = "approved"
	ConfirmDenied   = "denied"
	ConfirmExecuted = "executed"
	ConfirmExpired  = "expired"

	// ConfirmTTL 是待确认记录的有效期。
	ConfirmTTL = 10 * time.Minute
	// MaxPendingPerMailbox 限制一个邮箱同时存在的待确认调用数，防止 MCP 客户端刷屏式骚扰成员。
	MaxPendingPerMailbox = 10
	// MaxConfirmArgsBytes 是待确认记录保存的参数上限。
	MaxConfirmArgsBytes = 64 << 10
)

// 确认流程的错误。
var (
	ErrConfirmNotFound  = errors.New("mcptools: confirmation not found")
	ErrConfirmState     = errors.New("mcptools: confirmation is not in a decidable state")
	ErrTooManyPending   = errors.New("mcptools: too many pending confirmations")
	ErrConfirmNotUsable = errors.New("mcptools: confirmation cannot be used for this call")
)

// Confirmation 是一条待确认（破坏性）工具调用。
type Confirmation struct {
	ConfirmID  string          `json:"confirm_id"`
	MailboxID  int64           `json:"mailbox_id"`
	PluginID   string          `json:"plugin_id"`
	ToolID     string          `json:"tool_id"`
	Risk       string          `json:"risk"`
	ArgsSHA256 string          `json:"args_sha256"`
	Args       json.RawMessage `json:"args,omitempty"`
	Summary    string          `json:"summary"`
	// AuthType 是发起请求的 MCP 凭据类型（pat / oauth），只用于让成员判断请求来源；旧记录为空串。
	AuthType  string     `json:"auth_type"`
	Status    string     `json:"status"`
	ExpiresAt time.Time  `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// ConfirmStore 是 integration.mcp_tool_confirmations 的 PostgreSQL 存储。
type ConfirmStore struct {
	pool *pgxpool.Pool
}

// NewConfirmStore 创建存储。
func NewConfirmStore(pool *pgxpool.Pool) *ConfirmStore { return &ConfirmStore{pool: pool} }

func (s *ConfirmStore) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(plugin.BuiltinTenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const confirmColumns = `confirm_id, mailbox_id, plugin_id, tool_id, risk, args_sha256, args, summary, auth_type, status, expires_at, created_at, decided_at`

func scanConfirmation(row pgx.Row) (Confirmation, error) {
	var c Confirmation
	var args []byte
	err := row.Scan(&c.ConfirmID, &c.MailboxID, &c.PluginID, &c.ToolID, &c.Risk, &c.ArgsSHA256, &args, &c.Summary, &c.AuthType,
		&c.Status, &c.ExpiresAt, &c.CreatedAt, &c.DecidedAt)
	c.Args = json.RawMessage(args)
	return c, err
}

// CanonicalArgs 返回参数的规范化 JSON（键排序、数字保持原样）及其 SHA-256，
// 用于把「成员确认的内容」与「实际执行的内容」绑定。
func CanonicalArgs(raw json.RawMessage) (canonical []byte, sha string, err error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, "", err
	}
	if dec.More() {
		return nil, "", errors.New("trailing data after JSON value")
	}
	canonical, err = json.Marshal(v) // map 键按字典序输出
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(canonical)
	return canonical, hex.EncodeToString(sum[:]), nil
}

// Create 登记一条待确认调用。同一邮箱待确认数超过上限时返回 ErrTooManyPending。
func (s *ConfirmStore) Create(ctx context.Context, c Confirmation, now time.Time) (Confirmation, error) {
	var idb [12]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return Confirmation{}, err
	}
	c.ConfirmID = "mc_" + hex.EncodeToString(idb[:])
	c.Status = ConfirmPending
	c.ExpiresAt = now.Add(ConfirmTTL)
	if len(c.Args) == 0 {
		c.Args = json.RawMessage(`{}`)
	}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var pending int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM integration.mcp_tool_confirmations
			WHERE tenant_id = $1 AND mailbox_id = $2 AND status = 'pending' AND expires_at > $3`,
			plugin.BuiltinTenantID, c.MailboxID, now).Scan(&pending); err != nil {
			return err
		}
		if pending >= MaxPendingPerMailbox {
			return ErrTooManyPending
		}
		return tx.QueryRow(ctx, `INSERT INTO integration.mcp_tool_confirmations
			(tenant_id, confirm_id, mailbox_id, plugin_id, tool_id, risk, args_sha256, args, summary, auth_type, status, expires_at, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'pending',$11,$12) RETURNING created_at`,
			plugin.BuiltinTenantID, c.ConfirmID, c.MailboxID, c.PluginID, c.ToolID, c.Risk, c.ArgsSHA256, []byte(c.Args), c.Summary, c.AuthType, c.ExpiresAt, now).Scan(&c.CreatedAt)
	})
	return c, err
}

// Get 读取属于该邮箱的确认记录（他人的记录一律视为不存在）。过期的 pending / approved 视为 expired。
func (s *ConfirmStore) Get(ctx context.Context, mailboxID int64, confirmID string, now time.Time) (Confirmation, error) {
	var c Confirmation
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var err error
		c, err = scanConfirmation(tx.QueryRow(ctx, `SELECT `+confirmColumns+` FROM integration.mcp_tool_confirmations
			WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = $3`, plugin.BuiltinTenantID, mailboxID, confirmID))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Confirmation{}, ErrConfirmNotFound
	}
	if err != nil {
		return Confirmation{}, err
	}
	if (c.Status == ConfirmPending || c.Status == ConfirmApproved) && !now.Before(c.ExpiresAt) {
		c.Status = ConfirmExpired
	}
	return c, nil
}

// ListOpen 列出该邮箱未过期的 pending / approved 记录（最新在前）。
func (s *ConfirmStore) ListOpen(ctx context.Context, mailboxID int64, now time.Time) ([]Confirmation, error) {
	out := []Confirmation{}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+confirmColumns+` FROM integration.mcp_tool_confirmations
			WHERE tenant_id = $1 AND mailbox_id = $2 AND status IN ('pending','approved') AND expires_at > $3
			ORDER BY created_at DESC LIMIT 50`, plugin.BuiltinTenantID, mailboxID, now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanConfirmation(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// Decide 由成员本人批准或拒绝一条待确认调用。只有未过期的 pending 记录可被决定。
func (s *ConfirmStore) Decide(ctx context.Context, mailboxID int64, confirmID string, approve bool, now time.Time) (Confirmation, error) {
	status := ConfirmDenied
	if approve {
		status = ConfirmApproved
	}
	var c Confirmation
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var err error
		c, err = scanConfirmation(tx.QueryRow(ctx, `UPDATE integration.mcp_tool_confirmations SET status = $4, decided_at = $5
			WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = $3 AND status = 'pending' AND expires_at > $5
			RETURNING `+confirmColumns, plugin.BuiltinTenantID, mailboxID, confirmID, status, now))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, gerr := s.Get(ctx, mailboxID, confirmID, now); errors.Is(gerr, ErrConfirmNotFound) {
			return Confirmation{}, ErrConfirmNotFound
		}
		return Confirmation{}, ErrConfirmState
	}
	return c, err
}

// Consume 原子地把一条已批准的记录标记为已执行（一次性）。只有当邮箱 / 应用 / 工具 / 参数哈希全部匹配
// 且未过期时才成功；任何一项不匹配都不会消耗记录。
func (s *ConfirmStore) Consume(ctx context.Context, mailboxID int64, confirmID, pluginID, toolID, argsSHA string, now time.Time) error {
	var n int64
	err := s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.mcp_tool_confirmations SET status = 'executed', executed_at = $7, args = '{}'::jsonb
			WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = $3 AND plugin_id = $4 AND tool_id = $5
			  AND args_sha256 = $6 AND status = 'approved' AND expires_at > $7`,
			plugin.BuiltinTenantID, mailboxID, confirmID, pluginID, toolID, argsSHA, now)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConfirmNotUsable
	}
	return nil
}

// Purge 删除已过期超过一天的记录（含参数明文）。
func (s *ConfirmStore) Purge(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM integration.mcp_tool_confirmations WHERE tenant_id = $1 AND expires_at < $2`,
			plugin.BuiltinTenantID, now.Add(-24*time.Hour))
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	return n, err
}
