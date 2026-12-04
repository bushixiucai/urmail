package agentd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// OpPluginInstall renders a fixed-template Compose service for an approved plugin digest.
	OpPluginInstall = "plugin.install"
	// OpPluginRemove removes a plugin's Compose override file.
	OpPluginRemove = "plugin.remove"

	defaultPluginComposeDir = "/etc/urmail/plugins.d"
)

var (
	pluginIDWhitelistPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	pluginBareDigestPattern     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	pluginOCIDigestImagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,200}@sha256:[0-9a-f]{64}$`)
)

// PluginInstallParams are the strictly whitelisted parameters for plugin.install.
type PluginInstallParams struct {
	PluginID string `json:"plugin_id"`
	Digest   string `json:"digest"`
}

// PluginRemoveParams are the strictly whitelisted parameters for plugin.remove.
type PluginRemoveParams struct {
	PluginID string `json:"plugin_id"`
}

// ValidatePluginID checks that pluginID matches the strict lowercase slug whitelist.
func ValidatePluginID(pluginID string) error {
	if !pluginIDWhitelistPattern.MatchString(pluginID) {
		return fmt.Errorf("%w: invalid plugin_id %q", ErrRejected, pluginID)
	}
	return nil
}

// ValidatePluginDigest checks that digest is a valid sha256 digest or oci@sha256:digest reference
// without shell metacharacters, whitespace, or path traversal.
func ValidatePluginDigest(digest string) error {
	if digest == "" || strings.Contains(digest, "..") || strings.ContainsAny(digest, " \t\r\n;|&$`\\\"'<>(){}[]!*?") {
		return fmt.Errorf("%w: invalid plugin digest %q", ErrRejected, digest)
	}
	if pluginBareDigestPattern.MatchString(digest) || pluginOCIDigestImagePattern.MatchString(digest) {
		return nil
	}
	return fmt.Errorf("%w: invalid plugin digest %q", ErrRejected, digest)
}

// RenderPluginCompose renders a fixed, hardened Compose override YAML for a plugin.
// It never emits privileged mode, host networking, or host path mounts.
func RenderPluginCompose(pluginID, digest string) (string, error) {
	if err := ValidatePluginID(pluginID); err != nil {
		return "", err
	}
	if err := ValidatePluginDigest(digest); err != nil {
		return "", err
	}

	imageRef := digest
	if pluginBareDigestPattern.MatchString(digest) {
		imageRef = fmt.Sprintf("ghcr.io/urmail/plugin-%s@%s", pluginID, digest)
	}

	var b strings.Builder
	b.WriteString("# Managed by urmaild-agent (plugin.install). Do not edit manually.\n")
	b.WriteString("services:\n")
	fmt.Fprintf(&b, "  urmail-plugin-%s:\n", pluginID)
	fmt.Fprintf(&b, "    image: %s\n", imageRef)
	b.WriteString("    restart: unless-stopped\n")
	b.WriteString("    read_only: true\n")
	b.WriteString("    cap_drop:\n")
	b.WriteString("      - ALL\n")
	b.WriteString("    security_opt:\n")
	b.WriteString("      - no-new-privileges:true\n")
	b.WriteString("    networks:\n")
	b.WriteString("      - urmail-plugins\n")
	b.WriteString("    environment:\n")
	fmt.Fprintf(&b, "      URMAIL_PLUGIN_ID: %s\n", pluginID)

	rendered := b.String()
	// Defense-in-depth invariant check on the rendered template.
	if strings.Contains(rendered, "privileged:") || strings.Contains(rendered, "network_mode:") || strings.Contains(rendered, "volumes:") {
		return "", fmt.Errorf("%w: rendered compose violates plugin sandbox policy", ErrRejected)
	}
	return rendered, nil
}

// PluginInstall handles the agentd plugin.install operation.
func PluginInstall(params json.RawMessage) (string, string, error) {
	return pluginInstallToDir(params, defaultPluginComposeDir, allowedWriteRoots)
}

// PluginRemove handles the agentd plugin.remove operation.
func PluginRemove(params json.RawMessage) (string, string, error) {
	return pluginRemoveFromDir(params, defaultPluginComposeDir, allowedWriteRoots)
}

func pluginInstallToDir(params json.RawMessage, composeDir string, roots []string) (string, string, error) {
	var args PluginInstallParams
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if dec.More() {
		return "", "", fmt.Errorf("%w: trailing parameters", ErrRejected)
	}

	rendered, err := RenderPluginCompose(args.PluginID, args.Digest)
	if err != nil {
		return "", "", err
	}

	targetPath := filepath.Join(composeDir, args.PluginID+".compose.yml")
	cleaned, err := writeFileAtomic(targetPath, []byte(rendered), 0o644, roots)
	if err != nil {
		return "", "", err
	}

	return fmt.Sprintf("installed plugin %s compose override at %s", args.PluginID, cleaned), "", nil
}

func pluginRemoveFromDir(params json.RawMessage, composeDir string, roots []string) (string, string, error) {
	var args PluginRemoveParams
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if dec.More() {
		return "", "", fmt.Errorf("%w: trailing parameters", ErrRejected)
	}

	if err := ValidatePluginID(args.PluginID); err != nil {
		return "", "", err
	}

	targetPath := filepath.Join(composeDir, args.PluginID+".compose.yml")
	cleaned, _, err := resolveAllowedPath(targetPath, roots)
	if err != nil {
		return "", "", err
	}

	if err := os.Remove(cleaned); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Sprintf("plugin %s compose override already absent", args.PluginID), "", nil
		}
		return "", "", err
	}
	return fmt.Sprintf("removed plugin %s compose override at %s", args.PluginID, cleaned), "", nil
}
