package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func conformanceRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runProviderConformance(context.Background(), args, &out)
	return out.String(), err
}

func TestConformanceBuiltinPasses(t *testing.T) {
	out, err := conformanceRun(t, "--strict")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"source.calendar.sync@1", "source.contacts.sync@1", "upsert.idempotent_request_id", "=> OK"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "FAIL") {
		t.Fatalf("unexpected failure:\n%s", out)
	}
}

func TestConformanceBuiltinJSON(t *testing.T) {
	out, err := conformanceRun(t, "--builtin", "--json", "--contract", "contacts", "--mailbox", "9")
	if err != nil {
		t.Fatal(err)
	}
	var reps []conformanceReport
	if err := json.Unmarshal([]byte(out), &reps); err != nil || len(reps) != 1 {
		t.Fatalf("%v: %s", err, out)
	}
	r := reps[0]
	if r.Contract != plugingo.ProviderContactsSync || !r.OK || r.MustFail != 0 || r.Pass < 15 || len(r.Results) < 15 {
		t.Fatalf("%+v", r)
	}
}

func TestConformanceArgumentErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown contract":   {"--contract", "source.mail@1"},
		"exclusive modes":    {"--builtin", "--package", "x.urplug"},
		"bad mailbox":        {"--mailbox", "0"},
		"host without id":    {"--host-url", "http://127.0.0.1:1"},
		"host without decl":  {"--host-url", "http://127.0.0.1:1", "--plugin-id", "agenda-app"},
		"missing package":    {"--package", filepath.Join(t.TempDir(), "nope.urplug")},
		"stray argument":     {"--builtin", "extra"},
		"unknown flag":       {"--nope"},
		"garbage package":    {"--package", writeTemp(t, "bad.urplug", []byte("not a package"))},
		"package no secrets": {"--package", writeTemp(t, "empty.urplug", tarGz(t, map[string][]byte{"manifest.json": []byte(`{"id":"x","version":"1.0.0"}`), "plugin.wasm": []byte("\x00asm")}))},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := conformanceRun(t, args...); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestConformanceHelpAndDispatch(t *testing.T) {
	if err := runProvider(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := runProvider(context.Background(), []string{"nope"}); err == nil {
		t.Fatal("unknown subcommand accepted")
	}
	if !strings.Contains(usage, "urmailctl provider conformance") {
		t.Fatal("usage does not mention the command")
	}
}

// --host-url 模式：经 plugin.ProviderClient 走 HTTP（宿主 = 进程内 httptest 服务器）。
func TestConformanceHostURLMode(t *testing.T) {
	cal := plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2})
	card := plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Secret") != "ctl-secret" || r.URL.Path != "/_internal/providers/agenda-app" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req plugingo.ProviderRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID != "agenda_sync" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h := plugingo.SourceSyncHandler(cal)
		if req.Contract == plugingo.ProviderContactsSync {
			h = card
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(plugingo.HandleSourceSync(req, h))
	}))
	t.Cleanup(srv.Close)
	old := providerConformanceHostSecret
	providerConformanceHostSecret = func() string { return "ctl-secret" }
	t.Cleanup(func() { providerConformanceHostSecret = old })

	out, err := conformanceRun(t, "--host-url", srv.URL, "--plugin-id", "agenda-app", "--provider-id", "agenda_sync", "--contract", "calendar", "--strict")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "=> OK") {
		t.Fatal(out)
	}
	// 密钥不对 → 每一项都失败，命令以非零状态结束（且错误是 conformanceFailure，不是 panic）。
	providerConformanceHostSecret = func() string { return "wrong" }
	out, err = conformanceRun(t, "--host-url", srv.URL, "--plugin-id", "agenda-app", "--provider-id", "agenda_sync", "--contract", "calendar")
	var cf *conformanceFailure
	if !errors.As(err, &cf) || cf.must == 0 {
		t.Fatalf("a rejected host must fail the run: %v\n%s", err, out)
	}
}

// --package 模式：装载 sdk/examples/source-sync-example 编译出的真实 WASM。
func TestConformancePackageMode(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a wasip1 module")
	}
	pkg := buildExamplePackage(t)
	out, err := conformanceRun(t, "--package", pkg, "--strict")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"source.calendar.sync@1", "source.contacts.sync@1", "=> OK"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// 只测一个契约，并显式指定声明 id。
	if out, err = conformanceRun(t, "--package", pkg, "--contract", "source.contacts.sync@1", "--provider-id", "people_sync", "--json"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// 声明 id 不存在 → 宿主拒绝（provider not declared），套件逐项失败。
	if _, err = conformanceRun(t, "--package", pkg, "--contract", "calendar", "--provider-id", "nope"); err == nil {
		t.Fatal("an undeclared provider id passed")
	}
}

func buildExamplePackage(t *testing.T) string {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	wasmPath := filepath.Join(t.TempDir(), "plugin.wasm")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-buildmode=c-shared", "-o", wasmPath, "./sdk/examples/source-sync-example")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build example: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(repo, "sdk", "examples", "source-sync-example", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return writeTemp(t, "example.urplug", tarGz(t, map[string][]byte{"manifest.json": manifest, "plugin.wasm": wasm, "signature": []byte("test-sig")}))
}

func tarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
