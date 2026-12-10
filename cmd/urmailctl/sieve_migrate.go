package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/sieve"
	"github.com/bushixiucai/urmail/internal/store"
)

func runSieveCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl sieve <outbound-check|migrate-legacy> [flags]")
	}
	switch args[0] {
	case "migrate-legacy":
		return runSieveMigrateLegacy(ctx, args[1:])
	default:
		return fmt.Errorf("unknown sieve subcommand %q (expected outbound-check or migrate-legacy)", args[0])
	}
}

func runSieveMigrateLegacy(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("sieve migrate-legacy", flag.ContinueOnError)
	dryRun := flags.Bool("dry-run", false, "preview migration without modifying database or activating scripts")
	allowLossy := flags.Bool("allow-lossy", false, "migrate scripts even if non-lossless warnings are reported")
	if err := flags.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return err
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, `SELECT id, tenant_id, address FROM public.mailboxes WHERE sieve_mode = 'legacy_v80' ORDER BY id`)
	if err != nil {
		return fmt.Errorf("query legacy_v80 mailboxes: %w", err)
	}
	type legacyMailbox struct {
		id       int64
		tenantID int64
		address  string
	}
	var targets []legacyMailbox
	for rows.Next() {
		var m legacyMailbox
		if scanErr := rows.Scan(&m.id, &m.tenantID, &m.address); scanErr != nil {
			rows.Close()
			return scanErr
		}
		targets = append(targets, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	var agentClient *agent.Client
	if !*dryRun {
		agentClient = agent.NewClient(cfg.AgentSocket)
	}

	var migratedWithRules, migratedEmpty, skipped int
	q := db.Queries(pool)
	platformCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})

	for _, m := range targets {
		rules := sieve.Rules{}
		hasFile := false
		lossless := true
		var warnings []string

		if path, ok := legacySieveFilePath(cfg.StorageRoot, m.address); ok {
			raw, readErr := os.ReadFile(path) // #nosec G304 -- The storage root is operator configured and the mailbox path is validated above.
			if readErr == nil {
				hasFile = true
				parsed := sieve.ParseLegacyRoundcube(string(raw))
				rules = parsed.Rules
				lossless = parsed.Lossless
				warnings = parsed.Warnings
			} else if !errors.Is(readErr, os.ErrNotExist) {
				fmt.Printf("SKIP  %s (id=%d): read %s: %v\n", m.address, m.id, path, readErr)
				skipped++
				continue
			}
		}

		if hasFile && !lossless && !*allowLossy {
			fmt.Printf("SKIP  %s (id=%d): non-lossless parse warnings=%v (pass --allow-lossy to force)\n", m.address, m.id, warnings)
			skipped++
			continue
		}

		compiled, compileErr := sieve.Compile(rules)
		if compileErr != nil {
			fmt.Printf("SKIP  %s (id=%d): compile error: %v\n", m.address, m.id, compileErr)
			skipped++
			continue
		}

		fwdTarget := ""
		if rules.Forwarding != nil && rules.Forwarding.Enabled {
			fwdTarget = rules.Forwarding.Target
		}
		if *dryRun {
			fmt.Printf("DRY   %s (id=%d) file=%v rules=%d forwarding=%q lossless=%v\n", m.address, m.id, hasFile, len(rules.Rules), fwdTarget, lossless)
			if hasFile {
				migratedWithRules++
			} else {
				migratedEmpty++
			}
			continue
		}

		n, takeErr := q.PlatformTakeoverLegacySieve(platformCtx, store.PlatformTakeoverLegacySieveParams{
			TenantID:    m.tenantID,
			ID:          m.id,
			SieveScript: pgtype.Text{String: compiled, Valid: true},
		})
		if takeErr != nil {
			fmt.Printf("SKIP  %s (id=%d): db takeover failed: %v\n", m.address, m.id, takeErr)
			skipped++
			continue
		}
		if n != 1 {
			fmt.Printf("SKIP  %s (id=%d): already managed or not found\n", m.address, m.id)
			skipped++
			continue
		}
		if actErr := agentClient.ActivateSieve(ctx, m.tenantID, m.id, sieve.Digest(compiled)); actErr != nil {
			fmt.Printf("WARN  %s (id=%d): db transitioned to managed, but agent ActivateSieve failed: %v\n", m.address, m.id, actErr)
			skipped++
			continue
		}
		fmt.Printf("OK    %s (id=%d) file=%v rules=%d forwarding=%q\n", m.address, m.id, hasFile, len(rules.Rules), fwdTarget)
		if hasFile {
			migratedWithRules++
		} else {
			migratedEmpty++
		}
	}

	fmt.Printf("Summary: total=%d migrated_with_rules=%d migrated_empty=%d skipped=%d dry_run=%v\n",
		len(targets), migratedWithRules, migratedEmpty, skipped, *dryRun)
	if skipped > 0 {
		return fmt.Errorf("%d mailbox(es) skipped during legacy sieve migration", skipped)
	}
	return nil
}

func legacySieveFilePath(storageRoot, address string) (string, bool) {
	if storageRoot == "" {
		return "", false
	}
	local, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	if !ok || local == "" || domain == "" || strings.ContainsAny(local, `/\`) || strings.ContainsAny(domain, `/\`) || strings.Contains(local, "..") || strings.Contains(domain, "..") {
		return "", false
	}
	base := filepath.Clean(filepath.Join(storageRoot, "mail", "sieve"))
	target := filepath.Clean(filepath.Join(base, domain, local+".sieve"))
	if !strings.HasPrefix(target, base+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}
