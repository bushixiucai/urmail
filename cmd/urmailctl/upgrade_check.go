package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type upgradeCheckStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	ListPackages(ctx context.Context, pluginID string) ([]plugin.PackageRecord, error)
}

type upgradeCheckThemeStore interface {
	ListThemes(ctx context.Context) ([]theme.ThemeRecord, error)
	ListThemePackages(ctx context.Context, themeID string) ([]theme.ThemePackageRecord, error)
}

func runUpgradeCheck(ctx context.Context, args []string) error {
	return runUpgradeCheckWithDeps(ctx, args, os.Stdout, nil, nil, nil, "")
}

func runUpgradeCheckWithStore(ctx context.Context, args []string, out io.Writer, store upgradeCheckStore) error {
	return runUpgradeCheckWithDeps(ctx, args, out, store, nil, nil, "")
}

func runUpgradeCheckWithDeps(
	ctx context.Context,
	args []string,
	out io.Writer,
	store upgradeCheckStore,
	themeStore upgradeCheckThemeStore,
	cat handlers.UpgradeCheckCatalogUpdater,
	bundledDir string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	fsFlags := flag.NewFlagSet("upgrade-check", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	targetFlag := fsFlags.String("target", "", "target urMail core SemVer version (required)")
	contractsFileFlag := fsFlags.String("contracts-file", "", "optional path to JSON CoreContracts override")
	jsonFlag := fsFlags.Bool("json", false, "output JSON report")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	targetVer := strings.TrimPrefix(strings.TrimSpace(*targetFlag), "v")
	if targetVer == "" {
		return errors.New("usage: urmailctl upgrade-check --target <ver> [--contracts-file <json>] [--json]")
	}
	if _, err := contracts.ParseSemVer(targetVer); err != nil {
		return fmt.Errorf("invalid --target version %q: %w", *targetFlag, err)
	}

	var targetCore contracts.CoreContracts
	if cf := strings.TrimSpace(*contractsFileFlag); cf != "" {
		raw, err := os.ReadFile(cf) //nolint:gosec // operator-supplied contracts override path
		if err != nil {
			return fmt.Errorf("read --contracts-file: %w", err)
		}
		if err := json.Unmarshal(raw, &targetCore); err != nil {
			return fmt.Errorf("parse --contracts-file: %w", err)
		}
		if strings.TrimSpace(targetCore.UrmailVersion) == "" {
			targetCore.UrmailVersion = targetVer
		}
	} else {
		targetCore = contracts.CurrentCoreContracts(targetVer)
	}

	if store == nil {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
		if err != nil {
			return err
		}
		defer pool.Close()
		store = plugin.NewPGStore(pool.Pool)
		if themeStore == nil {
			themeStore = theme.NewPGStore(pool.Pool)
		}
		if cat == nil {
			cat = catalog.NewService(catalog.NewPGStore(pool.Pool), nil)
		}
	}
	if strings.TrimSpace(bundledDir) == "" {
		bundledDir = strings.TrimSpace(os.Getenv("URMAIL_BUILTIN_PLUGINS_DIR"))
	}
	if strings.TrimSpace(bundledDir) == "" {
		bundledDir = catalog.DefaultBundledDir
	}

	report, err := handlers.RunUpgradePreflightWithCatalogAndThemes(ctx, store, themeStore, cat, bundledDir, targetCore)
	if err != nil {
		return err
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}

	_, _ = fmt.Fprintf(out, "Target version: %s\n", report.TargetVersion)
	_, _ = fmt.Fprintf(out, "Compatible plugins: %d\n", len(report.Compatible))
	_, _ = fmt.Fprintf(out, "Will disable: %d\n", len(report.WillDisable))
	if len(report.WillDisable) > 0 {
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PLUGIN_ID\tVERSION\tSTATUS\tFAILED_CONTRACTS")
		for _, item := range report.WillDisable {
			failed := make([]string, 0, len(item.Report.FailedContracts))
			for _, fc := range item.Report.FailedContracts {
				failed = append(failed, fmt.Sprintf("%s:%s(req=%s,act=%s)", fc.Kind, fc.ID, fc.Required, fc.Actual))
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.PluginID, item.Version, item.CurrentStatus, strings.Join(failed, ", "))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if len(report.AvailableUpdates) > 0 {
		_, _ = fmt.Fprintf(out, "Available compatible updates: %d\n", len(report.AvailableUpdates))
		for _, item := range report.AvailableUpdates {
			_, _ = fmt.Fprintf(out, "  - %s: %s -> %s\n", item.PluginID, item.Version, item.AvailableVersion)
		}
	}
	if len(report.ThemeCompatible) > 0 || len(report.ThemeWillDisable) > 0 || len(report.ThemeAvailableUpdates) > 0 {
		_, _ = fmt.Fprintf(out, "Compatible themes: %d\n", len(report.ThemeCompatible))
		_, _ = fmt.Fprintf(out, "Themes will disable: %d\n", len(report.ThemeWillDisable))
		if len(report.ThemeWillDisable) > 0 {
			tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "THEME_ID\tVERSION\tSTATUS\tFAILED_CONTRACTS")
			for _, item := range report.ThemeWillDisable {
				failed := make([]string, 0, len(item.Report.FailedContracts))
				for _, fc := range item.Report.FailedContracts {
					failed = append(failed, fmt.Sprintf("%s:%s(req=%s,act=%s)", fc.Kind, fc.ID, fc.Required, fc.Actual))
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.ThemeID, item.Version, item.CurrentStatus, strings.Join(failed, ", "))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
		}
		if len(report.ThemeAvailableUpdates) > 0 {
			_, _ = fmt.Fprintf(out, "Available compatible theme updates: %d\n", len(report.ThemeAvailableUpdates))
			for _, item := range report.ThemeAvailableUpdates {
				_, _ = fmt.Fprintf(out, "  - %s: %s -> %s\n", item.ThemeID, item.Version, item.AvailableVersion)
			}
		}
	}
	return nil
}
