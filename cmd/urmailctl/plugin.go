package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	officialPluginPublisher = plugin.OfficialPublisher
	officialPluginPubKeyB64 = plugin.OfficialPublicKeyB64
)

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)

type urplugPackage struct {
	Manifest     plugin.Manifest
	ManifestRaw  []byte
	WasmBytes    []byte
	StaticFiles  map[string][]byte
	UIFiles      map[string][]byte
	I18nFiles    map[string][]byte
	SignatureB64 string
	Digest       string
	ArchiveBytes []byte
	CompatReport *contracts.CompatibilityReport
}

type pluginCLISummary struct {
	PluginID      string
	ActiveVersion string
	Enabled       bool
	Status        string
}

type trustedPublisherEntry struct {
	Publisher string
	PublicKey string
	BuiltIn   bool
}

type pluginCLIStore interface {
	InstallPackage(ctx context.Context, pkg *urplugPackage, allowUnsigned bool) error
	ListPlugins(ctx context.Context) ([]pluginCLISummary, error)
	SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) error
	RollbackPlugin(ctx context.Context, pluginID, version string) error
	RemovePlugin(ctx context.Context, pluginID string) error
	AddTrustedPublisher(ctx context.Context, publisher, pubkeyB64 string) error
	ListTrustedPublishers(ctx context.Context) ([]trustedPublisherEntry, error)
	RemoveTrustedPublisher(ctx context.Context, publisher string) error
	RevokeTrustedPublisher(ctx context.Context, publisher string) ([]string, error)
	LookupPublisherKey(ctx context.Context, publisher string) (string, bool, error)
}

func runPlugin(ctx context.Context, args []string) error {
	return runPluginWithStore(ctx, args, os.Stdout, nil)
}

func runPluginWithStore(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl plugin <pack|install|seed|list|enable|disable|rollback|remove|trust|catalog> [OPTIONS]")
	}

	switch args[0] {
	case "pack":
		return runPluginPack(args[1:], out)
	case "install":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginInstallCmd(ctx, args[1:], out, s)
	case "seed":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginSeedCmd(ctx, args[1:], out, s)
	case "catalog":
		return runPluginCatalogCmd(args[1:], out)
	case "list":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginListCmd(ctx, args[1:], out, s)
	case "enable":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginToggleCmd(ctx, args[1:], out, s, true)
	case "disable":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginToggleCmd(ctx, args[1:], out, s, false)
	case "rollback":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginRollbackCmd(ctx, args[1:], out, s)
	case "remove":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginRemoveCmd(ctx, args[1:], out, s)
	case "trust":
		s, closeFn, err := resolvePluginCLIStore(ctx, store)
		if err != nil {
			return err
		}
		defer closeFn()
		return runPluginTrustCmd(ctx, args[1:], out, s)
	default:
		return fmt.Errorf("unknown plugin subcommand %q (expected pack, install, seed, list, enable, disable, rollback, remove, trust, or catalog)", args[0])
	}
}

func runPluginPack(args []string, out io.Writer) error {
	fsFlags := flag.NewFlagSet("plugin pack", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	dirFlag := fsFlags.String("dir", ".", "plugin source directory containing manifest.json and plugin.wasm")
	outFlag := fsFlags.String("out", "", "output .urplug file path (default <id>-<version>.urplug)")
	keyFlag := fsFlags.String("key", "", "Ed25519 private key (base64 string or path to key file)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	srcDir := filepath.Clean(*dirFlag)
	manifestRaw, err := os.ReadFile(filepath.Join(srcDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("read manifest.json: %w", err)
	}
	manifest, err := plugin.ParseManifest(manifestRaw)
	if err != nil {
		return err
	}

	wasmBytes, err := os.ReadFile(filepath.Join(srcDir, "plugin.wasm"))
	if err != nil {
		return fmt.Errorf("read plugin.wasm: %w", err)
	}
	if len(wasmBytes) == 0 {
		return errors.New("plugin.wasm must not be empty")
	}

	staticFiles, err := collectSubdirFiles(filepath.Join(srcDir, "static"), false)
	if err != nil {
		return fmt.Errorf("collect static/: %w", err)
	}
	uiFiles, err := collectSubdirFiles(filepath.Join(srcDir, "ui"), false)
	if err != nil {
		return fmt.Errorf("collect ui/: %w", err)
	}
	rawDistFiles, err := collectSubdirFiles(filepath.Join(srcDir, "dist"), false)
	if err != nil {
		return fmt.Errorf("collect dist/: %w", err)
	}
	distFiles := make(map[string][]byte, len(rawDistFiles))
	for k, v := range rawDistFiles {
		if strings.HasPrefix(k, "stage/") || strings.HasSuffix(k, ".urplug") {
			continue
		}
		distFiles[k] = v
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

	archiveBytes, digest, sigB64, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest:    manifest,
		ManifestRaw: manifestRaw,
		WasmBytes:   wasmBytes,
		StaticFiles: staticFiles,
		UIFiles:     uiFiles,
		DistFiles:   distFiles,
		I18nFiles:   i18nFiles,
	}, privKey)
	if err != nil {
		return err
	}

	outPath := strings.TrimSpace(*outFlag)
	if outPath == "" {
		outPath = fmt.Sprintf("%s-%s.urplug", manifest.ID, manifest.Version)
	}
	if err := writeFileAtomicSimple(outPath, archiveBytes, 0o644); err != nil {
		return err
	}

	signedLabel := "unsigned"
	if sigB64 != "" {
		signedLabel = "signed"
	}
	_, _ = fmt.Fprintf(out, "packed %s (%s, %s, %s)\n", outPath, manifest.ID, digest, signedLabel)
	return nil
}

func runPluginInstallCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	fsFlags := flag.NewFlagSet("plugin install", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	allowUnsigned := fsFlags.Bool("allow-unsigned", false, "allow installing an unsigned .urplug package")
	forceInstallDisabled := fsFlags.Bool("force-install-disabled", false, "install incompatible package in disabled_incompatible state")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if fsFlags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl plugin install [--allow-unsigned] [--force-install-disabled] <file.urplug>")
	}
	if *allowUnsigned && !plugin.IsExtensionDevMode() {
		return errors.New("--allow-unsigned requires URMAIL_EXTENSION_DEV_MODE=1")
	}

	raw, err := os.ReadFile(fsFlags.Arg(0))
	if err != nil {
		return fmt.Errorf("read .urplug file: %w", err)
	}
	pkg, err := unpackUrplugArchive(raw)
	if err != nil {
		return err
	}

	if pkg.SignatureB64 == "" {
		if !*allowUnsigned {
			return errors.New("package is unsigned; pass --allow-unsigned to override")
		}
	} else {
		if err := verifyUrplugSignature(ctx, store, pkg); err != nil {
			if !*allowUnsigned {
				return err
			}
		}
	}

	report, err := evaluateUrplugCompatibility(pkg)
	if err != nil {
		return err
	}
	if !report.Compatible {
		if !*forceInstallDisabled {
			return &plugin.CompatibilityError{
				PluginID: pkg.Manifest.ID,
				Report:   report,
			}
		}
		repCopy := report
		pkg.CompatReport = &repCopy
	}

	if err := store.InstallPackage(ctx, pkg, *allowUnsigned); err != nil {
		return err
	}
	if pkg.CompatReport != nil {
		_, _ = fmt.Fprintf(out, "installed plugin %s@%s (%s, disabled_incompatible)\n", pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest)
		return nil
	}
	_, _ = fmt.Fprintf(out, "installed plugin %s@%s (%s)\n", pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest)
	return nil
}

func runPluginSeedCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	defaultDir := strings.TrimSpace(os.Getenv("URMAIL_BUILTIN_PLUGINS_DIR"))
	if defaultDir == "" {
		defaultDir = catalog.DefaultBundledDir
	}
	fsFlags := flag.NewFlagSet("plugin seed", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	dirFlag := fsFlags.String("dir", defaultDir, "directory containing bundled .urplug archives")
	forceFlag := fsFlags.Bool("force", false, "seed even when plugins already exist in the database")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	existing, err := store.ListPlugins(ctx)
	if err != nil {
		return err
	}
	if len(existing) > 0 && !*forceFlag {
		_, _ = fmt.Fprintln(out, "plugins already seeded (pass --force to re-seed)")
		return nil
	}

	dir := filepath.Clean(strings.TrimSpace(*dirFlag))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read seed directory %s: %w", dir, err)
	}

	allowUnsigned := plugin.IsExtensionDevMode()
	var seeded int
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".urplug") {
			continue
		}
		//nolint:gosec // dir is operator-configured seed directory and entry.Name() is a single file entry
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("read %s: %w", entry.Name(), err)
		}
		pkg, err := unpackUrplugArchive(raw)
		if err != nil {
			return fmt.Errorf("unpack %s: %w", entry.Name(), err)
		}
		if pkg.SignatureB64 == "" {
			if !allowUnsigned {
				return fmt.Errorf("bundled plugin %s is unsigned (set URMAIL_EXTENSION_DEV_MODE=1 to allow unsigned)", entry.Name())
			}
		} else {
			if err := verifyUrplugSignature(ctx, store, pkg); err != nil {
				if !allowUnsigned {
					return fmt.Errorf("verify %s: %w", entry.Name(), err)
				}
			}
		}
		report, err := evaluateUrplugCompatibility(pkg)
		if err != nil {
			return fmt.Errorf("compatibility %s: %w", entry.Name(), err)
		}
		if !report.Compatible {
			return &plugin.CompatibilityError{
				PluginID: pkg.Manifest.ID,
				Report:   report,
			}
		}
		if err := store.InstallPackage(ctx, pkg, allowUnsigned); err != nil {
			return fmt.Errorf("install %s: %w", entry.Name(), err)
		}
		seeded++
		_, _ = fmt.Fprintf(out, "seeded plugin %s@%s (%s)\n", pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest)
	}
	if seeded == 0 {
		_, _ = fmt.Fprintf(out, "no .urplug archives found in %s\n", dir)
	}
	return nil
}

func runPluginListCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: urmailctl plugin list")
	}
	items, err := store.ListPlugins(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tVERSION\tENABLED\tSTATUS")
	for _, it := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%s\n", it.PluginID, it.ActiveVersion, it.Enabled, it.Status)
	}
	return tw.Flush()
}

func runPluginToggleCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore, enabled bool) error {
	if len(args) != 1 {
		action := "enable"
		if !enabled {
			action = "disable"
		}
		return fmt.Errorf("usage: urmailctl plugin %s <id>", action)
	}
	id := strings.TrimSpace(args[0])
	if !pluginIDPattern.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	if err := store.SetPluginEnabled(ctx, id, enabled); err != nil {
		return err
	}
	state := "enabled"
	if !enabled {
		state = "disabled"
	}
	_, _ = fmt.Fprintf(out, "%s plugin %s\n", state, id)
	return nil
}

func runPluginRollbackCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	fsFlags := flag.NewFlagSet("plugin rollback", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	version := fsFlags.String("version", "", "target version to roll back to (defaults to previous installed version)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if fsFlags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl plugin rollback [--version VER] <id>")
	}
	id := strings.TrimSpace(fsFlags.Arg(0))
	if !pluginIDPattern.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	if err := store.RollbackPlugin(ctx, id, strings.TrimSpace(*version)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "rolled back plugin %s\n", id)
	return nil
}

func runPluginRemoveCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: urmailctl plugin remove <id>")
	}
	id := strings.TrimSpace(args[0])
	if !pluginIDPattern.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	if err := store.RemovePlugin(ctx, id); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "removed plugin %s\n", id)
	return nil
}

func runPluginTrustCmd(ctx context.Context, args []string, out io.Writer, store pluginCLIStore) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl plugin trust <add <publisher> <pubkey_b64> | list | remove <publisher> | revoke <publisher>>")
	}
	switch args[0] {
	case "add":
		if len(args) != 3 {
			return fmt.Errorf("usage: urmailctl plugin trust add <publisher> <pubkey_b64>")
		}
		pub := strings.TrimSpace(args[1])
		keyB64 := strings.TrimSpace(args[2])
		if pub == "" {
			return errors.New("publisher must not be empty")
		}
		rawKey, err := base64.StdEncoding.DecodeString(keyB64)
		if err != nil || len(rawKey) != ed25519.PublicKeySize {
			return errors.New("public key must be valid base64-encoded 32-byte Ed25519 key")
		}
		if err := store.AddTrustedPublisher(ctx, pub, keyB64); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "added trusted publisher %s\n", pub)
		return nil
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("usage: urmailctl plugin trust list")
		}
		entries, err := store.ListTrustedPublishers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PUBLISHER\tBUILTIN\tPUBLIC_KEY")
		for _, e := range entries {
			_, _ = fmt.Fprintf(tw, "%s\t%t\t%s\n", e.Publisher, e.BuiltIn, e.PublicKey)
		}
		return tw.Flush()
	case "remove":
		if len(args) != 2 {
			return fmt.Errorf("usage: urmailctl plugin trust remove <publisher>")
		}
		pub := strings.TrimSpace(args[1])
		if pub == officialPluginPublisher {
			return errors.New("cannot remove built-in official publisher")
		}
		if err := store.RemoveTrustedPublisher(ctx, pub); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "removed trusted publisher %s\n", pub)
		return nil
	case "revoke":
		if len(args) != 2 {
			return fmt.Errorf("usage: urmailctl plugin trust revoke <publisher>")
		}
		pub := strings.TrimSpace(args[1])
		if pub == officialPluginPublisher {
			return errors.New("cannot revoke built-in official publisher")
		}
		disabled, err := store.RevokeTrustedPublisher(ctx, pub)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "revoked trusted publisher %s (disabled %d plugins)\n", pub, len(disabled))
		return nil
	default:
		return fmt.Errorf("unknown plugin trust subcommand %q", args[0])
	}
}

func unpackUrplugArchive(raw []byte) (*urplugPackage, error) {
	pkg, err := plugin.UnpackArchive(raw)
	if err != nil {
		return nil, err
	}
	return &urplugPackage{
		Manifest:     pkg.Manifest,
		ManifestRaw:  pkg.ManifestRaw,
		WasmBytes:    pkg.WasmBytes,
		StaticFiles:  pkg.StaticFiles,
		UIFiles:      pkg.UIFiles,
		I18nFiles:    pkg.I18nFiles,
		SignatureB64: pkg.Signature,
		Digest:       pkg.Digest,
		ArchiveBytes: raw,
	}, nil
}

func collectSubdirFiles(dir string, jsonOnly bool) (map[string][]byte, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil //nolint:nilnil // absent optional subdir is not an error
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	out := make(map[string][]byte)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if jsonOnly && !strings.HasSuffix(rel, ".json") {
			return fmt.Errorf("file %q must end with .json", rel)
		}
		data, err := os.ReadFile(p) //nolint:gosec // CLI pack reads user-specified plugin subdir
		if err != nil {
			return err
		}
		out[rel] = data
		return nil
	})
	return out, err
}

func loadEd25519PrivateKey(spec string) (ed25519.PrivateKey, error) {
	rawText := spec
	if info, err := os.Stat(spec); err == nil && !info.IsDir() {
		data, err := os.ReadFile(spec) //nolint:gosec // CLI pack reads user-specified signing key file
		if err != nil {
			return nil, fmt.Errorf("read signing key file: %w", err)
		}
		if len(data) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(data), nil
		}
		if len(data) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(data), nil
		}
		rawText = strings.TrimSpace(string(data))
	}
	decoded, err := base64.StdEncoding.DecodeString(rawText)
	if err != nil {
		return nil, fmt.Errorf("decode base64 ed25519 private key: %w", err)
	}
	switch len(decoded) {
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	default:
		return nil, fmt.Errorf("invalid ed25519 private key length %d", len(decoded))
	}
}

func verifyUrplugSignature(ctx context.Context, store pluginCLIStore, pkg *urplugPackage) error {
	pubKeyB64, ok, err := store.LookupPublisherKey(ctx, pkg.Manifest.Publisher)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("untrusted publisher %q", pkg.Manifest.Publisher)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid public key for publisher %q", pkg.Manifest.Publisher)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(pkg.SignatureB64)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 signature encoding")
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(pkg.Digest), sigBytes) {
		return errors.New("Ed25519 signature verification failed")
	}
	return nil
}

func evaluateUrplugCompatibility(pkg *urplugPackage) (contracts.CompatibilityReport, error) {
	fullManifest, err := plugin.ParseManifest(pkg.ManifestRaw)
	if err != nil {
		return contracts.CompatibilityReport{}, fmt.Errorf("parse manifest.json for compatibility check: %w", err)
	}
	compatIn := fullManifest.EffectiveCompatibility()
	if strings.TrimSpace(compatIn.UrmailVersion) == "" {
		compatIn.UrmailVersion = "*"
	}
	coreVer := contracts.NormalizeCoreVersion(os.Getenv("URMAIL_CORE_VERSION"))
	return contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), compatIn), nil
}

func resolvePluginCLIStore(ctx context.Context, override pluginCLIStore) (pluginCLIStore, func(), error) {
	if override != nil {
		return override, func() {}, nil
	}
	dbURL := strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL"))
	if dbURL == "" {
		cfg, err := config.Load()
		if err == nil {
			dbURL = strings.TrimSpace(cfg.DatabaseURL)
		}
	}
	if dbURL == "" {
		return nil, func() {}, errors.New("URMAIL_DATABASE_URL is required for plugin database operations")
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return nil, func() {}, fmt.Errorf("connect database: %w", err)
	}
	return newPGPluginCLIStore(pool), pool.Close, nil
}

type cliPluginClientBinder struct {
	oauth *oauth.Service
}

func (b *cliPluginClientBinder) BindClient(ctx context.Context, tenantID int64, pluginID string, scopes []string) (string, string, error) {
	resp, err := b.oauth.RegisterInternalClient(ctx, oauth.DynamicClientRegistrationRequest{
		TenantID:                &tenantID,
		ClientName:              "plugin:" + pluginID,
		GrantTypes:              []string{"client_credentials"},
		Scopes:                  scopes,
		TokenEndpointAuthMethod: "client_secret_basic",
	})
	if err != nil {
		return "", "", err
	}
	return resp.Client.ClientID, resp.ClientSecret, nil
}

func resolvePluginCLIPepper() string {
	if v := strings.TrimSpace(os.Getenv("URMAIL_API_KEY_PEPPER")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("URMAIL_PRINCIPAL_SECRET")); v != "" {
		return v
	}
	return ""
}

func newPGPluginCLIStore(pool *pgxpool.Pool) *pgPluginCLIStore {
	pgStore := plugin.NewPGStore(pool)
	var svc *plugin.Service
	if pepper := resolvePluginCLIPepper(); pepper != "" {
		if oauthSvc, err := oauth.NewService(oauth.NewPGStore(pool), pepper); err == nil {
			if s, err := plugin.NewService(pgStore, &cliPluginClientBinder{oauth: oauthSvc}); err == nil {
				s.SetCoreVersion(contracts.NormalizeCoreVersion(os.Getenv("URMAIL_CORE_VERSION")))
				s.SetConfigPepper(pepper)
				svc = s
			}
		}
	}
	return &pgPluginCLIStore{
		pool:    pool,
		pgStore: pgStore,
		svc:     svc,
	}
}

type pgPluginCLIStore struct {
	pool    *pgxpool.Pool
	pgStore *plugin.PGStore
	svc     *plugin.Service
}

func (s *pgPluginCLIStore) InstallPackage(ctx context.Context, pkg *urplugPackage, allowUnsigned bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		INSERT INTO integration.plugin_packages (plugin_id, version, digest, package_bytes, signature, publisher, manifest)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (plugin_id, version) DO UPDATE
		SET digest = EXCLUDED.digest,
		    package_bytes = EXCLUDED.package_bytes,
		    signature = EXCLUDED.signature,
		    publisher = EXCLUDED.publisher,
		    manifest = EXCLUDED.manifest,
		    installed_at = NOW()
	`, pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest, pkg.ArchiveBytes, pkg.SignatureB64, pkg.Manifest.Publisher, pkg.ManifestRaw)
	if err != nil {
		return err
	}

	seenScopes := make(map[string]struct{})
	scopes := make([]string, 0, len(pkg.Manifest.Scopes)+len(pkg.Manifest.DelegatedScopes))
	for _, sc := range append(append([]string{}, pkg.Manifest.Scopes...), pkg.Manifest.DelegatedScopes...) {
		sc = strings.TrimSpace(sc)
		if sc == "" {
			continue
		}
		if _, ok := seenScopes[sc]; ok {
			continue
		}
		seenScopes[sc] = struct{}{}
		scopes = append(scopes, sc)
	}
	hosts := pkg.Manifest.AllowedHosts
	if hosts == nil {
		hosts = []string{}
	}
	hostCaps := pkg.Manifest.EffectiveHostCapabilities()
	if hostCaps == nil {
		hostCaps = []string{}
	}

	esmRenderMode := "iframe"
	if pkg.Manifest.Frontend != nil && strings.EqualFold(strings.TrimSpace(pkg.Manifest.Frontend.RenderMode), "esm") {
		esmRenderMode = "esm"
	}

	var isEnabled bool
	if pkg.CompatReport != nil {
		reasonJSON, mErr := json.Marshal(pkg.CompatReport)
		if mErr != nil {
			return mErr
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO integration.plugins (id, version, active_version, image_digest, manifest, publisher, approved_scopes, approved_hosts, approved_host_capabilities, approved_by_operator, enabled, status, install_source, incompatible_reason, checked_core_version, was_enabled_before_incompat, esm_render_mode, updated_at)
			VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, TRUE, FALSE, 'disabled_incompatible', 'cli', $9, $10, FALSE, $11, NOW())
			ON CONFLICT (id) DO UPDATE
			SET version = EXCLUDED.version,
			    active_version = EXCLUDED.active_version,
			    image_digest = EXCLUDED.image_digest,
			    manifest = EXCLUDED.manifest,
			    publisher = EXCLUDED.publisher,
			    approved_scopes = EXCLUDED.approved_scopes,
			    approved_hosts = EXCLUDED.approved_hosts,
			    approved_host_capabilities = EXCLUDED.approved_host_capabilities,
			    approved_by_operator = TRUE,
			    enabled = FALSE,
			    status = 'disabled_incompatible',
			    install_source = 'cli',
			    incompatible_reason = EXCLUDED.incompatible_reason,
			    checked_core_version = EXCLUDED.checked_core_version,
			    was_enabled_before_incompat = integration.plugins.enabled OR integration.plugins.was_enabled_before_incompat,
			    esm_authorized = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN true
			      ELSE false
			    END,
			    esm_authorized_publisher = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_publisher
			      ELSE ''
			    END,
			    esm_authorized_at = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_at
			      ELSE NULL
			    END,
			    esm_authorized_by = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_by
			      ELSE NULL
			    END,
			    esm_render_mode = EXCLUDED.esm_render_mode,
			    updated_at = NOW()
			RETURNING enabled
		`, pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest, pkg.ManifestRaw, pkg.Manifest.Publisher, scopes, hosts, hostCaps, reasonJSON, pkg.CompatReport.CheckedCoreVer, esmRenderMode).Scan(&isEnabled)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO integration.plugins (id, version, active_version, image_digest, manifest, publisher, approved_scopes, approved_hosts, approved_host_capabilities, approved_by_operator, enabled, status, install_source, esm_render_mode, updated_at)
			VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, TRUE, FALSE, 'stopped', 'cli', $9, NOW())
			ON CONFLICT (id) DO UPDATE
			SET version = EXCLUDED.version,
			    active_version = EXCLUDED.active_version,
			    image_digest = EXCLUDED.image_digest,
			    manifest = EXCLUDED.manifest,
			    publisher = EXCLUDED.publisher,
			    approved_scopes = EXCLUDED.approved_scopes,
			    approved_hosts = EXCLUDED.approved_hosts,
			    approved_host_capabilities = EXCLUDED.approved_host_capabilities,
			    approved_by_operator = TRUE,
			    install_source = 'cli',
			    esm_authorized = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN true
			      ELSE false
			    END,
			    esm_authorized_publisher = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_publisher
			      ELSE ''
			    END,
			    esm_authorized_at = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_at
			      ELSE NULL
			    END,
			    esm_authorized_by = CASE
			      WHEN integration.plugins.esm_authorized = true
			       AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			       AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			      THEN integration.plugins.esm_authorized_by
			      ELSE NULL
			    END,
			    esm_render_mode = EXCLUDED.esm_render_mode,
			    updated_at = NOW()
			RETURNING enabled
		`, pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest, pkg.ManifestRaw, pkg.Manifest.Publisher, scopes, hosts, hostCaps, esmRenderMode).Scan(&isEnabled)
	}
	if err != nil {
		return err
	}
	if err := syncPluginEventSubscriptionsTx(ctx, tx, pkg.Manifest.ID, pkg.Manifest.Events, isEnabled); err != nil {
		return err
	}
	if err := syncPluginHooksTx(ctx, tx, pkg.Manifest.ID, pkg.Manifest.Hooks, isEnabled); err != nil {
		return err
	}
	if err := syncPluginCapabilitiesTx(ctx, tx, pkg.Manifest.ID, pkg.Manifest.Provides, isEnabled); err != nil {
		return err
	}
	if allowUnsigned {
		detail := "allow_unsigned=true; source=cli"
		if pkg.SignatureB64 == "" {
			detail += "; unsigned_package=true"
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
			 VALUES (0, 0, 'install_unsigned', $1, $2, 'cli', $3)`,
			pkg.Manifest.ID, pkg.Digest, detail,
		); err != nil {
			return err
		}
	}

	_, _ = tx.Exec(ctx, `SELECT pg_notify('urmail_plugin_changed', $1)`, pkg.Manifest.ID)
	return tx.Commit(ctx)
}

func syncPluginEventSubscriptionsTx(ctx context.Context, tx pgx.Tx, pluginID string, events []string, enabled bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_event_subscriptions WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	for _, ev := range events {
		trimmed := strings.TrimSpace(ev)
		if trimmed == "" {
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_event_subscriptions (plugin_id, event_type, enabled)
			 VALUES ($1, $2, $3)
			 ON CONFLICT (plugin_id, event_type) DO UPDATE SET enabled = EXCLUDED.enabled`,
			pluginID, trimmed, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func syncPluginHooksTx(ctx context.Context, tx pgx.Tx, pluginID string, hooks []plugin.HookManifest, enabled bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_hooks WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	for _, h := range hooks {
		priority := h.Priority
		if priority == 0 {
			priority = 100
		}
		timeoutMS := h.TimeoutMS
		if timeoutMS <= 0 {
			timeoutMS = 1000
		}
		failPolicy := h.FailPolicy
		if failPolicy == "" {
			failPolicy = plugin.FailPolicyOpen
		}
		contractVer := parseContractVersionCLI(h.Stage)
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_hooks
			 (plugin_id, stage, contract_version, priority, timeout_ms, fail_policy, security_critical, enabled)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT (plugin_id, stage) DO UPDATE SET
			   contract_version = EXCLUDED.contract_version,
			   priority = EXCLUDED.priority,
			   timeout_ms = EXCLUDED.timeout_ms,
			   fail_policy = EXCLUDED.fail_policy,
			   security_critical = EXCLUDED.security_critical,
			   enabled = EXCLUDED.enabled`,
			pluginID, h.Stage, contractVer, priority, timeoutMS, failPolicy, h.SecurityCritical, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func syncPluginCapabilitiesTx(ctx context.Context, tx pgx.Tx, pluginID string, provides []string, enabled bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_capabilities WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	for _, capID := range provides {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_capabilities (plugin_id, capability, is_default, priority, enabled)
			 VALUES ($1, $2, false, 100, $3)
			 ON CONFLICT (plugin_id, capability) DO UPDATE SET enabled = EXCLUDED.enabled`,
			pluginID, capID, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func parseContractVersionCLI(id string) int {
	if idx := strings.LastIndexByte(id, '@'); idx >= 0 && idx+1 < len(id) {
		if v, err := strconv.Atoi(id[idx+1:]); err == nil && v > 0 {
			return v
		}
	}
	return 1
}

func (s *pgPluginCLIStore) ListPlugins(ctx context.Context) ([]pluginCLISummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(active_version, ''), enabled, COALESCE(status, 'stopped')
		FROM integration.plugins
		ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pluginCLISummary
	for rows.Next() {
		var item pluginCLISummary
		if err := rows.Scan(&item.PluginID, &item.ActiveVersion, &item.Enabled, &item.Status); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *pgPluginCLIStore) SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) error {
	if !enabled {
		if s.svc != nil {
			_, err := s.svc.DisablePlugin(ctx, pluginID)
			return err
		}
		_, err := s.pgStore.SetPluginEnabledWithApprovals(ctx, pluginID, false, nil, nil, nil, nil, "")
		return err
	}

	p, err := s.pgStore.GetPluginV2(ctx, pluginID)
	if err != nil {
		return err
	}
	coreVer := contracts.NormalizeCoreVersion(os.Getenv("URMAIL_CORE_VERSION"))
	report := contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), p.Manifest.EffectiveCompatibility())
	if !report.Compatible {
		return &plugin.CompatibilityError{
			PluginID: pluginID,
			Report:   report,
		}
	}

	var opts plugin.EnablePluginOptions
	if !p.ApprovedByOperator || len(p.ApprovedScopes) == 0 {
		opts.ApprovedScopes = append(append([]string{}, p.Manifest.Scopes...), p.Manifest.DelegatedScopes...)
	} else {
		opts.ApprovedScopes = p.ApprovedScopes
	}
	if !p.ApprovedByOperator || len(p.ApprovedHosts) == 0 {
		opts.ApprovedHosts = p.Manifest.AllowedHosts
	} else {
		opts.ApprovedHosts = p.ApprovedHosts
	}
	if s.svc != nil {
		_, err := s.svc.EnablePluginWithOptions(ctx, pluginID, opts)
		return err
	}

	hostCaps := p.Manifest.EffectiveHostCapabilities()
	if p.ApprovedByOperator && len(p.ApprovedHostCapabilities) > 0 {
		hostCaps = p.ApprovedHostCapabilities
	}
	hooks := p.Manifest.Hooks
	if p.ApprovedByOperator && len(p.ApprovedHooks) > 0 {
		hooks = p.ApprovedHooks
	}
	_, err = s.pgStore.SetPluginEnabledWithApprovals(ctx, pluginID, true, opts.ApprovedScopes, opts.ApprovedHosts, hostCaps, hooks, "")
	return err
}

func (s *pgPluginCLIStore) RollbackPlugin(ctx context.Context, pluginID, version string) error {
	if version == "" {
		err := s.pool.QueryRow(ctx, `
			SELECT p.version
			FROM integration.plugin_packages p
			JOIN integration.plugins pl ON pl.id = p.plugin_id
			WHERE p.plugin_id = $1 AND p.version <> pl.active_version
			ORDER BY p.installed_at DESC
			LIMIT 1
		`, pluginID).Scan(&version)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("no previous version available for plugin %q", pluginID)
			}
			return err
		}
	}
	if s.svc != nil {
		_, err := s.svc.RollbackPlugin(ctx, pluginID, version)
		return err
	}
	pkg, err := s.pgStore.GetPackage(ctx, pluginID, version)
	if err != nil {
		if errors.Is(err, plugin.ErrPackageNotFound) {
			return fmt.Errorf("plugin %q version %q not found", pluginID, version)
		}
		return err
	}
	coreVer := contracts.NormalizeCoreVersion(os.Getenv("URMAIL_CORE_VERSION"))
	report := contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), pkg.Manifest.EffectiveCompatibility())
	if !report.Compatible {
		return &plugin.CompatibilityError{
			PluginID: pluginID,
			Report:   report,
		}
	}
	_, err = s.pgStore.RollbackPlugin(ctx, pluginID, version)
	return err
}

func (s *pgPluginCLIStore) RemovePlugin(ctx context.Context, pluginID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM integration.plugins WHERE id = $1`, pluginID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("plugin %q not found", pluginID)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_packages WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	_, _ = tx.Exec(ctx, `SELECT pg_notify('urmail_plugin_changed', $1)`, pluginID)
	return tx.Commit(ctx)
}

func (s *pgPluginCLIStore) AddTrustedPublisher(ctx context.Context, publisher, pubkeyB64 string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO integration.plugin_trusted_publishers (publisher, public_key_b64)
		VALUES ($1, $2)
		ON CONFLICT (publisher) DO UPDATE SET public_key_b64 = EXCLUDED.public_key_b64
	`, publisher, pubkeyB64)
	return err
}

func (s *pgPluginCLIStore) ListTrustedPublishers(ctx context.Context) ([]trustedPublisherEntry, error) {
	out := []trustedPublisherEntry{{
		Publisher: officialPluginPublisher,
		PublicKey: officialPluginPubKeyB64,
		BuiltIn:   true,
	}}
	rows, err := s.pool.Query(ctx, `SELECT publisher, public_key_b64 FROM integration.plugin_trusted_publishers ORDER BY publisher`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e trustedPublisherEntry
		if err := rows.Scan(&e.Publisher, &e.PublicKey); err != nil {
			return nil, err
		}
		if e.Publisher == officialPluginPublisher {
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *pgPluginCLIStore) RemoveTrustedPublisher(ctx context.Context, publisher string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM integration.plugin_trusted_publishers WHERE publisher = $1`, publisher)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("trusted publisher %q not found", publisher)
	}
	return nil
}

func (s *pgPluginCLIStore) RevokeTrustedPublisher(ctx context.Context, publisher string) ([]string, error) {
	return s.pgStore.RevokeTrustedPublisher(ctx, publisher)
}

func (s *pgPluginCLIStore) LookupPublisherKey(ctx context.Context, publisher string) (string, bool, error) {
	if publisher == officialPluginPublisher {
		return officialPluginPubKeyB64, true, nil
	}
	var key string
	err := s.pool.QueryRow(ctx, `SELECT public_key_b64 FROM integration.plugin_trusted_publishers WHERE publisher = $1 AND revoked_at IS NULL`, publisher).Scan(&key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return key, true, nil
}

func writeFileAtomicSimple(path string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".plugin-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
