package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

type memUpgradeCheckStore struct {
	plugins  []plugin.PluginRecord
	packages map[string][]plugin.PackageRecord
}

func (m *memUpgradeCheckStore) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	return m.plugins, nil
}

func (m *memUpgradeCheckStore) ListPackages(_ context.Context, pluginID string) ([]plugin.PackageRecord, error) {
	return m.packages[pluginID], nil
}

func TestUpgradeCheckCLI(t *testing.T) {
	ctx := context.Background()
	store := &memUpgradeCheckStore{
		plugins: []plugin.PluginRecord{
			{
				ID:      "ok-plugin",
				Version: "1.0.0",
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					SchemaVersion: 5,
					ID:            "ok-plugin",
					Version:       "1.0.0",
					Compatibility: &plugin.CompatibilityManifest{
						CoreSDK:       "^3.0.0",
						HostABI:       ">=3.0.0 <4.0.0",
						HostAPI:       ">=1.0.0 <2.0.0",
						UrmailVersion: ">=1.0.0 <3.0.0",
					},
				},
			},
			{
				ID:      "old-plugin",
				Version: "1.0.0",
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					SchemaVersion: 4,
					ID:            "old-plugin",
					Version:       "1.0.0",
					Compatibility: &plugin.CompatibilityManifest{
						CoreSDK:       "^2.0.0",
						HostABI:       ">=2.0.0 <3.0.0",
						HostAPI:       ">=1.0.0 <2.0.0",
						UrmailVersion: ">=1.0.0 <2.0.0",
					},
				},
			},
		},
		packages: map[string][]plugin.PackageRecord{
			"old-plugin": {
				{
					PluginID: "old-plugin",
					Version:  "2.0.0",
					Manifest: plugin.Manifest{
						SchemaVersion: 5,
						ID:            "old-plugin",
						Version:       "2.0.0",
						Compatibility: &plugin.CompatibilityManifest{
							CoreSDK:       "^3.0.0",
							HostABI:       ">=3.0.0 <4.0.0",
							HostAPI:       ">=1.0.0 <2.0.0",
							UrmailVersion: ">=1.0.0 <3.0.0",
						},
					},
				},
			},
		},
	}

	t.Run("json output", func(t *testing.T) {
		var out bytes.Buffer
		if err := runUpgradeCheckWithStore(ctx, []string{"--target", "2.0.0", "--json"}, &out, store); err != nil {
			t.Fatalf("upgrade-check --json failed: %v", err)
		}
		var rep plugin.UpgradePreflightReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("unmarshal json: %v", err)
		}
		if rep.TargetVersion != "2.0.0" {
			t.Fatalf("expected target 2.0.0, got %q", rep.TargetVersion)
		}
		if len(rep.Compatible) != 1 || len(rep.WillDisable) != 1 || len(rep.AvailableUpdates) != 1 {
			t.Fatalf("unexpected report counts: %+v", rep)
		}
	})

	t.Run("text output and contracts-file", func(t *testing.T) {
		contractsPath := filepath.Join(t.TempDir(), "contracts.json")
		c := contracts.CurrentCoreContracts("2.0.0")
		c.PluginHostABI = "4.0.0"
		raw, _ := json.Marshal(c)
		if err := os.WriteFile(contractsPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runUpgradeCheckWithStore(ctx, []string{"--target", "2.0.0", "--contracts-file", contractsPath}, &out, store); err != nil {
			t.Fatalf("upgrade-check text failed: %v", err)
		}
		if !strings.Contains(out.String(), "Will disable: 2") {
			t.Fatalf("expected 2 disabled in output, got:\n%s", out.String())
		}
	})

	t.Run("missing or invalid target", func(t *testing.T) {
		var out bytes.Buffer
		if err := runUpgradeCheckWithStore(ctx, nil, &out, store); err == nil {
			t.Fatal("expected error when --target is missing")
		}
		if err := runUpgradeCheckWithStore(ctx, []string{"--target", "bad"}, &out, store); err == nil {
			t.Fatal("expected error when --target is invalid")
		}
	})
}
