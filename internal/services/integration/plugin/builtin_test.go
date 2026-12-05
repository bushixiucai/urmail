package plugin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuiltInTelegramManifestParity(t *testing.T) {
	diskPath := filepath.Join("..", "..", "..", "..", "plugins", "telegram-bot", "manifest.json")
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatalf("read %s: %v", diskPath, err)
	}
	diskManifest, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest(disk): %v", err)
	}
	builtIn, ok := BuiltInManifest("telegram-bot")
	if !ok {
		t.Fatal("BuiltInManifest(telegram-bot) returned false")
	}
	if diskManifest.ID != builtIn.ID || diskManifest.Version != builtIn.Version {
		t.Fatalf("disk (%s %s) != builtin (%s %s)", diskManifest.ID, diskManifest.Version, builtIn.ID, builtIn.Version)
	}
	if len(builtIn.PlatformConfigSchema) == 0 {
		t.Fatal("expected platform_config_schema to be present")
	}
	catalog := BuiltInMarketplaceCatalog()
	if len(catalog) == 0 || catalog[0].ID != "telegram-bot" {
		t.Fatalf("unexpected builtin catalog: %+v", catalog)
	}
}
