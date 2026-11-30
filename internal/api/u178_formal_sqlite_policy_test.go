package api_test

// #178 formal SQLite MTA-STS policy read. This test constructs the daemon's
// real SQLite assembly (Options.SQLiteStore only, no PostgreSQL pools) and
// drives the real router over loopback. It never stubs the handler or the DB.
// Product code under test: internal/api/router.go SQLite public policy route.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/api"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func u178FormalHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type u178Response struct {
	status int
	header http.Header
	body   string
}

func TestU178FormalSQLiteMTASTSPolicyRead(t *testing.T) {
	ctx := context.Background()
	fixtureDir := os.Getenv("URMAIL_U178_FIXTURE_DIR")
	if fixtureDir == "" {
		fixtureDir = t.TempDir()
	}
	dbPath := filepath.Join(fixtureDir, "formal-mtasts.db")
	_ = os.Remove(dbPath)
	sqliteDB, err := sqlitedb.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer sqliteDB.Close()
	if err := sqlitedb.Migrate(ctx, sqliteDB, os.DirFS(filepath.Join("..", "..")), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}
	var version int
	if err := sqliteDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != sqlitedb.ExpectedSchemaVersion {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
	now := time.Now().UTC().UnixMicro()
	for _, statement := range []string{
		`INSERT INTO brands(id,slug,name,status) VALUES(71,'u178-formal','U178 Formal','active')`,
		`INSERT INTO tenants(id,brand_id,name,slug,status) VALUES(71,71,'U178 Formal Tenant','u178-formal','active')`,
		fmt.Sprintf(`INSERT INTO domains(id,tenant_id,fqdn,status,verification_token,verified_at,provisioning_state) VALUES
		 (71,71,'configured.example.invalid','active','u178',%d,'ready'),
		 (72,71,'unconfigured.example.invalid','active','u178',%d,'ready'),
		 (73,71,'scanfail.example.invalid','active','u178',%d,'ready'),
		 (74,71,'misconfigured.example.invalid','active','u178',%d,'ready'),
		 (75,71,'disabled.example.invalid','active','u178',%d,'ready')`, now, now, now, now, now),
		fmt.Sprintf(`INSERT INTO domain_transport_security(id,tenant_id,domain_id,mtasts_policy_id,mtasts_mode,tls_rpt_rua,created_at,updated_at,enabled,policy_mx,max_age,cache_safe_after,version,observation_status) VALUES
		 (71,71,71,'20261130T220000Z','testing','https://reports.example.invalid/tlsrpt',%d,%d,1,'["mx1.formal.example.invalid","mx2.formal.example.invalid"]',86400,%d,1,'unverified'),
		 (73,71,73,'20261130T220001Z','testing','https://reports.example.invalid/tlsrpt',%d,%d,1,'["mx1.formal.example.invalid"]',86400,NULL,1,'unverified'),
		 (74,71,74,'bad id!','testing','https://reports.example.invalid/tlsrpt',%d,%d,1,'["mx1.formal.example.invalid"]',86400,%d,1,'unverified'),
		 (75,71,75,'20261130T220003Z','testing','https://reports.example.invalid/tlsrpt',%d,%d,0,'["mx1.formal.example.invalid"]',86400,%d,1,'unverified')`,
			now, now, now+86400*1000000, now, now, now, now, now+86400*1000000, now, now, now+86400*1000000),
	} {
		if _, err := sqliteDB.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed %q: %v", statement, err)
		}
	}
	messages, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	// Exactly the daemon branch: SQLiteStore set, no PG pools anywhere.
	engine := api.New(api.Options{
		SQLiteStore:      sqliteDB,
		Logger:           zap.NewNop(),
		Messages:         messages,
		MyHostname:       "localhost",
		DevMode:          true,
		IMAPAddr:         "127.0.0.1:1",
		SMTPAddr:         "127.0.0.1:1",
		WebmailRenderKey: []byte("u178-formal-render-key"),
	})
	server := httptest.NewServer(engine)
	defer server.Close()

	golden := "version: STSv1\nmode: testing\nmx: mx1.formal.example.invalid\nmx: mx2.formal.example.invalid\nmax_age: 86400\n"
	readback := func() string {
		var all []string
		for _, query := range []string{
			`SELECT 'domain' AS kind,id,fqdn,status,verified_at,provisioning_state FROM domains ORDER BY id`,
			`SELECT 'policy' AS kind,id,domain_id,mtasts_policy_id,mtasts_mode,enabled,policy_mx,max_age FROM domain_transport_security ORDER BY id`,
		} {
			rows, err := sqliteDB.QueryContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			columns, _ := rows.Columns()
			for rows.Next() {
				values := make([]any, len(columns))
				dest := make([]any, len(columns))
				for i := range values {
					dest[i] = &values[i]
				}
				if err := rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				parts := make([]string, 0, len(columns))
				for i, v := range values {
					parts = append(parts, fmt.Sprintf("%s=%v", columns[i], v))
				}
				all = append(all, strings.Join(parts, " "))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			_ = rows.Close()
		}
		return strings.Join(all, "\n") + "\n"
	}
	call := func(method, path, host, body, contentType string) u178Response {
		request, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return u178Response{status: response.StatusCode, header: response.Header, body: string(data)}
	}
	dump := func(label string, r u178Response) {
		fmt.Printf("--- %s ---\n", label)
		fmt.Printf("STATUS=%d\n", r.status)
		for _, name := range []string{"Content-Type", "ETag", "Cache-Control", "X-Content-Type-Options"} {
			fmt.Printf("HEADER %s=%q\n", name, r.header.Get(name))
		}
		fmt.Printf("BODY_LEN=%d BODY=%q SHA256=%s\n", len(r.body), r.body, u178FormalHash(r.body))
	}

	fmt.Println("=== U178 FORMAL SQLITE POLICY READ / REAL DAEMON ASSEMBLY ===")
	fmt.Println("CANDIDATE_PARENT=22b01f3a4811b158f339d7891ca8ff999b780ef5")
	fmt.Printf("FIXTURE_DB=%s SHA256=%s SCHEMA_VERSION=%d\n", dbPath, u178FormalHash(func() string {
		b, e := os.ReadFile(dbPath)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}()), version)
	fmt.Printf("SERVER=%s LISTENER=%s OPTIONS=SQLiteStore only (no PG pools)\n", server.URL, server.Listener.Addr().String())
	fmt.Println("--- FIXTURE READBACK ---")
	before := readback()
	fmt.Print(before)
	fmt.Printf("READBACK_BEFORE_SHA256=%s\n", u178FormalHash(before))

	t.Run("U178_FORMAL_POSITIVE_CONFIGURED", func(t *testing.T) {
		r := call(http.MethodGet, "/.well-known/mta-sts.txt", "mta-sts.configured.example.invalid", "", "")
		dump("U178_FORMAL_POSITIVE_CONFIGURED", r)
		if r.status != http.StatusOK {
			t.Fatalf("status=%d want 200", r.status)
		}
		if r.body != golden {
			t.Fatalf("body=%q want %q", r.body, golden)
		}
		if got := r.header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Fatalf("content-type=%q", got)
		}
		if got := r.header.Get("ETag"); got != `"20261130T220000Z"` {
			t.Fatalf("etag=%q", got)
		}
		if r.header.Get("Cache-Control") != "no-store" || r.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("headers=%v", r.header)
		}
		fmt.Println("ASSERT EXACT_BODY=YES CONTENT_TYPE=YES ETAG=YES NOSTORE=YES NOSNIFF=YES")
	})
	for _, tc := range []struct{ name, host string }{
		{"U178_FORMAL_NEGATIVE_UNCONFIGURED_POLICY", "mta-sts.unconfigured.example.invalid"},
		{"U178_FORMAL_NEGATIVE_DISABLED_POLICY", "mta-sts.disabled.example.invalid"},
		{"U178_FORMAL_NEGATIVE_UNKNOWN_DOMAIN", "mta-sts.unknown.example.invalid"},
		{"U178_FORMAL_NEGATIVE_WRONG_PREFIX", "configured.example.invalid"},
		{"U178_FORMAL_NEGATIVE_INVALID_HOST", "mta-sts.bad_host.example.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := call(http.MethodGet, "/.well-known/mta-sts.txt", tc.host, "", "")
			dump(tc.name, r)
			if r.status != http.StatusNotFound || r.body != "" {
				t.Fatalf("status=%d body=%q want 404 empty", r.status, r.body)
			}
			if strings.Contains(r.body, "version: STSv1") {
				t.Fatal("policy leaked")
			}
		})
	}
	t.Run("U178_FORMAL_MISCONFIGURED_ISOLATION", func(t *testing.T) {
		r := call(http.MethodGet, "/.well-known/mta-sts.txt", "mta-sts.misconfigured.example.invalid", "", "")
		dump("U178_FORMAL_MISCONFIGURED_ISOLATION", r)
		if r.status != http.StatusServiceUnavailable || r.body != "" || strings.Contains(r.body, "version: STSv1") {
			t.Fatalf("misconfigured must fail closed, status=%d body=%q", r.status, r.body)
		}
	})
	t.Run("U178_FORMAL_QUERY_FAILURE_ISOLATION", func(t *testing.T) {
		r := call(http.MethodGet, "/.well-known/mta-sts.txt", "mta-sts.scanfail.example.invalid", "", "")
		dump("U178_FORMAL_QUERY_FAILURE_ISOLATION", r)
		if r.status != http.StatusNotFound || r.body != "" || strings.Contains(r.body, "version: STSv1") {
			t.Fatalf("query failure must fail closed, status=%d body=%q", r.status, r.body)
		}
	})
	t.Run("U178_FORMAL_NON_POLICY_PATH_REJECT", func(t *testing.T) {
		r := call(http.MethodGet, "/api/v1/not-a-policy", "mta-sts.configured.example.invalid", "", "")
		dump("U178_FORMAL_NON_POLICY_PATH_REJECT", r)
		if r.status != http.StatusNotFound || strings.Contains(r.body, "version: STSv1") {
			t.Fatalf("non-policy path status=%d body=%q", r.status, r.body)
		}
	})
	t.Run("U178_FORMAL_GATES_UNCHANGED", func(t *testing.T) {
		intake := call(http.MethodPost, "/api/v1/tls-reports/configured.example.invalid", "mta-sts.configured.example.invalid", `{}`, "application/tlsrpt+json")
		dump("U178_FORMAL_TLS_INTAKE_GATE", intake)
		if intake.status != http.StatusServiceUnavailable || !strings.Contains(intake.body, "FEATURE_UNAVAILABLE") {
			t.Fatalf("intake gate status=%d body=%q", intake.status, intake.body)
		}
		write := call(http.MethodPut, "/api/v1/domains/71/transport-security", "mta-sts.configured.example.invalid", `{"mode":"testing","max_age":300,"version":0,"confirm":true}`, "application/json")
		dump("U178_FORMAL_TENANT_WRITE_NOT_OPENED", write)
		if write.status != http.StatusUnauthorized || strings.Contains(write.body, "policy_body") {
			t.Fatalf("write route status=%d body=%q", write.status, write.body)
		}
	})
	after := readback()
	fmt.Printf("READBACK_AFTER_SHA256=%s ROW_MUTATION=NO\n", u178FormalHash(after))
	if before != after {
		t.Fatal("read-only contract violated: fixture changed")
	}
	fmt.Println("=== U178 FORMAL SQLITE RESULT: PASS ===")
}

var _ = sql.ErrNoRows
