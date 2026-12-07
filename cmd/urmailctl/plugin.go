package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	officialPluginPublisher = "urmail-official"
	officialPluginPubKeyB64 = "7sW2q+1G8k2V2m0w6sF7j9v2y4L8n1p3q5r7t9v1x3Y="
	maxUrplugEntryBytes     = 32 << 20
	maxUrplugTotalBytes     = 64 << 20
)

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)

type urplugManifest struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	Publisher      string          `json:"publisher"`
	Description    string          `json:"description,omitempty"`
	License        string          `json:"license,omitempty"`
	MinHostVersion string          `json:"min_host_version,omitempty"`
	Scopes         []string        `json:"scopes,omitempty"`
	Delegated      []string        `json:"delegated_scopes,omitempty"`
	AccountLinking *bool           `json:"account_linking,omitempty"`
	Events         []string        `json:"events,omitempty"`
	AllowedHosts   []string        `json:"allowed_hosts,omitempty"`
	Hooks          json.RawMessage `json:"hooks,omitempty"`
	UISlots        json.RawMessage `json:"ui_slots,omitempty"`
}

type urplugPackage struct {
	Manifest     urplugManifest
	ManifestRaw  []byte
	WasmBytes    []byte
	StaticFiles  map[string][]byte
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
	manifest, err := parseAndValidateUrplugManifest(manifestRaw)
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

	archiveBytes, digest, sigB64, err := buildUrplugArchive(manifestRaw, wasmBytes, staticFiles, i18nFiles, privKey)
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

	var fullManifest plugin.Manifest
	if err := json.Unmarshal(pkg.ManifestRaw, &fullManifest); err != nil {
		return fmt.Errorf("parse manifest.json for compatibility check: %w", err)
	}
	compatIn := fullManifest.EffectiveCompatibility()
	if strings.TrimSpace(compatIn.UrmailVersion) == "" {
		compatIn.UrmailVersion = "*"
	}
	coreVer := strings.TrimPrefix(strings.TrimSpace(os.Getenv("URMAIL_CORE_VERSION")), "v")
	if coreVer == "" || strings.EqualFold(coreVer, "dev") {
		coreVer = "1.0.0"
	} else if _, err := contracts.ParseSemVer(coreVer); err != nil {
		coreVer = "1.0.0"
	}
	report := contracts.EvaluatePlugin(contracts.CurrentCoreContracts(coreVer), compatIn)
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
		return fmt.Errorf("usage: urmailctl plugin trust <add <publisher> <pubkey_b64> | list | remove <publisher>>")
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
	default:
		return fmt.Errorf("unknown plugin trust subcommand %q", args[0])
	}
}

func parseAndValidateUrplugManifest(raw []byte) (urplugManifest, error) {
	var m urplugManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return urplugManifest{}, fmt.Errorf("parse manifest.json: %w", err)
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return urplugManifest{}, fmt.Errorf("invalid plugin id %q", m.ID)
	}
	if strings.TrimSpace(m.Version) == "" {
		return urplugManifest{}, errors.New("manifest version is required")
	}
	if strings.TrimSpace(m.Publisher) == "" {
		return urplugManifest{}, errors.New("manifest publisher is required")
	}
	if isNonEmptyJSONArrayOrObject(m.Hooks) {
		return urplugManifest{}, errors.New("manifest hooks must be empty (not supported)")
	}
	if isNonEmptyJSONArrayOrObject(m.UISlots) {
		return urplugManifest{}, errors.New("manifest ui_slots must be empty (not supported)")
	}
	return m, nil
}

func isNonEmptyJSONArrayOrObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) || bytes.Equal(trimmed, []byte("{}")) {
		return false
	}
	return true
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

func buildUrplugArchive(manifestRaw, wasmBytes []byte, staticFiles, i18nFiles map[string][]byte, privKey ed25519.PrivateKey) ([]byte, string, string, error) {
	entries := make(map[string][]byte, 2+len(staticFiles)+len(i18nFiles))
	entries["manifest.json"] = manifestRaw
	entries["plugin.wasm"] = wasmBytes
	for rel, data := range staticFiles {
		clean := path.Clean(rel)
		if strings.HasPrefix(clean, "..") || path.IsAbs(clean) {
			return nil, "", "", fmt.Errorf("invalid static path %q", rel)
		}
		entries["static/"+clean] = data
	}
	for rel, data := range i18nFiles {
		clean := path.Clean(rel)
		if strings.HasPrefix(clean, "..") || path.IsAbs(clean) {
			return nil, "", "", fmt.Errorf("invalid i18n path %q", rel)
		}
		entries["i18n/"+clean] = data
	}

	digest := computeUrplugDigest(entries)
	var sigB64 string
	if privKey != nil {
		sig := ed25519.Sign(privKey, []byte(digest))
		sigB64 = base64.StdEncoding.EncodeToString(sig)
	}

	names := make([]string, 0, len(entries)+1)
	for k := range entries {
		names = append(names, k)
	}
	sort.Strings(names)
	if sigB64 != "" {
		entries["signature"] = []byte(sigB64)
		names = append(names, "signature")
	}

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, name := range names {
		data := entries[name]
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			ModTime:  time.Unix(0, 0).UTC(),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, "", "", err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, "", "", err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", "", err
	}
	if err := gw.Close(); err != nil {
		return nil, "", "", err
	}
	return buf.Bytes(), digest, sigB64, nil
}

func unpackUrplugArchive(raw []byte) (*urplugPackage, error) {
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("open .urplug gzip: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	entries := make(map[string][]byte)
	var totalBytes int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read .urplug tar: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("unsupported tar entry type for %q", hdr.Name)
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if strings.HasPrefix(clean, "..") || path.IsAbs(clean) || clean == "." {
			return nil, fmt.Errorf("unsafe tar entry path %q", hdr.Name)
		}
		if hdr.Size > maxUrplugEntryBytes {
			return nil, fmt.Errorf("entry %q exceeds max size", clean)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxUrplugEntryBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxUrplugEntryBytes {
			return nil, fmt.Errorf("entry %q exceeds max size", clean)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxUrplugTotalBytes {
			return nil, errors.New("archive exceeds max uncompressed size")
		}
		entries[clean] = data
	}

	manifestRaw, ok := entries["manifest.json"]
	if !ok {
		return nil, errors.New("missing manifest.json in .urplug")
	}
	manifest, err := parseAndValidateUrplugManifest(manifestRaw)
	if err != nil {
		return nil, err
	}
	wasmBytes, ok := entries["plugin.wasm"]
	if !ok || len(wasmBytes) == 0 {
		return nil, errors.New("missing or empty plugin.wasm in .urplug")
	}

	sigB64 := strings.TrimSpace(string(entries["signature"]))
	delete(entries, "signature")

	staticFiles := make(map[string][]byte)
	i18nFiles := make(map[string][]byte)
	for k, v := range entries {
		switch {
		case strings.HasPrefix(k, "static/"):
			staticFiles[strings.TrimPrefix(k, "static/")] = v
		case strings.HasPrefix(k, "i18n/"):
			i18nFiles[strings.TrimPrefix(k, "i18n/")] = v
		}
	}

	return &urplugPackage{
		Manifest:     manifest,
		ManifestRaw:  manifestRaw,
		WasmBytes:    wasmBytes,
		StaticFiles:  staticFiles,
		I18nFiles:    i18nFiles,
		SignatureB64: sigB64,
		Digest:       computeUrplugDigest(entries),
		ArchiveBytes: raw,
	}, nil
}

func computeUrplugDigest(entries map[string][]byte) string {
	names := make([]string, 0, len(entries))
	for k := range entries {
		if k == "signature" {
			continue
		}
		names = append(names, k)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		data := entries[name]
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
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
	return &pgPluginCLIStore{pool: pool}, pool.Close, nil
}

type pgPluginCLIStore struct {
	pool *pgxpool.Pool
}

func (s *pgPluginCLIStore) InstallPackage(ctx context.Context, pkg *urplugPackage, allowUnsigned bool) error {
	_ = allowUnsigned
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
	scopes := make([]string, 0, len(pkg.Manifest.Scopes)+len(pkg.Manifest.Delegated))
	for _, sc := range append(append([]string{}, pkg.Manifest.Scopes...), pkg.Manifest.Delegated...) {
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

	var isEnabled bool
	if pkg.CompatReport != nil {
		reasonJSON, mErr := json.Marshal(pkg.CompatReport)
		if mErr != nil {
			return mErr
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO integration.plugins (id, version, active_version, image_digest, manifest, publisher, approved_scopes, approved_hosts, approved_by_operator, enabled, status, incompatible_reason, checked_core_version, was_enabled_before_incompat, updated_at)
			VALUES ($1, $2, $2, $3, $4, $5, $6, $7, TRUE, FALSE, 'disabled_incompatible', $8, $9, FALSE, NOW())
			ON CONFLICT (id) DO UPDATE
			SET version = EXCLUDED.version,
			    active_version = EXCLUDED.active_version,
			    image_digest = EXCLUDED.image_digest,
			    manifest = EXCLUDED.manifest,
			    publisher = EXCLUDED.publisher,
			    approved_scopes = EXCLUDED.approved_scopes,
			    approved_hosts = EXCLUDED.approved_hosts,
			    approved_by_operator = TRUE,
			    enabled = FALSE,
			    status = 'disabled_incompatible',
			    incompatible_reason = EXCLUDED.incompatible_reason,
			    checked_core_version = EXCLUDED.checked_core_version,
			    was_enabled_before_incompat = integration.plugins.enabled OR integration.plugins.was_enabled_before_incompat,
			    updated_at = NOW()
			RETURNING enabled
		`, pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest, pkg.ManifestRaw, pkg.Manifest.Publisher, scopes, hosts, reasonJSON, pkg.CompatReport.CheckedCoreVer).Scan(&isEnabled)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO integration.plugins (id, version, active_version, image_digest, manifest, publisher, approved_scopes, approved_hosts, approved_by_operator, enabled, status, updated_at)
			VALUES ($1, $2, $2, $3, $4, $5, $6, $7, TRUE, FALSE, 'stopped', NOW())
			ON CONFLICT (id) DO UPDATE
			SET version = EXCLUDED.version,
			    active_version = EXCLUDED.active_version,
			    image_digest = EXCLUDED.image_digest,
			    manifest = EXCLUDED.manifest,
			    publisher = EXCLUDED.publisher,
			    approved_scopes = EXCLUDED.approved_scopes,
			    approved_hosts = EXCLUDED.approved_hosts,
			    approved_by_operator = TRUE,
			    updated_at = NOW()
			RETURNING enabled
		`, pkg.Manifest.ID, pkg.Manifest.Version, pkg.Digest, pkg.ManifestRaw, pkg.Manifest.Publisher, scopes, hosts).Scan(&isEnabled)
	}
	if err != nil {
		return err
	}
	if err := syncPluginEventSubscriptionsTx(ctx, tx, pkg.Manifest.ID, pkg.Manifest.Events, isEnabled); err != nil {
		return err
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
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var eventsRaw []byte
	err = tx.QueryRow(ctx, `
		UPDATE integration.plugins
		SET enabled = $2,
		    approved_by_operator = CASE WHEN $2 THEN TRUE ELSE approved_by_operator END,
		    status = CASE WHEN $2 THEN 'running' ELSE 'stopped' END,
		    last_error = CASE WHEN $2 THEN '' ELSE last_error END,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING COALESCE(manifest->'events', '[]'::jsonb)
	`, pluginID, enabled).Scan(&eventsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("plugin %q not found", pluginID)
	}
	if err != nil {
		return err
	}
	var events []string
	if len(eventsRaw) > 0 {
		_ = json.Unmarshal(eventsRaw, &events)
	}
	if err := syncPluginEventSubscriptionsTx(ctx, tx, pluginID, events, enabled); err != nil {
		return err
	}
	_, _ = tx.Exec(ctx, `SELECT pg_notify('urmail_plugin_changed', $1)`, pluginID)
	return tx.Commit(ctx)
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
	tag, err := s.pool.Exec(ctx, `
		UPDATE integration.plugins
		SET active_version = $2, version = $2, updated_at = NOW()
		WHERE id = $1
		  AND EXISTS (SELECT 1 FROM integration.plugin_packages WHERE plugin_id = $1 AND version = $2)
	`, pluginID, version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("plugin %q version %q not found", pluginID, version)
	}
	_, _ = s.pool.Exec(ctx, `SELECT pg_notify('urmail_plugin_changed', $1)`, pluginID)
	return nil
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

func (s *pgPluginCLIStore) LookupPublisherKey(ctx context.Context, publisher string) (string, bool, error) {
	if publisher == officialPluginPublisher {
		return officialPluginPubKeyB64, true, nil
	}
	var key string
	err := s.pool.QueryRow(ctx, `SELECT public_key_b64 FROM integration.plugin_trusted_publishers WHERE publisher = $1`, publisher).Scan(&key)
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
