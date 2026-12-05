package plugin

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/agentd"
)

var (
	// ErrAgentUnavailable indicates urmaild-agent socket is unconfigured or unreachable.
	ErrAgentUnavailable = errors.New("plugin: urmaild-agent unavailable")
	// ErrCosignVerificationFailed indicates OCI cosign signature verification failed.
	ErrCosignVerificationFailed = errors.New("plugin: cosign signature verification failed")
)

// CosignVerifier verifies an OCI image@sha256:digest reference using cosign.
type CosignVerifier interface {
	Verify(ctx context.Context, imageRef string) error
}

// ExecCosignVerifier invokes the local cosign binary without shell interpolation.
type ExecCosignVerifier struct {
	BinaryPath string
	PublicKey  string
	Strict     bool
}

// Verify runs `cosign verify --key <PublicKey> <imageRef>` when configured.
// If Strict is false and cosign or PublicKey is unavailable, it returns nil.
func (v *ExecCosignVerifier) Verify(ctx context.Context, imageRef string) error {
	if err := agentd.ValidatePluginDigest(imageRef); err != nil {
		return fmt.Errorf("%w: %v", ErrCosignVerificationFailed, err)
	}
	pubKey := strings.TrimSpace(v.PublicKey)
	if pubKey == "" {
		if v.Strict {
			return fmt.Errorf("%w: cosign public key is not configured", ErrCosignVerificationFailed)
		}
		return nil
	}
	bin := strings.TrimSpace(v.BinaryPath)
	if bin == "" {
		bin = "cosign"
	}
	if _, err := exec.LookPath(bin); err != nil {
		if v.Strict {
			return fmt.Errorf("%w: cosign binary not found: %v", ErrCosignVerificationFailed, err)
		}
		return nil
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(verifyCtx, bin, "verify", "--key", pubKey, imageRef) // #nosec G204 -- validated digest ref and fixed binary args
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %v (%s)", ErrCosignVerificationFailed, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// AgentPluginExecutor delegates privileged Compose plugin install/remove to urmaild-agent.
type AgentPluginExecutor interface {
	InstallPlugin(ctx context.Context, pluginID, digest string) error
	RemovePlugin(ctx context.Context, pluginID string) error
}

// SocketAgentExecutor calls urmaild-agent over its unix socket using strict whitelisted ops.
type SocketAgentExecutor struct {
	SocketPath string
}

// InstallPlugin calls agentd.OpPluginInstall via the unix socket.
func (e *SocketAgentExecutor) InstallPlugin(ctx context.Context, pluginID, digest string) error {
	sock := strings.TrimSpace(e.SocketPath)
	if sock == "" {
		return ErrAgentUnavailable
	}
	client := agent.NewClient(sock)
	resp, err := client.Do(ctx, agentd.OpPluginInstall, agentd.PluginInstallParams{
		PluginID: pluginID,
		Digest:   digest,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAgentUnavailable, err)
	}
	if resp != nil && !resp.OK {
		return fmt.Errorf("plugin: agent rejected install: %s", resp.Error)
	}
	return nil
}

// RemovePlugin calls agentd.OpPluginRemove via the unix socket.
func (e *SocketAgentExecutor) RemovePlugin(ctx context.Context, pluginID string) error {
	sock := strings.TrimSpace(e.SocketPath)
	if sock == "" {
		return ErrAgentUnavailable
	}
	client := agent.NewClient(sock)
	resp, err := client.Do(ctx, agentd.OpPluginRemove, agentd.PluginRemoveParams{
		PluginID: pluginID,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAgentUnavailable, err)
	}
	if resp != nil && !resp.OK {
		return fmt.Errorf("plugin: agent rejected remove: %s", resp.Error)
	}
	return nil
}
