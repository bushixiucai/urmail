package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestSQL(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestLintValidTenantQuery(t *testing.T) {
	dir := t.TempDir()
	writeTestSQL(t, dir, "domains.sql", `
-- name: ListDomainsByTenant :many
-- scope: tenant
SELECT id, tenant_id, fqdn
FROM domains
WHERE tenant_id = $1
ORDER BY fqdn ASC;

-- name: CreateDomain :one
INSERT INTO domains (tenant_id, fqdn)
VALUES ($1, $2)
RETURNING id, TENANT_ID, fqdn;
`)

	violations, err := lintDirs([]string{dir}, true)
	if err != nil {
		t.Fatalf("lintDirs returned unexpected error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations, got %d: %+v", len(violations), violations)
	}
}

func TestLintPlatformFileExemption(t *testing.T) {
	dir := t.TempDir()
	writeTestSQL(t, dir, "platform_tenants.sql", `
-- name: GetTenantByID :one
SELECT id, slug, name
FROM tenants
WHERE id = $1;
`)

	violations, err := lintDirs([]string{dir}, true)
	if err != nil {
		t.Fatalf("lintDirs returned unexpected error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations for platform_*.sql, got %d: %+v", len(violations), violations)
	}
}

func TestLintIgnoreTenantDirectiveExemption(t *testing.T) {
	dir := t.TempDir()
	writeTestSQL(t, dir, "system.sql", `
-- name: CountAllUsers :one
-- sqllint:ignore-tenant
SELECT count(*) FROM users;
`)

	violations, err := lintDirs([]string{dir}, true)
	if err != nil {
		t.Fatalf("lintDirs returned unexpected error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations with ignore directive, got %d: %+v", len(violations), violations)
	}
}

func TestLintMissingTenantIDFailure(t *testing.T) {
	dir := t.TempDir()
	sqlPath := writeTestSQL(t, dir, "mailboxes.sql", `-- name: ListValid :many
SELECT id FROM mailboxes WHERE tenant_id = $1;

-- name: GetMailboxUnsafe :one
-- comment mentioning tenant_id in comment only
SELECT id, email
FROM mailboxes
WHERE id = $1;
`)

	violations, err := lintDirs([]string{dir}, true)
	if err != nil {
		t.Fatalf("lintDirs returned unexpected error: %v", err)
	}
	if len(violations) != 1 {
		t.Fatalf("expected 1 violation, got %d: %+v", len(violations), violations)
	}

	v := violations[0]
	if v.File != sqlPath {
		t.Errorf("expected file %q, got %q", sqlPath, v.File)
	}
	if v.Line != 4 {
		t.Errorf("expected line 4, got %d", v.Line)
	}
	if v.QueryName != "GetMailboxUnsafe" {
		t.Errorf("expected query name GetMailboxUnsafe, got %q", v.QueryName)
	}
	if !strings.Contains(v.String(), "GetMailboxUnsafe") {
		t.Errorf("expected formatted violation to contain query name, got %q", v.String())
	}
}

func TestLintMissingOptionalDefaultDir(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does_not_exist")

	violations, err := lintDirs([]string{missing}, false)
	if err != nil {
		t.Fatalf("expected missing optional dir to be skipped, got error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations, got %d", len(violations))
	}

	if _, err := lintDirs([]string{missing}, true); err == nil {
		t.Fatalf("expected error when explicit dir does not exist")
	}
}
