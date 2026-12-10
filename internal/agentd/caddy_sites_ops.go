package agentd

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/caddysite"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/store"
)

const (
	// OpCaddyValidate validates a candidate Caddyfile via Caddy's Admin API /adapt.
	OpCaddyValidate = "caddy.validate"
	// OpSiteDeployZip atomically deploys a zip archive into a static site directory.
	OpSiteDeployZip = "site.deploy_zip"
	// OpSiteListFiles lists files inside a static site directory.
	OpSiteListFiles = "site.list_files"
	// OpSiteClear removes all files inside a static site directory.
	OpSiteClear = "site.clear"
	// OpSiteReleasesList lists historical deployment snapshots for a site.
	OpSiteReleasesList = "site.releases.list"
	// OpSiteReleasesRollback atomically rolls back a site to a previous snapshot.
	OpSiteReleasesRollback = "site.releases.rollback"
	// OpCaddyCapabilities probes Caddy Admin API for optional modules (coraza, rate_limit).
	OpCaddyCapabilities = "caddy.capabilities"
	// OpSiteLogsQuery queries per-site Caddy access or WAF logs.
	OpSiteLogsQuery = "site.logs.query"
	// OpSystemListeningPorts lists local TCP listening ports for reverse_proxy discovery.
	OpSystemListeningPorts = "system.listening_ports"
	// OpSiteFSList lists directory entries inside a site's sandboxed directory.
	OpSiteFSList = "site.fs.list"
	// OpSiteFSRead reads a file inside a site's sandboxed directory.
	OpSiteFSRead = "site.fs.read"
	// OpSiteFSWrite writes a file inside a site's sandboxed directory.
	OpSiteFSWrite = "site.fs.write"
	// OpSiteFSMkdir creates a directory inside a site's sandboxed directory.
	OpSiteFSMkdir = "site.fs.mkdir"
	// OpSiteFSRename renames a file or directory inside a site's sandboxed directory.
	OpSiteFSRename = "site.fs.rename"
	// OpSiteFSDelete deletes files or directories inside a site's sandboxed directory.
	OpSiteFSDelete = "site.fs.delete"
	// OpSiteFSCopy copies files or directories inside a site's sandboxed directory.
	OpSiteFSCopy = "site.fs.copy"
	// OpSiteFSMove moves files or directories inside a site's sandboxed directory.
	OpSiteFSMove = "site.fs.move"
	// OpSiteFSCompress creates a zip archive from paths inside a site's sandboxed directory.
	OpSiteFSCompress = "site.fs.compress"
	// OpSiteFSExtract extracts a zip archive inside a site's sandboxed directory.
	OpSiteFSExtract = "site.fs.extract"
	// OpCertificateManage manages custom/web/wildcard TLS certificates.
	OpCertificateManage = "cert.manage"
	// OpCertificateInventory lists on-disk panel and mail domain TLS certificates.
	OpCertificateInventory = "cert.inventory"

	maxSiteZipBytes          = 100 * 1024 * 1024 // 100 MiB
	maxSiteUncompressedBytes = 300 * 1024 * 1024 // 300 MiB
	maxSiteFileCount         = 10000
	maxSiteReleaseHistory    = 3
	defaultCaddyAdaptURL     = "http://localhost/adapt"
)

var (
	caddyAdminAdaptURL = defaultCaddyAdaptURL
	releaseIDPattern   = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[a-f0-9]{4,16}$`)
)

func (m *ApplyManager) sitesBaseDir() string {
	return m.target(caddysite.SitesRoot)
}

func (m *ApplyManager) siteDir(siteKey string) (string, error) {
	if err := caddysite.ValidateSiteKey(siteKey); err != nil {
		return "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	base := m.sitesBaseDir()
	joined := filepath.Clean(filepath.Join(base, siteKey))
	if joined == base || !strings.HasPrefix(joined, base+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: invalid site path", ErrRejected)
	}
	return joined, nil
}

// validateCaddyAdmin checks a candidate Caddyfile against Caddy's /adapt endpoint
// without mutating the running configuration.
func validateCaddyAdmin(caddyfile []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, caddyAdminAdaptURL, bytes.NewReader(caddyfile)) // #nosec G107 -- fixed loopback/unix-socket Caddy admin endpoint.
	if err != nil {
		return fmt.Errorf("build caddy adapt request: %w", err)
	}
	req.Header.Set("Content-Type", "text/caddyfile")
	client := &http.Client{Timeout: 10 * time.Second}
	if caddyAdminAdaptURL == defaultCaddyAdaptURL {
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		client.Transport = &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(dialCtx, "unix", caddyAdminSocketPath)
			},
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("caddy adapt request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("caddy configuration invalid (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// ValidateCaddy validates a candidate Caddyfile via Caddy Admin API /adapt.
func (m *ApplyManager) ValidateCaddy(raw json.RawMessage) (string, string, error) {
	var p struct {
		Caddyfile string `json:"caddyfile"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if strings.TrimSpace(p.Caddyfile) == "" {
		return "", "", fmt.Errorf("%w: caddyfile is required", ErrRejected)
	}
	if caddyAdminAdaptURL == defaultCaddyAdaptURL {
		if _, err := os.Stat(caddyAdminSocketPath); err != nil {
			out, _ := json.Marshal(map[string]any{"valid": true, "skipped": true, "reason": "caddy admin socket unavailable"})
			return string(out), "", nil
		}
	}
	if err := validateCaddyAdmin([]byte(p.Caddyfile)); err != nil {
		return "", "", err
	}
	out, _ := json.Marshal(map[string]any{"valid": true, "skipped": false})
	return string(out), "", nil
}

// SiteDeployZip safely extracts an uploaded ZIP archive into a staging dir
// and atomically swaps it into /srv/urmail/sites/<site_key>.
func (m *ApplyManager) SiteDeployZip(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey   string `json:"site_key"`
		ZipPath   string `json:"zip_path"`
		ZipBase64 string `json:"zip_base64"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	targetDir, err := m.siteDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	baseDir := m.sitesBaseDir()
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create sites base dir: %w", err)
	}

	var zipBytes []byte
	switch {
	case strings.TrimSpace(p.ZipBase64) != "":
		zipBytes, err = base64.StdEncoding.DecodeString(strings.TrimSpace(p.ZipBase64))
		if err != nil {
			return "", "", fmt.Errorf("%w: invalid zip base64: %w", ErrRejected, err)
		}
	case strings.TrimSpace(p.ZipPath) != "":
		stagingRoot := filepath.Join(baseDir, ".uploads")
		zipBytes, err = readStagedZipFile(stagingRoot, strings.TrimSpace(p.ZipPath), maxSiteZipBytes)
		if err != nil {
			return "", "", err
		}
	default:
		return "", "", fmt.Errorf("%w: zip_path or zip_base64 is required", ErrRejected)
	}

	if len(zipBytes) > maxSiteZipBytes {
		return "", "", fmt.Errorf("%w: zip archive exceeds %d bytes", ErrRejected, maxSiteZipBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return "", "", fmt.Errorf("%w: invalid zip archive: %w", ErrRejected, err)
	}
	if len(zr.File) > maxSiteFileCount {
		return "", "", fmt.Errorf("%w: zip contains too many entries (%d > %d)", ErrRejected, len(zr.File), maxSiteFileCount)
	}

	stripPrefix, err := detectSingleTopDir(zr.File)
	if err != nil {
		return "", "", err
	}

	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	stagingDir := filepath.Join(baseDir, ".staging-"+p.SiteKey+"-"+hex.EncodeToString(nonce[:]))
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", "", err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	var totalBytes int64
	var fileCount int
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: symlinks are forbidden in site archives (%s)", ErrRejected, f.Name)
		}
		rel, skip, pathErr := sanitizeZipEntryPath(f.Name, stripPrefix)
		if pathErr != nil {
			return "", "", pathErr
		}
		if skip {
			continue
		}
		dest := filepath.Join(stagingDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(dest, stagingDir+string(filepath.Separator)) {
			return "", "", fmt.Errorf("%w: zip-slip path detected: %s", ErrRejected, f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil { // #nosec G703 -- dest verified under stagingDir.
				return "", "", err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil { // #nosec G703 -- dest verified under stagingDir.
			return "", "", err
		}
		fileCount++
		if fileCount > maxSiteFileCount {
			return "", "", fmt.Errorf("%w: extracted file count exceeds %d", ErrRejected, maxSiteFileCount)
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return "", "", openErr
		}
		outFile, createErr := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) // #nosec G304,G703 -- dest verified under stagingDir.
		if createErr != nil {
			_ = rc.Close()
			return "", "", createErr
		}
		remaining := maxSiteUncompressedBytes - totalBytes
		n, copyErr := io.Copy(outFile, io.LimitReader(rc, remaining+1))
		_ = outFile.Close()
		_ = rc.Close()
		if copyErr != nil {
			return "", "", copyErr
		}
		totalBytes += n
		if totalBytes > maxSiteUncompressedBytes {
			return "", "", fmt.Errorf("%w: uncompressed site exceeds %d bytes", ErrRejected, maxSiteUncompressedBytes)
		}
	}

	backupDir := filepath.Join(baseDir, ".old-"+p.SiteKey+"-"+hex.EncodeToString(nonce[:]))
	hadOld := false
	if _, statErr := os.Stat(targetDir); statErr == nil {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return "", "", fmt.Errorf("swap out previous site dir: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(stagingDir, targetDir); err != nil {
		if hadOld {
			_ = os.Rename(backupDir, targetDir)
		}
		return "", "", fmt.Errorf("activate deployed site dir: %w", err)
	}
	cleanupStaging = false
	var previousReleaseID string
	if hadOld {
		previousReleaseID, _ = archiveSiteBackup(baseDir, p.SiteKey, backupDir)
	}

	respPayload := map[string]any{
		"site_key":    p.SiteKey,
		"file_count":  fileCount,
		"total_bytes": totalBytes,
		"stripped":    stripPrefix,
	}
	if previousReleaseID != "" {
		respPayload["previous_release_id"] = previousReleaseID
	}
	out, _ := json.Marshal(respPayload)
	return string(out), "", nil
}

func (m *ApplyManager) siteHistoryDir(siteKey string) (string, error) {
	if err := caddysite.ValidateSiteKey(siteKey); err != nil {
		return "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	base := m.sitesBaseDir()
	return filepath.Join(base, ".history", siteKey), nil
}

func archiveSiteBackup(baseDir, siteKey, backupDir string) (string, error) {
	historySiteDir := filepath.Join(baseDir, ".history", siteKey)
	if err := os.MkdirAll(historySiteDir, 0o755); err != nil {
		_ = os.RemoveAll(backupDir)
		return "", err
	}
	var suffix [2]byte
	_, _ = rand.Read(suffix[:])
	snapshotID := time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(suffix[:])
	snapshotDir := filepath.Join(historySiteDir, snapshotID)
	if err := os.Rename(backupDir, snapshotDir); err != nil {
		_ = os.RemoveAll(backupDir)
		return "", err
	}
	pruneSiteHistory(historySiteDir, maxSiteReleaseHistory)
	return snapshotID, nil
}

func pruneSiteHistory(historySiteDir string, keep int) {
	entries, err := os.ReadDir(historySiteDir)
	if err != nil {
		return
	}
	type snapItem struct {
		name    string
		modTime time.Time
	}
	var snaps []snapItem
	for _, entry := range entries {
		if !entry.IsDir() || !releaseIDPattern.MatchString(entry.Name()) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		snaps = append(snaps, snapItem{name: entry.Name(), modTime: info.ModTime()})
	}
	if len(snaps) <= keep {
		return
	}
	sort.Slice(snaps, func(i, j int) bool {
		if !snaps[i].modTime.Equal(snaps[j].modTime) {
			return snaps[i].modTime.After(snaps[j].modTime)
		}
		return snaps[i].name > snaps[j].name
	})
	for _, old := range snaps[keep:] {
		_ = os.RemoveAll(filepath.Join(historySiteDir, old.name))
	}
}

// SiteReleasesList lists historical deployment snapshots for a site, sorted newest-first.
func (m *ApplyManager) SiteReleasesList(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string `json:"site_key"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	historyDir, err := m.siteHistoryDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	type releaseItem struct {
		ID         string `json:"id"`
		CreatedAt  string `json:"created_at"`
		FileCount  int    `json:"file_count"`
		TotalBytes int64  `json:"total_bytes"`
		sortTime   time.Time
	}
	releases := make([]releaseItem, 0)
	entries, err := os.ReadDir(historyDir)
	if err != nil {
		if os.IsNotExist(err) {
			out, _ := json.Marshal(map[string]any{"releases": releases})
			return string(out), "", nil
		}
		return "", "", err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !releaseIDPattern.MatchString(entry.Name()) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		snapPath := filepath.Join(historyDir, entry.Name())
		fileCount, totalBytes, walkErr := dirStats(snapPath)
		if walkErr != nil {
			continue
		}
		createdAt := info.ModTime().UTC()
		if parsed, parseErr := time.Parse("20060102-150405", entry.Name()[:15]); parseErr == nil {
			createdAt = parsed.UTC()
		}
		releases = append(releases, releaseItem{
			ID:         entry.Name(),
			CreatedAt:  createdAt.Format(time.RFC3339),
			FileCount:  fileCount,
			TotalBytes: totalBytes,
			sortTime:   info.ModTime(),
		})
	}
	sort.Slice(releases, func(i, j int) bool {
		if !releases[i].sortTime.Equal(releases[j].sortTime) {
			return releases[i].sortTime.After(releases[j].sortTime)
		}
		return releases[i].ID > releases[j].ID
	})
	out, _ := json.Marshal(map[string]any{"releases": releases})
	return string(out), "", nil
}

// SiteReleasesRollback atomically swaps a historical snapshot into the live site directory
// while archiving the current live directory into .history/<site_key>/.
func (m *ApplyManager) SiteReleasesRollback(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey   string `json:"site_key"`
		ReleaseID string `json:"release_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	targetDir, err := m.siteDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	if !releaseIDPattern.MatchString(p.ReleaseID) {
		return "", "", fmt.Errorf("%w: invalid release_id", ErrRejected)
	}
	historyDir, err := m.siteHistoryDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	snapshotDir := filepath.Join(historyDir, p.ReleaseID)
	snapInfo, err := os.Lstat(snapshotDir)
	if err != nil || !snapInfo.IsDir() || snapInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: release %q not found", ErrRejected, p.ReleaseID)
	}

	baseDir := m.sitesBaseDir()
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	backupDir := filepath.Join(baseDir, ".old-"+p.SiteKey+"-"+hex.EncodeToString(nonce[:]))
	hadOld := false
	if _, statErr := os.Stat(targetDir); statErr == nil {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return "", "", fmt.Errorf("swap out current site dir: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(snapshotDir, targetDir); err != nil {
		if hadOld {
			_ = os.Rename(backupDir, targetDir)
		}
		return "", "", fmt.Errorf("activate release snapshot: %w", err)
	}
	var previousReleaseID string
	if hadOld {
		previousReleaseID, _ = archiveSiteBackup(baseDir, p.SiteKey, backupDir)
	}
	respPayload := map[string]any{
		"site_key":    p.SiteKey,
		"release_id":  p.ReleaseID,
		"rolled_back": true,
	}
	if previousReleaseID != "" {
		respPayload["previous_release_id"] = previousReleaseID
	}
	out, _ := json.Marshal(respPayload)
	return string(out), "", nil
}

// CaddyCapabilities probes Caddy Admin API /adapt to detect optional modules
// (coraza_waf and rate_limit) without mutating running configuration.
func (m *ApplyManager) CaddyCapabilities(_ json.RawMessage) (string, string, error) {
	if caddyAdminAdaptURL == defaultCaddyAdaptURL {
		if _, err := os.Stat(caddyAdminSocketPath); err != nil {
			out, _ := json.Marshal(map[string]any{
				"coraza":                false,
				"ratelimit":             false,
				"caddy_admin_available": false,
			})
			return string(out), "", nil
		}
	}
	if err := validateCaddyAdmin([]byte(":80 {\n\trespond 200\n}\n")); err != nil {
		out, _ := json.Marshal(map[string]any{
			"coraza":                false,
			"ratelimit":             false,
			"caddy_admin_available": false,
		})
		return string(out), "", nil
	}
	corazaOK := validateCaddyAdmin([]byte("{\n\torder coraza_waf first\n}\n:80 {\n\tcoraza_waf {\n\t\tdirectives `SecRuleEngine DetectionOnly`\n\t}\n}\n")) == nil
	rateLimitOK := validateCaddyAdmin([]byte(":80 {\n\trate_limit {\n\t\tzone static_zone {\n\t\t\tkey {remote_host}\n\t\t\tevents 100\n\t\t\twindow 1m\n\t\t}\n\t}\n}\n")) == nil
	out, _ := json.Marshal(map[string]any{
		"coraza":                corazaOK,
		"ratelimit":             rateLimitOK,
		"caddy_admin_available": true,
	})
	return string(out), "", nil
}

func dirStats(dir string) (int, int64, error) {
	var count int
	var total int64
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return 0, 0, nil
	}
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink not allowed in site directory", ErrRejected)
		}
		if d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		count++
		total += info.Size()
		return nil
	})
	return count, total, err
}

func sanitizeZipEntryPath(raw string, stripPrefix string) (string, bool, error) {
	if strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "/") {
		return "", false, fmt.Errorf("%w: unsafe archive path %q", ErrRejected, raw)
	}
	cleaned := filepath.ToSlash(filepath.Clean(raw))
	if cleaned == "." || cleaned == "" {
		return "", true, nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false, fmt.Errorf("%w: zip-slip archive path %q", ErrRejected, raw)
	}
	if stripPrefix != "" {
		if cleaned == stripPrefix {
			return "", true, nil
		}
		cleaned = strings.TrimPrefix(cleaned, stripPrefix+"/")
	}
	if cleaned == "" || cleaned == "." {
		return "", true, nil
	}
	if strings.HasPrefix(cleaned, "__MACOSX/") || cleaned == "__MACOSX" {
		return "", true, nil
	}
	return cleaned, false, nil
}

func detectSingleTopDir(files []*zip.File) (string, error) {
	topLevels := make(map[string]struct{})
	hasRootFile := false
	for _, f := range files {
		if f.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: symlinks are forbidden in site archives (%s)", ErrRejected, f.Name)
		}
		cleaned, skip, err := sanitizeZipEntryPath(f.Name, "")
		if err != nil {
			return "", err
		}
		if skip {
			continue
		}
		parts := strings.SplitN(cleaned, "/", 2)
		if len(parts) == 1 && !f.FileInfo().IsDir() {
			hasRootFile = true
			break
		}
		topLevels[parts[0]] = struct{}{}
		if len(topLevels) > 1 {
			break
		}
	}
	if !hasRootFile && len(topLevels) == 1 {
		for k := range topLevels {
			return k, nil
		}
	}
	return "", nil
}

// SiteListFiles lists files in /srv/urmail/sites/<site_key>.
func (m *ApplyManager) SiteListFiles(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string `json:"site_key"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	dir, err := m.siteDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	type fileEntry struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	files := make([]fileEntry, 0)
	var totalBytes int64
	var totalCount int
	if _, statErr := os.Stat(dir); statErr == nil {
		err = filepath.WalkDir(dir, func(curr string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			rel, relErr := filepath.Rel(dir, curr)
			if relErr != nil {
				return relErr
			}
			totalCount++
			totalBytes += info.Size()
			if len(files) < 500 {
				files = append(files, fileEntry{Path: filepath.ToSlash(rel), Size: info.Size()})
			}
			return nil
		})
		if err != nil {
			return "", "", err
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	out, _ := json.Marshal(map[string]any{
		"site_key":    p.SiteKey,
		"file_count":  totalCount,
		"total_bytes": totalBytes,
		"files":       files,
	})
	return string(out), "", nil
}

// SiteClear removes all files in /srv/urmail/sites/<site_key>.
func (m *ApplyManager) SiteClear(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string `json:"site_key"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	dir, err := m.siteDir(p.SiteKey)
	if err != nil {
		return "", "", err
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", "", err
	}
	return `{"cleared":true}`, "", nil
}

// ManageCertificate handles upload/issue/renew/delete for tls_certificates rows.
func (m *ApplyManager) ManageCertificate(raw json.RawMessage) (string, string, error) {
	var p struct {
		Action        string `json:"action"` // upload | issue | renew | delete
		CertificateID int64  `json:"certificate_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if p.CertificateID <= 0 {
		return "", "", fmt.Errorf("%w: certificate_id required", ErrRejected)
	}
	if m.pool == nil {
		return "", "", fmt.Errorf("agent database unavailable")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	q := store.NewCompat(m.pool.Pool)

	customDir := filepath.Join(m.root, "certs", "custom")
	certPath := filepath.Join(customDir, fmt.Sprintf("cert-%d.pem", p.CertificateID))
	keyPath := filepath.Join(customDir, fmt.Sprintf("cert-%d.key", p.CertificateID))

	if p.Action == "delete" {
		_ = os.Remove(m.target(certPath))
		_ = os.Remove(m.target(keyPath))
		return `{"deleted":true}`, "", nil
	}

	row, err := q.PlatformGetTLSCertificate(ctx, p.CertificateID)
	if err != nil {
		return "", "", fmt.Errorf("load certificate %d: %w", p.CertificateID, err)
	}
	box, err := m.loadMasterBox()
	if err != nil {
		return "", "", fmt.Errorf("load master key: %w", err)
	}

	switch p.Action {
	case "upload":
		if strings.TrimSpace(row.CertPem) == "" || !row.KeyPemEnc.Valid {
			return "", "", fmt.Errorf("%w: uploaded certificate missing PEM material", ErrRejected)
		}
		keyPEM, decErr := box.DecryptString(row.KeyPemEnc.String)
		if decErr != nil {
			return "", "", fmt.Errorf("decrypt uploaded private key: %w", decErr)
		}
		if _, pairErr := tls.X509KeyPair([]byte(row.CertPem), []byte(keyPEM)); pairErr != nil {
			return "", "", fmt.Errorf("%w: invalid certificate/key pair: %w", ErrRejected, pairErr)
		}
		if err := m.writeCustomCertFiles(certPath, keyPath, []byte(row.CertPem), []byte(keyPEM)); err != nil {
			return "", "", err
		}
		if err := m.reloadAfterCustomCertChange(); err != nil {
			return "", "", err
		}
		return fmt.Sprintf(`{"cert_path":%q,"key_path":%q}`, certPath, keyPath), "", nil

	case "issue", "renew":
		privKey, genErr := rsa.GenerateKey(rand.Reader, 2048)
		if genErr != nil {
			return "", "", genErr
		}
		keyDER := x509.MarshalPKCS8PrivateKey
		privBytes, mErr := keyDER(privKey)
		if mErr != nil {
			return "", "", mErr
		}
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privBytes})
		sans := row.Sans
		if len(sans) == 0 {
			sans = []string{row.PrimaryDomain}
		}
		csrDER, csrErr := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
			Subject:  pkix.Name{CommonName: row.PrimaryDomain},
			DNSNames: sans,
		}, privKey)
		if csrErr != nil {
			return "", "", csrErr
		}

		var issuedPEM []byte
		if m.issueACMECert != nil {
			issuedPEM, err = m.issueACMECert(ctx, row.PrimaryDomain, csrDER)
		} else {
			issuedPEM, err = m.issueACMEOrder(ctx, sans, csrDER, row.Source, row.PlatformCredentialID)
		}
		if err != nil {
			_ = q.PlatformUpdateTLSCertificateStatus(ctx, store.PlatformUpdateTLSCertificateParams{
				ID:        row.ID,
				Issuer:    row.Issuer,
				NotBefore: row.NotBefore,
				NotAfter:  row.NotAfter,
				Status:    "error",
				LastError: err.Error(),
			})
			return "", "", err
		}
		if err := m.writeCustomCertFiles(certPath, keyPath, issuedPEM, keyPEM); err != nil {
			return "", "", err
		}
		leaf, parseErr := parseLeafCertificate(issuedPEM)
		if parseErr != nil {
			return "", "", parseErr
		}
		now := time.Now().UTC()
		_ = q.PlatformUpdateTLSCertificateStatus(ctx, store.PlatformUpdateTLSCertificateParams{
			ID:            row.ID,
			Issuer:        leaf.Issuer.CommonName,
			NotBefore:     leaf.NotBefore.UTC().UnixMicro(),
			NotAfter:      leaf.NotAfter.UTC().UnixMicro(),
			Status:        "active",
			LastError:     "",
			LastRenewedAt: now.UnixMicro(),
			Column8:       string(issuedPEM),
			Column9:       certPath,
			Column10:      keyPath,
		})
		if err := m.reloadAfterCustomCertChange(); err != nil {
			return "", "", err
		}
		return fmt.Sprintf(`{"cert_path":%q,"key_path":%q}`, certPath, keyPath), "", nil

	default:
		return "", "", fmt.Errorf("%w: unsupported cert action %q", ErrRejected, p.Action)
	}
}

func (m *ApplyManager) loadMasterBox() (*secrets.Box, error) {
	masterPath := "/etc/urmail/master.key"
	if m.cfg != nil && strings.TrimSpace(m.cfg.MasterKeyPath) != "" {
		masterPath = m.cfg.MasterKeyPath
	}
	return secrets.Load(masterPath)
}

func (m *ApplyManager) writeCustomCertFiles(certPath, keyPath string, certPEM, keyPEM []byte) error {
	roots := m.certificateRoots()
	if m.targetRoot != "" {
		roots = []string{m.targetRoot}
	}
	targetCert := m.target(certPath)
	targetKey := m.target(keyPath)
	if err := os.MkdirAll(filepath.Dir(targetCert), 0o755); err != nil {
		return err
	}
	if _, err := writeFileAtomic(targetCert, certPEM, 0o644, roots); err != nil {
		return err
	}
	if _, err := writeFileAtomic(targetKey, keyPEM, 0o600, roots); err != nil {
		return err
	}
	return nil
}

func (m *ApplyManager) reloadAfterCustomCertChange() error {
	if m.isComposeRendered() {
		return m.reloadComposeCertificates("custom")
	}
	return nil
}

func parseLeafCertificate(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid certificate PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

func (m *ApplyManager) renewManagedTLSCertificates(deadline time.Time, renewBefore time.Duration) {
	if m.pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	q := store.NewCompat(store.PostgresCompatibleDBTX(m.pool.Pool))
	rows, err := q.PlatformListRenewableTLSCertificates(ctx)
	if err != nil {
		return
	}
	for _, row := range rows {
		if time.Now().After(deadline) {
			break
		}
		if row.Status == "active" && row.NotAfter > 0 && time.Until(time.UnixMicro(row.NotAfter)) > renewBefore {
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"action":         "renew",
			"certificate_id": row.ID,
		})
		_, _, _ = m.ManageCertificate(payload)
	}
}

// CertificateInventoryItem describes an on-disk panel or mail-domain TLS certificate.
type CertificateInventoryItem struct {
	Name          string     `json:"name"`
	Usage         string     `json:"usage"`
	PrimaryDomain string     `json:"primary_domain"`
	SANs          []string   `json:"sans"`
	Source        string     `json:"source"`
	Issuer        string     `json:"issuer"`
	NotBefore     *time.Time `json:"not_before,omitempty"`
	NotAfter      *time.Time `json:"not_after,omitempty"`
	Status        string     `json:"status"`
	CertPath      string     `json:"cert_path"`
}

// CertificateInventory scans on-disk panel and mail-domain certificates so
// the unified Console certificate view surfaces all existing ACME certificates.
func (m *ApplyManager) CertificateInventory(_ json.RawMessage) (string, string, error) {
	items := make([]CertificateInventoryItem, 0)
	now := time.Now()
	inspectFile := func(usage, fallbackDomain, canonicalPath string) {
		raw, err := os.ReadFile(m.target(canonicalPath)) // #nosec G304 -- canonical agent cert path.
		if err != nil {
			return
		}
		leaf, err := parseLeafCertificate(raw)
		if err != nil {
			return
		}
		primary := caddysite.NormalizeFQDN(leaf.Subject.CommonName)
		if primary == "" && len(leaf.DNSNames) > 0 {
			primary = caddysite.NormalizeFQDN(leaf.DNSNames[0])
		}
		if primary == "" {
			primary = fallbackDomain
		}
		sans := make([]string, 0, len(leaf.DNSNames))
		for _, s := range leaf.DNSNames {
			if ns := caddysite.NormalizeFQDN(s); ns != "" {
				sans = append(sans, ns)
			}
		}
		status := "active"
		switch {
		case now.After(leaf.NotAfter):
			status = "expired"
		case leaf.Issuer.String() == leaf.Subject.String():
			status = "pending"
		case leaf.NotAfter.Sub(now) <= 30*24*time.Hour:
			status = "expiring"
		}
		nb := leaf.NotBefore.UTC()
		na := leaf.NotAfter.UTC()
		issuer := leaf.Issuer.CommonName
		if issuer == "" && len(leaf.Issuer.Organization) > 0 {
			issuer = leaf.Issuer.Organization[0]
		}
		items = append(items, CertificateInventoryItem{
			Name:          primary,
			Usage:         usage,
			PrimaryDomain: primary,
			SANs:          sans,
			Source:        "acme_http01",
			Issuer:        issuer,
			NotBefore:     &nb,
			NotAfter:      &na,
			Status:        status,
			CertPath:      canonicalPath,
		})
	}

	panelCert := filepath.Join(m.root, "certs/panel/fullchain.pem")
	inspectFile("panel", m.hostname(), panelCert)

	domainsDir := m.target(filepath.Join(m.root, "certs/domains"))
	if entries, err := os.ReadDir(domainsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".cert") {
				continue
			}
			dom := strings.TrimSuffix(e.Name(), ".cert")
			inspectFile("mail", dom, filepath.Join(m.root, "certs/domains", e.Name()))
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Usage != items[j].Usage {
			return items[i].Usage < items[j].Usage
		}
		return items[i].PrimaryDomain < items[j].PrimaryDomain
	})
	out, _ := json.Marshal(map[string]any{"certificates": items})
	return string(out), "", nil
}

// readStagedZipFile reads a staged site zip strictly from stagingRoot,
// rejecting symlinks at every path component, non-regular files, and oversized
// archives.
func readStagedZipFile(stagingRoot, zipPath string, maxBytes int64) ([]byte, error) {
	cleanRoot := filepath.Clean(stagingRoot)
	cleanZip := filepath.Clean(zipPath)
	rel, err := filepath.Rel(cleanRoot, cleanZip)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: zip_path outside allowed staging root", ErrRejected)
	}

	// Verify baseDir, stagingRoot, and every path component down to cleanZip
	// are not symlinks.
	baseDir := filepath.Dir(cleanRoot)
	for _, dir := range []string{baseDir, cleanRoot} {
		info, lerr := os.Lstat(dir)
		if lerr != nil {
			return nil, fmt.Errorf("stat staged zip: %w", lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlinks are forbidden in staging path", ErrRejected)
		}
	}
	curr := cleanRoot
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		curr = filepath.Join(curr, seg)
		info, lerr := os.Lstat(curr)
		if lerr != nil {
			return nil, fmt.Errorf("stat staged zip: %w", lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlinks are forbidden in zip_path (%s)", ErrRejected, seg)
		}
	}

	f, err := os.OpenFile(cleanZip, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- path validated under stagingRoot with Lstat and O_NOFOLLOW.
	if err != nil {
		return nil, fmt.Errorf("open staged zip: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat staged zip: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: zip_path must be a regular file", ErrRejected)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: zip archive exceeds %d bytes", ErrRejected, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read staged zip: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: zip archive exceeds %d bytes", ErrRejected, maxBytes)
	}
	return data, nil
}
