package api_test

// QA 阻断回归（pm-fe-login-compat-1）：SQLite 单引擎 legacy {SHA512-CRYPT} 凭据
// 有效密码登录在候选 4bc8e1d1 上 500 SESSION_CREATE_FAILED——根因＝S5 current_setting
// 恒 NULL 使凭据代触发器在 rehash 时必自增，而 Login n==1 分支持陈旧 CredentialVersion
// 建会话（WHERE 命中空集）。修复后语义：legacy 登录 200＋哈希升级读回＋会话绑定升级代；
// 旧代随自增失效；modern 正常；错密码拒；真改密使旧会话失效；CAS 并发护栏不弱化。
import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/api"
	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
	storepkg "github.com/bushixiucai/urmail/internal/store"
)

// openssl passwd -6 -salt abcsalt 'legacy-pass'（固定盐测试向量）
const legacyVector = "{SHA512-CRYPT}$6$abcsalt$FmX5TZMD0aV2Blfg7woOfa1CsBlNwYhwnA.JT3mwEZs8GPHRNHOkgPFxttSMewH7YMO2ClroIZ9U6zzyl6BFY0"

func newLegacyChainServer(t *testing.T) (*sql.DB, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlitedb.Open(ctx, filepath.Join(t.TempDir(), "legacy-chain.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := sqlitedb.Migrate(ctx, db, os.DirFS(filepath.Join("..", "..")), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	messages, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	engine := api.New(api.Options{SQLiteStore: db, Messages: messages, DevMode: true, MyHostname: "box.urmail.cn", PrimaryDomain: "urmail.cn", IMAPAddr: "127.0.0.1:1", SMTPAddr: "127.0.0.1:1", WebmailRenderKey: []byte("legacy-chain-key")})
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	return db, srv
}

func loginPanel(t *testing.T, srv *httptest.Server, email, password string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/v1/auth/login", strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`))
	if err != nil {
		t.Fatalf("login %s: %v", email, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("login %s: %v", email, err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode login %s: %v", email, err)
	}
	return resp.StatusCode, body
}

func TestPanelLoginLegacyRehashChain(t *testing.T) {
	db, srv := newLegacyChainServer(t)
	ctx := context.Background()
	store := handlers.NewSQLiteAuthStore(db)

	// QA 种子原文：仅四列（credential_version 走默认 0）
	if _, err := db.ExecContext(ctx, `INSERT INTO users (email, password_hash, display_name, status) VALUES ('legacy@diag.test', '`+legacyVector+`', 'Legacy User', 'active')`); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}
	var cv0 int64
	if err := db.QueryRowContext(ctx, `SELECT credential_version FROM users WHERE email='legacy@diag.test'`).Scan(&cv0); err != nil || cv0 != 0 {
		t.Fatalf("seed cv=%d err=%v, want 0", cv0, err)
	}

	// ① legacy 有效凭据登录 → 200＋有效会话
	code, body := loginPanel(t, srv, "legacy@diag.test", "legacy-pass")
	if code != 200 {
		t.Fatalf("legacy login = %d body=%v, want 200", code, body)
	}
	token, _ := body["token"].(string)
	if token == "" {
		t.Fatal("legacy login issued no token")
	}

	// ② 升级后读回：哈希已换 argon2id、凭据代已自增、会话行绑定升级代
	var hashAfter string
	var cv1 int64
	if err := db.QueryRowContext(ctx, `SELECT password_hash,credential_version FROM users WHERE email='legacy@diag.test'`).Scan(&hashAfter, &cv1); err != nil {
		t.Fatalf("read-back: %v", err)
	}
	if !strings.HasPrefix(hashAfter, "$argon2id$v=19$") || strings.Contains(hashAfter, "{SHA512-CRYPT}") {
		t.Fatalf("hash not upgraded: %s", hashAfter[:24])
	}
	if cv1 != cv0+1 {
		t.Fatalf("credential_version=%d, want %d", cv1, cv0+1)
	}
	var sessCV int64
	if err := db.QueryRowContext(ctx, `SELECT credential_version FROM sessions WHERE id=?`, middleware.HashSessionToken(token)).Scan(&sessCV); err != nil {
		t.Fatalf("session row missing: %v", err)
	}
	if sessCV != cv1 {
		t.Fatalf("session cv=%d, want upgraded %d", sessCV, cv1)
	}

	// ③ 升级后同一口令再登录（读回哈希校验）→ 仍 200
	if code, _ = loginPanel(t, srv, "legacy@diag.test", "legacy-pass"); code != 200 {
		t.Fatalf("post-upgrade login = %d, want 200", code)
	}

	// ④ modern（argon2id）凭据正常登录；错误密码拒
	modernHash, hashErr := panelpassword.Hash("modern-password-16x")
	if hashErr != nil {
		t.Fatalf("modern hash: %v", hashErr)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (email, password_hash, display_name, status) VALUES ('modern@diag.test', '`+modernHash+`', 'Modern User', 'active')`); err != nil {
		t.Fatalf("seed modern: %v", err)
	}
	if code, _ = loginPanel(t, srv, "modern@diag.test", "modern-password-16x"); code != 200 {
		t.Fatalf("modern login = %d, want 200", code)
	}
	if code, b := loginPanel(t, srv, "modern@diag.test", "wrong-password-16xx"); code != 401 {
		t.Fatalf("wrong password = %d body=%v, want 401", code, b)
	}

	// ⑤ 真改密（UpdateUserPassword）→ 凭据代自增 → 该用户旧会话全部失效（/auth/check 语义＝GetSessionByID 空集）
	var modernID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM users WHERE email='modern@diag.test'`).Scan(&modernID); err != nil {
		t.Fatalf("read modern id: %v", err)
	}
	newHash, hashErr := panelpassword.Hash("rotated-password-16x")
	if hashErr != nil {
		t.Fatalf("rotate hash: %v", hashErr)
	}
	if err := store.UpdateUserPassword(ctx, storepkg.UpdateUserPasswordParams{ID: modernID, PasswordHash: newHash}); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	var liveAfter int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions s JOIN users u ON u.id=s.user_id AND u.status='active' WHERE u.email='modern@diag.test' AND s.credential_version=u.credential_version`).Scan(&liveAfter); err != nil {
		t.Fatalf("count live sessions: %v", err)
	}
	if liveAfter != 0 {
		t.Fatalf("rotated user still has %d live sessions, want 0", liveAfter)
	}

	// ⑥ 并发护栏不弱化：PlatformRehashPanelPassword 的 ExpectedHash CAS——陈旧哈希改写必须 0 行
	var upgradedHash string
	if err := db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE email='legacy@diag.test'`).Scan(&upgradedHash); err != nil {
		t.Fatalf("read upgraded hash: %v", err)
	}
	staleHash := legacyVector
	n, casErr := store.PlatformRehashPanelPassword(ctx, storepkg.PlatformRehashPanelPasswordParams{UserID: mustUserID(t, db, "legacy@diag.test"), ExpectedHash: staleHash, PasswordHash: upgradedHash})
	if casErr != nil {
		t.Fatalf("stale CAS: %v", casErr)
	}
	if n != 0 {
		t.Fatalf("stale-hash CAS rows=%d, want 0 (并发护栏不得弱化)", n)
	}
}

func mustUserID(t *testing.T, db *sql.DB, email string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(), `SELECT id FROM users WHERE email=?`, email).Scan(&id); err != nil {
		t.Fatalf("read id %s: %v", email, err)
	}
	return id
}
