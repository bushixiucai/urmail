package reversemigrate

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/datamigrate"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
	sqlmigrations "github.com/bushixiucai/urmail/migrations_sqlite"
)

// Run executes the E7 reverse-migration primitive (or --dry-run planning).
// It is not a production cutover coordinator: a successful production
// reconciliation also requires generation-bound backup and runtime evidence
// that this primitive does not currently accept.
func Run(ctx context.Context, cfg Config) (rep Report, runErr error) {
	now := cfg.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	mode := "reverse-migrate"
	if cfg.DryRun {
		mode = "dry-run"
	}
	rep = Report{
		Mode:            mode,
		DryRun:          cfg.DryRun,
		NoSLACommitment: true,
		RetentionNote:   "14-day retention is data/evidence retention only, not an automatic rollback SLA",
		PlanActions:     []string{},
	}
	var reconChecks []string
	defer func() {
		blockers := productionReconciliationBlockers(cfg, rep)
		if cfg.DryRun {
			blockers = append(blockers, "dry-run output does not prove an applied production reconciliation")
		}
		passed := runErr == nil && !cfg.DryRun && len(blockers) == 0
		failureCause := strings.Join(blockers, "; ")
		rep.Reconciliation = &ReconciliationReport{
			Passed:       passed,
			Checks:       reconChecks,
			FailureCause: failureCause,
		}
		for _, blocker := range blockers {
			rep.PlanActions = append(rep.PlanActions, "BLOCKED: "+blocker)
		}
		if !cfg.DryRun && runErr == nil && len(blockers) != 0 {
			runErr = fmt.Errorf("production reconciliation is incomplete: %s", failureCause)
		}
	}()

	iso, err := VerifyIsolation(cfg.Isolation, now)
	rep.Isolation = iso
	if err != nil {
		return rep, fmt.Errorf("isolation check failed: %w", err)
	}
	rep.PlanActions = append(rep.PlanActions, fmt.Sprintf("isolation verified (state=%s)", iso.State))

	if strings.TrimSpace(cfg.BackupManifestPath) != "" {
		bRep, bErr := VerifyBackupManifest(cfg.BackupManifestPath, cfg.SQLitePath, cfg.Isolation.ExpectedGeneration)
		rep.Backup = &bRep
		if bErr != nil {
			return rep, fmt.Errorf("backup manifest verification failed: %w", bErr)
		}
		rep.PlanActions = append(rep.PlanActions, fmt.Sprintf("backup manifest verified (generation=%s artifacts=%d)", bRep.Generation, bRep.ArtifactsVerified))
		reconChecks = append(reconChecks, fmt.Sprintf("backup_generation=%s artifacts=%d", bRep.Generation, bRep.ArtifactsVerified))
	}

	if !cfg.DryRun {
		if blockers := productionReconciliationInputBlockers(cfg); len(blockers) != 0 {
			return rep, fmt.Errorf("production reconciliation preflight blocked: %s", strings.Join(blockers, "; "))
		}
	}

	// 1. DB reverse migration (SQLite -> PG).
	hasSQLite, hasPG := cfg.SQLitePath != "", cfg.TargetPGURL != ""
	if (hasSQLite && !hasPG) || (!cfg.DryRun && !hasSQLite) {
		return rep, fmt.Errorf("database migration requires both a frozen SQLite source and a target PostgreSQL URL")
	}
	if hasSQLite {
		tm, err := datamigrate.ParseTypeMap(bytes.NewReader(sqlmigrations.TypeMapTSV), "migrations_sqlite/type-map.tsv")
		if err != nil {
			return rep, fmt.Errorf("parse type-map: %w", err)
		}
		sqliteDB, err := sqlitedb.OpenFrozen(ctx, cfg.SQLitePath, sqlitedb.ExpectedSchemaVersion)
		if err != nil {
			return rep, fmt.Errorf("open sqlite %s: %w", cfg.SQLitePath, err)
		}
		defer func() { _ = sqliteDB.Close() }()

		pgPool, err := pgxpool.New(ctx, cfg.TargetPGURL)
		if err != nil {
			return rep, fmt.Errorf("connect target pg: %w", err)
		}
		defer pgPool.Close()

		dbRep, err := MigrateDBSQLiteToPG(ctx, sqliteDB, pgPool, tm, cfg.BaselinePKs, cfg.DryRun)
		rep.DB = &dbRep
		if err != nil {
			return rep, fmt.Errorf("db reverse migrate: %w", err)
		}
		rep.PlanActions = append(rep.PlanActions, dbRep.Actions...)
		reconChecks = append(reconChecks, fmt.Sprintf("db_tables=%d upserted=%d deleted=%d", dbRep.TablesProcessed, dbRep.RowsUpserted, dbRep.RowsDeleted))
	}

	// 2. Maildir & IMAP reverse sync.
	if cfg.SrcMaildir != "" && cfg.TgtMaildir != "" {
		mRep, iRep, err := MergeMaildirAndIMAP(cfg.SrcMaildir, cfg.TgtMaildir, cfg.QuarantineDir, cfg.AllowSharedMaildir, cfg.DryRun)
		rep.Maildir = &mRep
		rep.IMAP = &iRep
		if err != nil {
			return rep, fmt.Errorf("maildir/imap merge: %w", err)
		}
		rep.PlanActions = append(rep.PlanActions, mRep.Actions...)
		reconChecks = append(reconChecks, fmt.Sprintf("maildir_copied=%d quarantined=%d uidvalidity_match=%v", mRep.FilesCopied, mRep.FilesQuarantined, iRep.UIDValidityMatch))
	}

	// 3. Postfix queue compound-key handoff.
	if cfg.SrcQueueInspected || cfg.TgtQueueInspected || len(cfg.SrcQueueItems) > 0 || len(cfg.TgtQueueItems) > 0 {
		qRep, _, err := MergeQueue(cfg.SrcQueueItems, cfg.TgtQueueItems, cfg.DeliveredMIMEHashes, cfg.OutQueueDir, cfg.DryRun)
		rep.Queue = &qRep
		if err != nil {
			return rep, fmt.Errorf("queue handoff: %w", err)
		}
		rep.PlanActions = append(rep.PlanActions, qRep.Actions...)
		reconChecks = append(reconChecks, fmt.Sprintf("queue_handoff=%d skipped_delivered=%d", qRep.HandoffQueued, qRep.SkippedDelivered))
	}

	// 4. TLS cert/key verification & atomic sync.
	if cfg.SrcTLSCert != "" && cfg.SrcTLSKey != "" {
		tRep, err := VerifyAndMergeTLS(cfg.SrcTLSCert, cfg.SrcTLSKey, cfg.TgtTLSCert, cfg.TgtTLSKey, cfg.TLSBackupDir, now, cfg.DryRun)
		rep.TLS = &tRep
		if err != nil {
			return rep, fmt.Errorf("tls merge: %w", err)
		}
		rep.PlanActions = append(rep.PlanActions, tRep.Actions...)
		reconChecks = append(reconChecks, fmt.Sprintf("tls_algo=%s pubkey=%s", tRep.Algorithm, tRep.PubkeySHA256))
	}

	// 5. DNS zero-cutover & zone syntax verification.
	if len(cfg.ZoneFiles) > 0 || cfg.ManagedZoneChanged || cfg.ExternalDNSNoManagedZones {
		dRep, err := VerifyDNS(cfg.ZoneFiles, cfg.ManagedZoneChanged)
		rep.DNS = &dRep
		if err != nil {
			return rep, fmt.Errorf("dns check: %w", err)
		}
		rep.PlanActions = append(rep.PlanActions, dRep.Actions...)
		reconChecks = append(reconChecks, fmt.Sprintf("dns_zones=%d zero_cutover=%v", dRep.ZonesChecked, dRep.ZeroDNSCutover))
	}

	return rep, nil
}

// productionReconciliationInputBlockers lists required evidence that must be
// present before the migration primitive may write to PostgreSQL.
func productionReconciliationInputBlockers(cfg Config) []string {
	var blockers []string
	if cfg.SQLitePath == "" || cfg.TargetPGURL == "" {
		blockers = append(blockers, "frozen SQLite source and PostgreSQL target are required")
	}
	if cfg.SrcMaildir == "" || cfg.TgtMaildir == "" {
		blockers = append(blockers, "source and target Maildir plus IMAP UID metadata inputs are required")
	}
	if !cfg.SrcQueueInspected && !cfg.TgtQueueInspected && len(cfg.SrcQueueItems) == 0 && len(cfg.TgtQueueItems) == 0 {
		blockers = append(blockers, "Postfix queue inventory evidence is required; empty lists do not prove an inspected empty queue")
	}
	if cfg.SrcTLSCert == "" || cfg.SrcTLSKey == "" || cfg.TgtTLSCert == "" || cfg.TgtTLSKey == "" || cfg.TLSBackupDir == "" {
		blockers = append(blockers, "source and target TLS keypair plus a protected pre-change backup directory are required")
	}
	if len(cfg.ZoneFiles) == 0 && (!cfg.ExternalDNSNoManagedZones || cfg.ManagedZoneChanged) {
		blockers = append(blockers, "managed DNS zone files are required")
	}
	if strings.TrimSpace(cfg.BackupManifestPath) == "" {
		blockers = append(blockers, "same-generation complete backup and Postfix queue manifest proof is required")
	}
	return blockers
}

func productionReconciliationBlockers(cfg Config, rep Report) []string {
	blockers := productionReconciliationInputBlockers(cfg)
	if rep.Isolation.State != LockStateLocked {
		blockers = append(blockers, "writer/listener isolation was not verified")
	}
	if cfg.BackupManifestPath != "" && (rep.Backup == nil || !rep.Backup.Verified) {
		blockers = append(blockers, "same-generation complete backup and Postfix queue manifest proof was not verified")
	}
	if rep.DB == nil || !rep.DB.ZeroDiff {
		blockers = append(blockers, "database migration did not produce a verified zero-diff report")
	}
	if rep.Maildir == nil || rep.IMAP == nil || !rep.IMAP.UIDValidityMatch {
		blockers = append(blockers, "Maildir and IMAP UID metadata reconciliation was not verified")
	}
	if rep.Queue == nil {
		blockers = append(blockers, "Postfix queue reconciliation was not verified")
	}
	if rep.TLS == nil || !rep.TLS.Verified {
		blockers = append(blockers, "TLS certificate and key reconciliation was not verified")
	}
	if rep.DNS == nil || !rep.DNS.Verified || (rep.DNS.ZonesChecked == 0 && (!cfg.ExternalDNSNoManagedZones || cfg.ManagedZoneChanged)) {
		blockers = append(blockers, "managed DNS zone reconciliation was not verified")
	}
	return blockers
}
