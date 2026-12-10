package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func runTheme(ctx context.Context, args []string) error {
	return runThemeWithStore(ctx, args, os.Stdout, nil)
}

func runThemeWithStore(ctx context.Context, args []string, out io.Writer, storeOverride theme.Store) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl theme <pack|install|list|assign|remove|esm-revoke> [OPTIONS]")
	}

	switch args[0] {
	case "pack":
		return runThemePackCmd(args[1:], out)
	case "install":
		s, closeFn, err := resolveThemeCLIStore(ctx, storeOverride)
		if err != nil {
			return err
		}
		defer closeFn()
		return runThemeInstallCmd(ctx, args[1:], out, s)
	case "list":
		s, closeFn, err := resolveThemeCLIStore(ctx, storeOverride)
		if err != nil {
			return err
		}
		defer closeFn()
		return runThemeListCmd(ctx, args[1:], out, s)
	case "assign":
		s, closeFn, err := resolveThemeCLIStore(ctx, storeOverride)
		if err != nil {
			return err
		}
		defer closeFn()
		return runThemeAssignCmd(ctx, args[1:], out, s)
	case "remove":
		s, closeFn, err := resolveThemeCLIStore(ctx, storeOverride)
		if err != nil {
			return err
		}
		defer closeFn()
		return runThemeRemoveCmd(ctx, args[1:], out, s)
	case "esm-revoke":
		s, closeFn, err := resolveThemeCLIStore(ctx, storeOverride)
		if err != nil {
			return err
		}
		defer closeFn()
		return runThemeESMRevokeCmd(ctx, args[1:], out, s)
	default:
		return fmt.Errorf("unknown theme subcommand %q (expected pack, install, list, assign, remove, or esm-revoke)", args[0])
	}
}

func runThemePackCmd(args []string, out io.Writer) error {
	fsFlags := flag.NewFlagSet("theme pack", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	dirFlag := fsFlags.String("dir", ".", "theme source directory containing manifest.json and dist/")
	outFlag := fsFlags.String("out", "", "output .urtheme file path (default <id>-<version>.urtheme)")
	keyFlag := fsFlags.String("key", "", "Ed25519 private key (base64 string or path to key file)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	srcDir := filepath.Clean(strings.TrimSpace(*dirFlag))
	manifestPath := filepath.Join(srcDir, "manifest.json")
	manifestRaw, err := os.ReadFile(manifestPath) //nolint:gosec // CLI pack reads user-specified theme directory
	if err != nil {
		return fmt.Errorf("read manifest.json: %w", err)
	}
	manifest, err := theme.ParseThemeManifest(manifestRaw)
	if err != nil {
		return err
	}

	tokensRaw, err := readOptionalThemeFile(filepath.Join(srcDir, "tokens.json"))
	if err != nil {
		return fmt.Errorf("read tokens.json: %w", err)
	}
	previewRaw, err := readOptionalThemeFile(filepath.Join(srcDir, "preview.png"))
	if err != nil {
		return fmt.Errorf("read preview.png: %w", err)
	}

	assetFiles, err := collectSubdirFiles(filepath.Join(srcDir, "assets"), false)
	if err != nil {
		return fmt.Errorf("collect assets/: %w", err)
	}
	distFiles, err := collectSubdirFiles(filepath.Join(srcDir, "dist"), false)
	if err != nil {
		return fmt.Errorf("collect dist/: %w", err)
	}
	i18nFiles, err := collectSubdirFiles(filepath.Join(srcDir, "i18n"), true)
	if err != nil {
		return fmt.Errorf("collect i18n/: %w", err)
	}
	var privKey ed25519.PrivateKey
	if strings.TrimSpace(*keyFlag) != "" {
		privKey, err = loadEd25519PrivateKey(strings.TrimSpace(*keyFlag))
		if err != nil {
			return err
		}
	}

	archiveBytes, digest, sigB64, err := theme.PackThemeArchive(theme.ThemeArchive{
		ManifestRaw: manifestRaw,
		AssetFiles:  assetFiles,
		DistFiles:   distFiles,
		I18nFiles:   i18nFiles,
		TokensJSON:  tokensRaw,
		PreviewPNG:  previewRaw,
	}, privKey)
	if err != nil {
		return err
	}

	outPath := strings.TrimSpace(*outFlag)
	if outPath == "" {
		outPath = fmt.Sprintf("%s-%s.urtheme", manifest.ID, manifest.Version)
	}
	if err := writeFileAtomicSimple(outPath, archiveBytes, 0o644); err != nil {
		return err
	}

	signedLabel := "unsigned"
	if sigB64 != "" {
		signedLabel = "signed"
	}
	_, _ = fmt.Fprintf(out, "packed %s (%s@%s, %s, %s)\n", outPath, manifest.ID, manifest.Version, digest, signedLabel)
	return nil
}

func runThemeInstallCmd(ctx context.Context, args []string, out io.Writer, store theme.Store) error {
	fsFlags := flag.NewFlagSet("theme install", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	allowUnsigned := fsFlags.Bool("allow-unsigned", false, "allow installing an unsigned .urtheme package (requires URMAIL_EXTENSION_DEV_MODE=1)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if fsFlags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl theme install [--allow-unsigned] <file.urtheme>")
	}
	if *allowUnsigned && !plugin.IsExtensionDevMode() {
		return errors.New("--allow-unsigned requires URMAIL_EXTENSION_DEV_MODE=1")
	}

	pkgPath := filepath.Clean(fsFlags.Arg(0))
	raw, err := os.ReadFile(pkgPath) //nolint:gosec // CLI install reads operator-specified .urtheme path
	if err != nil {
		return fmt.Errorf("read .urtheme file: %w", err)
	}

	svc := newThemeCLIService(store)
	pkg, err := svc.InstallPackageWithOptions(ctx, raw, theme.InstallPackageOptions{
		AllowUnsigned: *allowUnsigned,
		InstallSource: "cli",
	})
	if err != nil {
		return err
	}
	if *allowUnsigned {
		if rec, ok := store.(themeAuditRecorder); ok {
			rec.RecordThemeAudit(ctx, "theme_install_unsigned", pkg.ThemeID, pkg.Digest, "allow_unsigned=true; source=cli; version="+pkg.Version)
		}
	}
	_, _ = fmt.Fprintf(out, "installed theme %s@%s (%s)\n", pkg.ThemeID, pkg.Version, pkg.Digest)
	return nil
}

func runThemeListCmd(ctx context.Context, args []string, out io.Writer, store theme.Store) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: urmailctl theme list")
	}
	svc := newThemeCLIService(store)
	items, err := svc.ListThemes(ctx)
	if err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].ID < items[j].ID
	})

	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tVERSION\tSTATUS\tPUBLISHER\tBUILTIN")
	for _, it := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\n", it.ID, it.ActiveVersion, it.Status, it.Publisher, it.IsBuiltin)
	}
	return tw.Flush()
}

func runThemeAssignCmd(ctx context.Context, args []string, out io.Writer, store theme.Store) error {
	fsFlags := flag.NewFlagSet("theme assign", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	scopeFlag := fsFlags.String("scope", theme.ScopePlatform, "assignment scope: platform or domain")
	domainIDFlag := fsFlags.Int64("domain-id", 0, "domain ID when --scope=domain")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if fsFlags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl theme assign [--scope platform|domain] [--domain-id N] <theme-id>")
	}

	themeID := strings.TrimSpace(fsFlags.Arg(0))
	if themeID == "" {
		return errors.New("theme id must not be empty")
	}
	scope := strings.TrimSpace(*scopeFlag)
	var domainPtr *int64
	if scope == theme.ScopeDomain || *domainIDFlag != 0 {
		id := *domainIDFlag
		domainPtr = &id
	}

	svc := newThemeCLIService(store)
	if err := svc.AssignTheme(ctx, scope, domainPtr, themeID); err != nil {
		return err
	}
	if scope == theme.ScopeDomain && domainPtr != nil {
		_, _ = fmt.Fprintf(out, "assigned theme %s to domain %d\n", themeID, *domainPtr)
		return nil
	}
	_, _ = fmt.Fprintf(out, "assigned theme %s to %s\n", themeID, scope)
	return nil
}

func runThemeRemoveCmd(ctx context.Context, args []string, out io.Writer, store theme.Store) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: urmailctl theme remove <theme-id>")
	}
	themeID := strings.TrimSpace(args[0])
	if themeID == "" {
		return errors.New("theme id must not be empty")
	}
	svc := newThemeCLIService(store)
	if err := svc.DeleteTheme(ctx, themeID); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "removed theme %s\n", themeID)
	return nil
}

// themeESMRevoker is implemented by stores that can revoke a theme's ESM
// authorization without going through the HTTP admin API (break-glass path).
type themeESMRevoker interface {
	RevokeThemeESMAuth(ctx context.Context, themeID string) error
}

// runThemeESMRevokeCmd implements `urmailctl theme esm-revoke <theme-id>`: it
// clears esm_authorized for a theme. /_ext re-checks the flag on every
// request, so the theme's ESM code stops being delivered immediately, with no
// admin session or Step-Up needed (operators with database access only).
func runThemeESMRevokeCmd(ctx context.Context, args []string, out io.Writer, store theme.Store) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: urmailctl theme esm-revoke <theme-id>")
	}
	themeID := strings.TrimSpace(args[0])
	if themeID == "" {
		return errors.New("theme id must not be empty")
	}
	revoker, ok := store.(themeESMRevoker)
	if !ok {
		return errors.New("theme store does not support ESM revocation")
	}
	if err := revoker.RevokeThemeESMAuth(ctx, theme.NormalizeThemeID(themeID)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "revoked ESM authorization for theme %s\n", themeID)
	return nil
}

func newThemeCLIService(store theme.Store) *theme.Service {
	svc := theme.NewService(store)
	svc.SetCoreVersion(resolveThemeCoreVersion())
	return svc
}

func resolveThemeCoreVersion() string {
	coreVer := strings.TrimPrefix(strings.TrimSpace(os.Getenv("URMAIL_CORE_VERSION")), "v")
	if coreVer == "" || strings.EqualFold(coreVer, "dev") {
		return "1.0.0"
	}
	if _, err := contracts.ParseSemVer(coreVer); err != nil {
		return "1.0.0"
	}
	return coreVer
}

func readOptionalThemeFile(p string) ([]byte, error) {
	data, err := os.ReadFile(p) //nolint:gosec // CLI pack reads user-specified theme asset path
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

type themeAuditRecorder interface {
	RecordThemeAudit(ctx context.Context, action, themeID, digest, detail string)
}

type pgThemeCLIStore struct {
	theme.Store
	pool *pgxpool.Pool
}

func (s *pgThemeCLIStore) RecordThemeAudit(ctx context.Context, action, themeID, digest, detail string) {
	if s == nil || s.pool == nil {
		return
	}
	_, _ = s.pool.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
		 VALUES (0, 0, $1, $2, $3, 'cli', $4)`,
		action, themeID, digest, detail,
	)
}

// RevokeThemeESMAuth clears the ESM authorization of one theme and records an
// audit entry. It returns theme.ErrThemeNotFound for an unknown theme id.
func (s *pgThemeCLIStore) RevokeThemeESMAuth(ctx context.Context, themeID string) error {
	if s == nil || s.pool == nil {
		return errors.New("database pool is not available")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE integration.themes
		    SET esm_authorized = false,
		        esm_authorized_publisher = '',
		        esm_authorized_at = NULL,
		        esm_authorized_by = NULL,
		        updated_at = NOW()
		  WHERE id = $1`,
		themeID,
	)
	if err != nil {
		return fmt.Errorf("revoke theme ESM authorization: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return theme.ErrThemeNotFound
	}
	s.RecordThemeAudit(ctx, "theme.esm_revoked", themeID, "", "source=cli")
	return nil
}

func resolveThemeCLIStore(ctx context.Context, override theme.Store) (theme.Store, func(), error) {
	if override != nil {
		return override, func() {}, nil
	}
	dbURL := strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL"))
	if dbURL == "" {
		cfg, err := config.Load()
		if err == nil {
			dbURL = strings.TrimSpace(cfg.DatabaseURLPlatform)
			if dbURL == "" {
				dbURL = strings.TrimSpace(cfg.DatabaseURL)
			}
		}
	}
	if dbURL == "" {
		return nil, func() {}, errors.New("URMAIL_DATABASE_URL is required for theme database operations")
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return nil, func() {}, fmt.Errorf("connect database: %w", err)
	}
	return &pgThemeCLIStore{Store: theme.NewPGStore(pool), pool: pool}, pool.Close, nil
}
