package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bushixiucai/urmail/internal/agentd"
)

const defaultCLIPluginComposeDir = "/etc/urmail/plugins.d"

func runPlugin(ctx context.Context, args []string) error {
	return runPluginWithWriter(ctx, args, os.Stdout)
}

func runPluginWithWriter(ctx context.Context, args []string, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl plugin <install <oci@sha256:digest> | remove <id> | list>")
	}

	switch args[0] {
	case "install":
		return runPluginInstall(args[1:], out)
	case "remove":
		return runPluginRemove(args[1:], out)
	case "list":
		return runPluginList(args[1:], out)
	default:
		return fmt.Errorf("unknown plugin subcommand %q (expected install, remove, or list)", args[0])
	}
}

func runPluginInstall(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("plugin install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	pluginID := flags.String("id", "", "plugin id (defaults to OCI repository basename)")
	outDir := flags.String("out-dir", resolvePluginComposeDir(), "directory for plugin compose override files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl plugin install [--id ID] [--out-dir DIR] <oci@sha256:digest>")
	}

	imageRef := strings.TrimSpace(flags.Arg(0))
	if !strings.Contains(imageRef, "@sha256:") {
		return fmt.Errorf("plugin install requires an immutable OCI digest reference (<image>@sha256:<hex>): %q", imageRef)
	}
	if err := agentd.ValidatePluginDigest(imageRef); err != nil {
		return err
	}

	id := strings.TrimSpace(*pluginID)
	if id == "" {
		id = derivePluginIDFromImage(imageRef)
	}
	if err := agentd.ValidatePluginID(id); err != nil {
		return err
	}

	rendered, err := agentd.RenderPluginCompose(id, imageRef)
	if err != nil {
		return err
	}

	dir := filepath.Clean(*outDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create plugin compose dir %s: %w", dir, err)
	}

	target := filepath.Join(dir, id+".compose.yml")
	if err := writeFileAtomicSimple(target, []byte(rendered), 0o644); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "installed plugin %s -> %s\n", id, target)
	return nil
}

func runPluginRemove(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("plugin remove", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	outDir := flags.String("out-dir", resolvePluginComposeDir(), "directory for plugin compose override files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return fmt.Errorf("usage: urmailctl plugin remove [--out-dir DIR] <id>")
	}

	id := strings.TrimSpace(flags.Arg(0))
	if err := agentd.ValidatePluginID(id); err != nil {
		return err
	}

	target := filepath.Join(filepath.Clean(*outDir), id+".compose.yml")
	if err := os.Remove(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("plugin %q is not installed at %s", id, target)
		}
		return err
	}

	_, _ = fmt.Fprintf(out, "removed plugin %s (%s)\n", id, target)
	return nil
}

func runPluginList(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("plugin list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	outDir := flags.String("out-dir", resolvePluginComposeDir(), "directory for plugin compose override files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("usage: urmailctl plugin list [--out-dir DIR]")
	}

	dir := filepath.Clean(*outDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".compose.yml") {
			ids = append(ids, strings.TrimSuffix(name, ".compose.yml"))
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		_, _ = fmt.Fprintln(out, id)
	}
	return nil
}

func resolvePluginComposeDir() string {
	if v := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_COMPOSE_DIR")); v != "" {
		return v
	}
	return defaultCLIPluginComposeDir
}

func derivePluginIDFromImage(imageRef string) string {
	repo, _, _ := strings.Cut(imageRef, "@")
	idx := strings.LastIndex(repo, "/")
	if idx >= 0 && idx+1 < len(repo) {
		return repo[idx+1:]
	}
	return repo
}

func writeFileAtomicSimple(path string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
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
