package agentd

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func buildTestZip(t *testing.T, entries []struct {
	name    string
	content string
	mode    fs.FileMode
}) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestValidateCaddyAdmin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/adapt" {
			http.NotFound(w, r)
			return
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		if bytes.Contains(buf.Bytes(), []byte("bad_directive")) {
			http.Error(w, "unrecognized directive", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"apps":{}}`))
	}))
	defer srv.Close()

	orig := caddyAdminAdaptURL
	caddyAdminAdaptURL = srv.URL + "/adapt"
	defer func() { caddyAdminAdaptURL = orig }()

	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.ValidateCaddy(json.RawMessage(`{"caddyfile":":80 {\n  respond 200\n}"}`)); err != nil {
		t.Fatalf("expected valid caddyfile, got %v", err)
	}
	if _, _, err := m.ValidateCaddy(json.RawMessage(`{"caddyfile":":80 {\n  bad_directive\n}"}`)); err == nil {
		t.Fatal("expected invalid caddyfile to be rejected")
	}
}

func TestSiteDeployZipListAndClear(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// Single top-level dir "dist/" should be stripped cleanly.
	b64 := buildTestZip(t, []struct {
		name    string
		content string
		mode    fs.FileMode
	}{
		{name: "dist/index.html", content: "<h1>hello</h1>"},
		{name: "dist/assets/app.js", content: "console.log(1)"},
	})
	payload, _ := json.Marshal(map[string]any{"site_key": "my-site", "zip_base64": b64})
	out, _, err := m.SiteDeployZip(payload)
	if err != nil {
		t.Fatalf("SiteDeployZip: %v", err)
	}
	var deployResp struct {
		FileCount int    `json:"file_count"`
		Stripped  string `json:"stripped"`
	}
	if err := json.Unmarshal([]byte(out), &deployResp); err != nil {
		t.Fatal(err)
	}
	if deployResp.FileCount != 2 || deployResp.Stripped != "dist" {
		t.Fatalf("unexpected deploy response: %+v", deployResp)
	}

	indexBytes, err := os.ReadFile(filepath.Join(m.sitesBaseDir(), "my-site", "index.html"))
	if err != nil || string(indexBytes) != "<h1>hello</h1>" {
		t.Fatalf("expected stripped index.html, got %q (%v)", string(indexBytes), err)
	}

	listOut, _, err := m.SiteListFiles(json.RawMessage(`{"site_key":"my-site"}`))
	if err != nil {
		t.Fatalf("SiteListFiles: %v", err)
	}
	if !bytes.Contains([]byte(listOut), []byte("assets/app.js")) {
		t.Fatalf("expected assets/app.js in list output: %s", listOut)
	}

	if _, _, err := m.SiteClear(json.RawMessage(`{"site_key":"my-site"}`)); err != nil {
		t.Fatalf("SiteClear: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.sitesBaseDir(), "my-site")); !os.IsNotExist(err) {
		t.Fatalf("expected site dir removed after SiteClear, got %v", err)
	}
}

func TestSiteDeployZipRejections(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// Invalid site_key
	if _, _, err := m.SiteDeployZip(json.RawMessage(`{"site_key":"../bad","zip_base64":"AA=="}`)); err == nil {
		t.Fatal("expected invalid site_key rejected")
	}

	// Zip-slip
	slipB64 := buildTestZip(t, []struct {
		name    string
		content string
		mode    fs.FileMode
	}{
		{name: "../../etc/passwd", content: "evil"},
	})
	slipPayload, _ := json.Marshal(map[string]any{"site_key": "safe-site", "zip_base64": slipB64})
	if _, _, err := m.SiteDeployZip(slipPayload); err == nil {
		t.Fatal("expected zip-slip archive rejected")
	}

	// Symlink entry
	symB64 := buildTestZip(t, []struct {
		name    string
		content string
		mode    fs.FileMode
	}{
		{name: "link", content: "/etc/passwd", mode: fs.ModeSymlink | 0o777},
	})
	symPayload, _ := json.Marshal(map[string]any{"site_key": "safe-site", "zip_base64": symB64})
	if _, _, err := m.SiteDeployZip(symPayload); err == nil {
		t.Fatal("expected symlink archive rejected")
	}
}
