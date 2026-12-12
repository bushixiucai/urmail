package migrations_test

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/migrations"
)

var createSchemaRe = regexp.MustCompile(`(?i)\bCREATE\s+SCHEMA\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`)

// TestBackupPlatformSchemaGrants ensures migration 0271 exists and that any
// future migration (> 0271) introducing a new schema explicitly grants
// urmail_platform read access so managed pg_dump backups never fail with
// "permission denied for schema ...".
func TestBackupPlatformSchemaGrants(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"0271_backup_platform_schema_grants.up.sql",
		"0271_backup_platform_schema_grants.down.sql",
	} {
		raw, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			t.Fatalf("%s must not be empty", name)
		}
	}

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("readdir migrations: %v", err)
	}
	var upFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".up.sql") {
			upFiles = append(upFiles, entry.Name())
		}
	}
	sort.Strings(upFiles)

	for _, name := range upFiles {
		if name <= "0271_backup_platform_schema_grants.up.sql" {
			continue
		}
		raw, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		sqlText := string(raw)
		matches := createSchemaRe.FindAllStringSubmatch(sqlText, -1)
		if len(matches) == 0 {
			continue
		}
		if !strings.Contains(sqlText, "urmail_platform") {
			schemas := make([]string, 0, len(matches))
			for _, m := range matches {
				schemas = append(schemas, m[1])
			}
			t.Errorf("migration %s creates schema(s) %v without granting USAGE/SELECT to urmail_platform (required by managed pg_dump)", name, schemas)
		}
	}
}
