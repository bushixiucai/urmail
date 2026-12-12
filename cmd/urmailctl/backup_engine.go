package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/config"
)

const maxPgDumpStderrBytes = 1024

var pgDumpCredURLRe = regexp.MustCompile(`postgres(?:ql)?://[^\s'"]+`)

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() < l.limit {
		remain := l.limit - l.buf.Len()
		if len(p) > remain {
			_, _ = l.buf.Write(p[:remain])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func sanitizePgDumpStderr(raw string) string {
	cleaned := pgDumpCredURLRe.ReplaceAllString(raw, "postgresql://<redacted>")
	lines := strings.Split(strings.TrimSpace(cleaned), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// Skip huge LOCK TABLE detail dumps so backup_runs.error stays readable.
		if strings.HasPrefix(trimmed, "pg_dump: detail: Query was: LOCK TABLE ") && len(trimmed) > 200 {
			trimmed = trimmed[:200] + "..."
		}
		out = append(out, trimmed)
		if len(out) >= 4 {
			break
		}
	}
	joined := strings.Join(out, " | ")
	if len(joined) > 600 {
		joined = joined[:600] + "..."
	}
	return joined
}

// backupDatabaseArtifact produces the PostgreSQL dump artifact for the run.
func backupDatabaseArtifact(ctx context.Context, cfg *config.Config, outDir, stamp string) (string, error) {
	dbURL, err := backupPeerDatabaseURL(cfg.DatabaseURLMigrate)
	if err != nil {
		return "", err
	}
	dump := filepath.Join(outDir, "urmail-"+stamp+".dump")
	cmd, err := backupDatabaseCommand(ctx, dbURL)
	if err != nil {
		return "", err
	}
	dumpFile, err := os.OpenFile(dump, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 G703 -- root-authorized private backup artifact, never opened by the postgres account.
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		_ = dumpFile.Close()
		if cleanup {
			_ = os.Remove(dump) // #nosec G703 -- private dump path created by this function.
		}
	}()
	stderrBuf := &limitedBuffer{limit: maxPgDumpStderrBytes}
	cmd.Stdout = dumpFile
	cmd.Stderr = stderrBuf
	if err := cmd.Run(); err != nil {
		if detail := sanitizePgDumpStderr(stderrBuf.buf.String()); detail != "" {
			return "", fmt.Errorf("database backup failed: %w: %s", err, detail)
		}
		return "", fmt.Errorf("database backup failed: %w", err)
	}
	if err = dumpFile.Sync(); err != nil {
		return "", err
	}
	if err = dumpFile.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(dump, 0o600); err != nil { // #nosec G703 -- root-authorized artifact is inside the private backup directory.
		return "", err
	}
	cleanup = false
	return dump, nil
}
