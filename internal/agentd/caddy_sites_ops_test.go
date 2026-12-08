package agentd

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestCertificateInventory(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "mail.example.test"},
		Issuer:       pkix.Name{CommonName: "Let's Encrypt R3"},
		DNSNames:     []string{"mail.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(60 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	panelPath := m.target(filepath.Join(m.root, "certs/panel/fullchain.pem"))
	if err := os.MkdirAll(filepath.Dir(panelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(panelPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := m.CertificateInventory(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CertificateInventory: %v", err)
	}
	var resp struct {
		Certificates []struct {
			Usage         string `json:"usage"`
			PrimaryDomain string `json:"primary_domain"`
			Status        string `json:"status"`
		} `json:"certificates"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Certificates) != 1 || resp.Certificates[0].Usage != "panel" || resp.Certificates[0].PrimaryDomain != "mail.example.test" {
		t.Fatalf("unexpected inventory: %+v", resp.Certificates)
	}
}

func TestSiteReleasesRotationAndRollback(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	deployVersion := func(ver string) {
		t.Helper()
		b64 := buildTestZip(t, []struct {
			name    string
			content string
			mode    fs.FileMode
		}{
			{name: "index.html", content: ver},
		})
		payload, _ := json.Marshal(map[string]any{"site_key": "rel-site", "zip_base64": b64})
		if _, _, err := m.SiteDeployZip(payload); err != nil {
			t.Fatalf("deploy %s: %v", ver, err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Deploy v1..v5: live=v5, history should keep latest 3 (v4, v3, v2).
	for _, v := range []string{"v1", "v2", "v3", "v4", "v5"} {
		deployVersion(v)
	}

	listOut, _, err := m.SiteReleasesList(json.RawMessage(`{"site_key":"rel-site"}`))
	if err != nil {
		t.Fatalf("SiteReleasesList: %v", err)
	}
	var listResp struct {
		Releases []struct {
			ID         string `json:"id"`
			CreatedAt  string `json:"created_at"`
			FileCount  int    `json:"file_count"`
			TotalBytes int64  `json:"total_bytes"`
		} `json:"releases"`
	}
	if err := json.Unmarshal([]byte(listOut), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Releases) != 3 {
		t.Fatalf("expected 3 retained releases, got %d (%+v)", len(listResp.Releases), listResp.Releases)
	}

	// Oldest of the 3 retained snapshots is v2 (index 2).
	targetReleaseID := listResp.Releases[2].ID
	rbPayload, _ := json.Marshal(map[string]any{"site_key": "rel-site", "release_id": targetReleaseID})
	if _, _, err := m.SiteReleasesRollback(rbPayload); err != nil {
		t.Fatalf("SiteReleasesRollback: %v", err)
	}

	liveBytes, err := os.ReadFile(filepath.Join(m.sitesBaseDir(), "rel-site", "index.html"))
	if err != nil || string(liveBytes) != "v2" {
		t.Fatalf("expected rolled back live index.html to be v2, got %q (%v)", string(liveBytes), err)
	}

	// History should still be capped at 3 after rollback archived v5.
	listOut2, _, err := m.SiteReleasesList(json.RawMessage(`{"site_key":"rel-site"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(listOut2), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Releases) != 3 {
		t.Fatalf("expected 3 releases after rollback, got %d", len(listResp.Releases))
	}

	// Rejection paths.
	if _, _, err := m.SiteReleasesRollback(json.RawMessage(`{"site_key":"rel-site","release_id":"../bad"}`)); err == nil {
		t.Fatal("expected invalid release_id rejected")
	}
	if _, _, err := m.SiteReleasesRollback(json.RawMessage(`{"site_key":"rel-site","release_id":"20260101-000000-dead"}`)); err == nil {
		t.Fatal("expected missing release_id rejected")
	}
}

func TestCaddyCapabilitiesUnavailableSocket(t *testing.T) {
	origSocket := caddyAdminSocketPath
	caddyAdminSocketPath = filepath.Join(t.TempDir(), "nonexistent.sock")
	defer func() { caddyAdminSocketPath = origSocket }()

	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := m.CaddyCapabilities(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("expected graceful response when socket unavailable, got %v", err)
	}
	var resp struct {
		Coraza              bool `json:"coraza"`
		Ratelimit           bool `json:"ratelimit"`
		CaddyAdminAvailable bool `json:"caddy_admin_available"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.CaddyAdminAvailable || resp.Coraza || resp.Ratelimit {
		t.Fatalf("expected all false when socket unavailable, got %+v", resp)
	}
}

func TestSiteFSCRUDAndOperations(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// Write text file and mkdir
	if _, _, err := m.SiteFSMkdir(json.RawMessage(`{"site_key":"fs-site","rel_path":"assets/img"}`)); err != nil {
		t.Fatalf("SiteFSMkdir: %v", err)
	}
	if _, _, err := m.SiteFSWrite(json.RawMessage(`{"site_key":"fs-site","rel_path":"index.html","content":"<h1>hi</h1>","encoding":"utf8"}`)); err != nil {
		t.Fatalf("SiteFSWrite utf8: %v", err)
	}
	imgB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	writeImg, _ := json.Marshal(map[string]any{"site_key": "fs-site", "rel_path": "assets/img/logo.png", "content": imgB64, "encoding": "base64"})
	if _, _, err := m.SiteFSWrite(writeImg); err != nil {
		t.Fatalf("SiteFSWrite base64: %v", err)
	}

	// List root: dirs first ("assets") then files ("index.html")
	listOut, _, err := m.SiteFSList(json.RawMessage(`{"site_key":"fs-site","rel_dir":""}`))
	if err != nil {
		t.Fatalf("SiteFSList: %v", err)
	}
	var listResp struct {
		Entries []struct {
			Name    string `json:"name"`
			IsDir   bool   `json:"is_dir"`
			IsText  bool   `json:"is_text"`
			IsImage bool   `json:"is_image"`
		} `json:"entries"`
		SiteFileCount int `json:"site_file_count"`
	}
	if err := json.Unmarshal([]byte(listOut), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Entries) != 2 || !listResp.Entries[0].IsDir || listResp.Entries[0].Name != "assets" || !listResp.Entries[1].IsText {
		t.Fatalf("unexpected list entries: %+v", listResp)
	}
	if listResp.SiteFileCount != 2 {
		t.Fatalf("expected site_file_count=2, got %d", listResp.SiteFileCount)
	}

	// Read text & base64
	readOut, _, err := m.SiteFSRead(json.RawMessage(`{"site_key":"fs-site","rel_path":"index.html"}`))
	if err != nil || !strings.Contains(readOut, `"encoding":"utf8"`) {
		t.Fatalf("SiteFSRead utf8: %s (%v)", readOut, err)
	}
	readBinOut, _, err := m.SiteFSRead(json.RawMessage(`{"site_key":"fs-site","rel_path":"assets/img/logo.png","as_base64":true}`))
	if err != nil || !strings.Contains(readBinOut, `"encoding":"base64"`) {
		t.Fatalf("SiteFSRead base64: %s (%v)", readBinOut, err)
	}

	// Copy & Rename & Move
	if _, _, err := m.SiteFSCopy(json.RawMessage(`{"site_key":"fs-site","sources":["index.html"],"dest_dir":"assets"}`)); err != nil {
		t.Fatalf("SiteFSCopy: %v", err)
	}
	if _, _, err := m.SiteFSRename(json.RawMessage(`{"site_key":"fs-site","from_path":"assets/index.html","to_path":"assets/home.html"}`)); err != nil {
		t.Fatalf("SiteFSRename: %v", err)
	}
	if _, _, err := m.SiteFSMove(json.RawMessage(`{"site_key":"fs-site","sources":["assets/home.html"],"dest_dir":"assets/img"}`)); err != nil {
		t.Fatalf("SiteFSMove: %v", err)
	}

	// Compress (both return_base64 and output_path) & Extract
	compB64Out, _, err := m.SiteFSCompress(json.RawMessage(`{"site_key":"fs-site","paths":["index.html"],"return_base64":true}`))
	if err != nil || !strings.Contains(compB64Out, `"zip_base64"`) {
		t.Fatalf("SiteFSCompress base64: %s (%v)", compB64Out, err)
	}
	if _, _, err := m.SiteFSCompress(json.RawMessage(`{"site_key":"fs-site","paths":["assets"],"output_path":"bundle.zip"}`)); err != nil {
		t.Fatalf("SiteFSCompress file: %v", err)
	}
	if _, _, err := m.SiteFSExtract(json.RawMessage(`{"site_key":"fs-site","archive_path":"bundle.zip","dest_dir":"extracted"}`)); err != nil {
		t.Fatalf("SiteFSExtract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.sitesBaseDir(), "fs-site", "extracted", "assets", "img", "home.html")); err != nil {
		t.Fatalf("expected extracted file: %v", err)
	}

	// Delete
	if _, _, err := m.SiteFSDelete(json.RawMessage(`{"site_key":"fs-site","paths":["bundle.zip","extracted"]}`)); err != nil {
		t.Fatalf("SiteFSDelete: %v", err)
	}
}

func TestSiteFSRejections(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	siteRoot, err := m.siteDir("sec-site")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(siteRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("topsecret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(siteRoot, "evil_link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outsideFile), filepath.Join(siteRoot, "sub", "dir_link")); err != nil {
		t.Fatal(err)
	}

	// Symlink escape rejections
	if _, _, err := m.SiteFSRead(json.RawMessage(`{"site_key":"sec-site","rel_path":"evil_link"}`)); err == nil {
		t.Fatal("expected symlink read rejected")
	}
	if _, _, err := m.SiteFSWrite(json.RawMessage(`{"site_key":"sec-site","rel_path":"sub/dir_link/pwn.txt","content":"x"}`)); err == nil {
		t.Fatal("expected write through symlink dir rejected")
	}

	// Traversal & unsafe path rejections
	for _, badPath := range []string{"../etc/passwd", "sub/../../etc/passwd", "/etc/passwd", `sub\file`, "bad\x00name"} {
		payload, _ := json.Marshal(map[string]any{"site_key": "sec-site", "rel_path": badPath})
		if _, _, err := m.SiteFSRead(payload); err == nil {
			t.Fatalf("expected path %q rejected", badPath)
		}
	}

	// Root deletion rejection
	for _, delPayload := range []string{
		`{"site_key":"sec-site","paths":[]}`,
		`{"site_key":"sec-site","paths":["."]}`,
		`{"site_key":"sec-site","paths":[""]}`,
	} {
		if _, _, err := m.SiteFSDelete(json.RawMessage(delPayload)); err == nil {
			t.Fatalf("expected delete payload %s rejected", delPayload)
		}
	}

	// Copy/move dir into itself/descendant
	if _, _, err := m.SiteFSCopy(json.RawMessage(`{"site_key":"sec-site","sources":["sub"],"dest_dir":"sub"}`)); err == nil {
		t.Fatal("expected copy dir into itself rejected")
	}
	if _, _, err := m.SiteFSMove(json.RawMessage(`{"site_key":"sec-site","sources":["sub"],"dest_dir":"sub/nested"}`)); err == nil {
		t.Fatal("expected move dir into descendant rejected")
	}

	// Zip-slip extract rejection
	slipZip := buildTestZip(t, []struct {
		name    string
		content string
		mode    fs.FileMode
	}{
		{name: "../../escape.txt", content: "evil"},
	})
	rawZip, _ := base64.StdEncoding.DecodeString(slipZip)
	if err := os.WriteFile(filepath.Join(siteRoot, "slip.zip"), rawZip, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SiteFSExtract(json.RawMessage(`{"site_key":"sec-site","archive_path":"slip.zip","dest_dir":"."}`)); err == nil {
		t.Fatal("expected zip-slip extract rejected")
	}
}

func TestSiteLogsQuery(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// Missing log file should return log_file_present: false without error.
	emptyOut, _, err := m.SiteLogsQuery(json.RawMessage(`{"site_key":"blog","log_type":"access"}`))
	if err != nil {
		t.Fatalf("SiteLogsQuery missing: %v", err)
	}
	if !strings.Contains(emptyOut, `"log_file_present":false`) {
		t.Fatalf("expected log_file_present:false, got %s", emptyOut)
	}

	logsDir := m.target(caddyLogsDir)
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logLines := strings.Join([]string{
		`{"ts":1733460001.0,"status":200,"size":512,"duration":0.01,"request":{"client_ip":"1.2.3.4","method":"GET","uri":"/","host":"blog.test"}}`,
		`{"ts":1733460002.0,"status":404,"size":128,"duration":0.02,"request":{"client_ip":"1.2.3.4","method":"GET","uri":"/missing","host":"blog.test"}}`,
		`{"ts":1733460003.0,"status":502,"size":64,"duration":0.03,"request":{"client_ip":"5.6.7.8","method":"POST","uri":"/api/login","host":"blog.test"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logsDir, "site-blog.log"), []byte(logLines), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := m.SiteLogsQuery(json.RawMessage(`{"site_key":"blog","log_type":"access","status_class":"5xx","q":"login","limit":10}`))
	if err != nil {
		t.Fatalf("SiteLogsQuery: %v", err)
	}
	var resp struct {
		LogFilePresent bool `json:"log_file_present"`
		Entries        []struct {
			Status int    `json:"status"`
			Path   string `json:"path"`
		} `json:"entries"`
		Summary struct {
			TotalRequests int `json:"total_requests"`
			Status2xx     int `json:"status_2xx"`
			Status4xx     int `json:"status_4xx"`
			Status5xx     int `json:"status_5xx"`
			TotalBytes    int `json:"total_bytes"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.LogFilePresent || len(resp.Entries) != 1 || resp.Entries[0].Status != 502 {
		t.Fatalf("unexpected log entries: %+v", resp)
	}
	if resp.Summary.TotalRequests != 3 || resp.Summary.Status2xx != 1 || resp.Summary.Status4xx != 1 || resp.Summary.Status5xx != 1 || resp.Summary.TotalBytes != 704 {
		t.Fatalf("unexpected log summary: %+v", resp.Summary)
	}
}

func TestParseProcNetTCPAndSystemListeningPorts(t *testing.T) {
	tcpSample := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0BB9 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 101 1 0 0 0 10 -1
   1: 00000000:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 102 1 0 0 0 10 -1
   2: 0100007F:1F91 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 103 1 0 0 0 10 -1
   3: 0100007F:1388 0100007F:9999 01 00000000:00000000 00:00000000 00000000 1000 0 104 1 0 0 0 10 -1
`
	tcp6Sample := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:0BB9 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 201 1 0 0 0 10 -1
   1: 00000000000000000000000000000000:1389 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 202 1 0 0 0 10 -1
`
	ports := parseProcNetTCP([]byte(tcpSample), []byte(tcp6Sample))
	if len(ports) != 2 {
		t.Fatalf("expected 2 deduplicated non-blocked listening ports (3001, 5001), got %+v", ports)
	}
	if ports[0].Port != 3001 || ports[0].Address != "127.0.0.1" || ports[0].SuggestedURL != "http://127.0.0.1:3001" {
		t.Fatalf("unexpected first port: %+v", ports[0])
	}
	if ports[1].Port != 5001 || ports[1].Address != "::" {
		t.Fatalf("unexpected second port: %+v", ports[1])
	}

	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SystemListeningPorts(json.RawMessage(`{}`)); err != nil {
		t.Fatalf("SystemListeningPorts: %v", err)
	}
}

func TestProductionRegistryHasWave2SiteOps(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewProductionRegistry(m)
	for _, op := range []string{
		OpSiteReleasesList, OpSiteReleasesRollback, OpCaddyCapabilities,
		OpSiteLogsQuery, OpSystemListeningPorts,
		OpSiteFSList, OpSiteFSRead, OpSiteFSWrite, OpSiteFSMkdir, OpSiteFSRename,
		OpSiteFSDelete, OpSiteFSCopy, OpSiteFSMove, OpSiteFSCompress, OpSiteFSExtract,
	} {
		if !reg.Has(op) {
			t.Fatalf("expected op %q registered in NewProductionRegistry", op)
		}
	}
}

func TestSiteDeployZipPathSecurity(t *testing.T) {
	m, err := NewTestApplyManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	baseDir := m.sitesBaseDir()
	stagingRoot := filepath.Join(baseDir, ".uploads")
	if err := os.MkdirAll(stagingRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	b64 := buildTestZip(t, []struct {
		name    string
		content string
		mode    fs.FileMode
	}{
		{name: "index.html", content: "<h1>staged</h1>"},
	})
	zipBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Valid staged zip_path succeeds.
	validZip := filepath.Join(stagingRoot, "good.zip")
	if err := os.WriteFile(validZip, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"site_key": "zip-path-site", "zip_path": validZip})
	if _, _, err := m.SiteDeployZip(payload); err != nil {
		t.Fatalf("valid staged zip_path failed: %v", err)
	}

	// 2. os.TempDir() zip_path is rejected.
	tmpZip := filepath.Join(os.TempDir(), "urmail-test-outside.zip")
	if err := os.WriteFile(tmpZip, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpZip)
	tmpPayload, _ := json.Marshal(map[string]any{"site_key": "zip-path-site", "zip_path": tmpZip})
	if _, _, err := m.SiteDeployZip(tmpPayload); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for os.TempDir() zip_path, got %v", err)
	}

	// 3. Symlink file inside stagingRoot is rejected.
	symZip := filepath.Join(stagingRoot, "sym.zip")
	if err := os.Symlink(validZip, symZip); err != nil {
		t.Fatal(err)
	}
	symPayload, _ := json.Marshal(map[string]any{"site_key": "zip-path-site", "zip_path": symZip})
	if _, _, err := m.SiteDeployZip(symPayload); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for symlink zip_path, got %v", err)
	}

	// 4. Symlink intermediate directory inside stagingRoot is rejected.
	realSub := filepath.Join(baseDir, "outside-sub")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSub, "nested.zip"), zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(stagingRoot, "symdir")
	if err := os.Symlink(realSub, symDir); err != nil {
		t.Fatal(err)
	}
	symDirPayload, _ := json.Marshal(map[string]any{"site_key": "zip-path-site", "zip_path": filepath.Join(symDir, "nested.zip")})
	if _, _, err := m.SiteDeployZip(symDirPayload); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for symlink dir in zip_path, got %v", err)
	}

	// 5. Non-regular file (directory) is rejected.
	dirZip := filepath.Join(stagingRoot, "dir.zip")
	if err := os.MkdirAll(dirZip, 0o755); err != nil {
		t.Fatal(err)
	}
	dirPayload, _ := json.Marshal(map[string]any{"site_key": "zip-path-site", "zip_path": dirZip})
	if _, _, err := m.SiteDeployZip(dirPayload); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for directory zip_path, got %v", err)
	}

	// 6. Oversized file is rejected by LimitReader/size check.
	bigZip := filepath.Join(stagingRoot, "big.zip")
	if err := os.WriteFile(bigZip, make([]byte, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readStagedZipFile(stagingRoot, bigZip, 64); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for oversized staged zip, got %v", err)
	}
}
