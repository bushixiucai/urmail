package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

type stubUpgradePluginLister struct {
	plugins  []plugin.PluginRecord
	packages map[string][]plugin.PackageRecord
}

func (s *stubUpgradePluginLister) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	return s.plugins, nil
}

func (s *stubUpgradePluginLister) ListPackages(_ context.Context, pluginID string) ([]plugin.PackageRecord, error) {
	return s.packages[pluginID], nil
}

func TestUpgradeCheckHandler_Post(t *testing.T) {
	gin.SetMode(gin.TestMode)

	lister := &stubUpgradePluginLister{
		plugins: []plugin.PluginRecord{
			{
				ID:      "compat-plugin",
				Version: "1.0.0",
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					SchemaVersion: 3,
					ID:            "compat-plugin",
					Version:       "1.0.0",
					Compatibility: &plugin.CompatibilityManifest{
						HostABI:       ">=2.0.0 <3.0.0",
						HostAPI:       ">=1.0.0 <2.0.0",
						UrmailVersion: ">=1.0.0 <3.0.0",
					},
				},
			},
			{
				ID:      "breaking-plugin",
				Version: "1.0.0",
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					SchemaVersion: 3,
					ID:            "breaking-plugin",
					Version:       "1.0.0",
					Compatibility: &plugin.CompatibilityManifest{
						HostABI:       ">=2.0.0 <3.0.0",
						HostAPI:       ">=1.0.0 <2.0.0",
						UrmailVersion: ">=1.0.0 <2.0.0",
					},
				},
			},
		},
		packages: map[string][]plugin.PackageRecord{
			"breaking-plugin": {
				{
					PluginID: "breaking-plugin",
					Version:  "2.0.0",
					Manifest: plugin.Manifest{
						SchemaVersion: 3,
						ID:            "breaking-plugin",
						Version:       "2.0.0",
						Compatibility: &plugin.CompatibilityManifest{
							HostABI:       ">=2.0.0 <3.0.0",
							HostAPI:       ">=1.0.0 <2.0.0",
							UrmailVersion: ">=1.0.0 <3.0.0",
						},
					},
				},
			},
		},
	}

	h := &UpgradeCheckHandler{Plugins: lister}
	r := gin.New()
	r.POST("/api/v1/console/system/upgrade-check", h.Post)

	t.Run("evaluates target version and detects available update", func(t *testing.T) {
		body := `{"target_version":"2.0.0"}`
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/system/upgrade-check", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var rep plugin.UpgradePreflightReport
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if rep.TargetVersion != "2.0.0" {
			t.Fatalf("expected target_version 2.0.0, got %q", rep.TargetVersion)
		}
		if len(rep.Compatible) != 1 || rep.Compatible[0].PluginID != "compat-plugin" {
			t.Fatalf("unexpected compatible list: %+v", rep.Compatible)
		}
		if len(rep.WillDisable) != 1 || rep.WillDisable[0].PluginID != "breaking-plugin" {
			t.Fatalf("unexpected will_disable list: %+v", rep.WillDisable)
		}
		if len(rep.AvailableUpdates) != 1 || rep.AvailableUpdates[0].AvailableVersion != "2.0.0" {
			t.Fatalf("unexpected available_updates list: %+v", rep.AvailableUpdates)
		}
	})

	t.Run("supports contracts_override", func(t *testing.T) {
		override := contracts.CurrentCoreContracts("2.0.0")
		override.PluginHostABI = "3.0.0"
		payload, _ := json.Marshal(map[string]any{
			"target_version":     "2.0.0",
			"contracts_override": override,
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/system/upgrade-check", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var rep plugin.UpgradePreflightReport
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(rep.WillDisable) != 2 {
			t.Fatalf("expected both plugins disabled under host_abi 3.0.0, got %d", len(rep.WillDisable))
		}
	})

	t.Run("rejects invalid semver", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/system/upgrade-check", bytes.NewBufferString(`{"target_version":"not-a-semver"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})
}
