package agentd

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxFSReadTextBytes = 2 * 1024 * 1024  // 2 MiB
	maxFSBinaryBytes   = 50 * 1024 * 1024 // 50 MiB
)

var (
	fsTextExts = map[string]struct{}{
		".html": {}, ".htm": {}, ".css": {}, ".scss": {}, ".less": {},
		".js": {}, ".mjs": {}, ".cjs": {}, ".ts": {}, ".tsx": {}, ".jsx": {},
		".json": {}, ".xml": {}, ".svg": {}, ".txt": {}, ".md": {}, ".markdown": {},
		".yml": {}, ".yaml": {}, ".toml": {}, ".ini": {}, ".conf": {}, ".caddy": {},
		".env": {}, ".csv": {}, ".log": {}, ".sh": {}, ".sql": {}, ".php": {},
		".py": {}, ".go": {}, ".rs": {}, ".htaccess": {}, ".robots": {},
	}
	fsImageExts = map[string]struct{}{
		".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".webp": {},
		".svg": {}, ".ico": {}, ".avif": {}, ".bmp": {},
	}
)

// resolveSitePath validates siteKey and relPath, walks every existing component
// from siteRoot downwards with os.Lstat to reject symlinks, and guarantees
// absPath is strictly inside siteRoot (or equal to siteRoot only if allowRoot).
func resolveSitePath(m *ApplyManager, siteKey, relPath string, allowRoot bool) (siteRoot, absPath, cleanRel string, err error) {
	siteRoot, err = m.siteDir(siteKey)
	if err != nil {
		return "", "", "", err
	}
	cleanRoot := filepath.Clean(siteRoot)

	if strings.ContainsRune(relPath, '\x00') || strings.ContainsRune(relPath, '\\') || strings.HasPrefix(relPath, "/") {
		return "", "", "", fmt.Errorf("%w: unsafe relative path %q", ErrRejected, relPath)
	}

	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || trimmed == "." {
		if !allowRoot {
			return "", "", "", fmt.Errorf("%w: path cannot be empty or root", ErrRejected)
		}
		if err := ensureNoSymlinksDown(cleanRoot, ""); err != nil {
			return "", "", "", err
		}
		return cleanRoot, cleanRoot, ".", nil
	}

	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", "", "", fmt.Errorf("%w: path traversal %q is forbidden", ErrRejected, relPath)
		}
	}

	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		if !allowRoot {
			return "", "", "", fmt.Errorf("%w: path cannot be root", ErrRejected)
		}
		if err := ensureNoSymlinksDown(cleanRoot, ""); err != nil {
			return "", "", "", err
		}
		return cleanRoot, cleanRoot, ".", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", "", "", fmt.Errorf("%w: path traversal %q is forbidden", ErrRejected, relPath)
	}

	absPath = filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(cleaned)))
	if absPath == cleanRoot {
		if !allowRoot {
			return "", "", "", fmt.Errorf("%w: path cannot be root", ErrRejected)
		}
	} else if !strings.HasPrefix(absPath, cleanRoot+string(filepath.Separator)) {
		return "", "", "", fmt.Errorf("%w: path %q escapes site root", ErrRejected, relPath)
	}

	if err := ensureNoSymlinksDown(cleanRoot, cleaned); err != nil {
		return "", "", "", err
	}
	return cleanRoot, absPath, cleaned, nil
}

func ensureNoSymlinksDown(siteRoot, cleanRel string) error {
	if info, err := os.Lstat(siteRoot); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: site root is a symlink", ErrRejected)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		return nil
	}

	if cleanRel == "" || cleanRel == "." {
		return nil
	}
	curr := siteRoot
	for _, seg := range strings.Split(cleanRel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		curr = filepath.Join(curr, seg)
		info, err := os.Lstat(curr)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlinks are forbidden (%s)", ErrRejected, seg)
		}
	}
	return nil
}

func isTextFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	_, ok := fsTextExts[ext]
	return ok
}

func isImageFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	_, ok := fsImageExts[ext]
	return ok
}

func writeFileInSiteAtomic(absPath string, data []byte) error {
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".urmail-fs-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, absPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// SiteFSList lists entries in a subdirectory of /srv/urmail/sites/<site_key>.
func (m *ApplyManager) SiteFSList(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string `json:"site_key"`
		RelDir  string `json:"rel_dir"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	siteRoot, absDir, cleanRel, err := resolveSitePath(m, p.SiteKey, p.RelDir, true)
	if err != nil {
		return "", "", err
	}

	type fsEntry struct {
		Name    string `json:"name"`
		Path    string `json:"path"`
		IsDir   bool   `json:"is_dir"`
		Size    int64  `json:"size"`
		ModTime string `json:"mod_time"`
		IsText  bool   `json:"is_text"`
		IsImage bool   `json:"is_image"`
	}

	displayRel := cleanRel
	if displayRel == "." {
		displayRel = ""
	}
	entries := make([]fsEntry, 0)
	dirEntries, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) && cleanRel == "." {
			out, _ := json.Marshal(map[string]any{
				"site_key":         p.SiteKey,
				"rel_dir":          displayRel,
				"entries":          entries,
				"site_file_count":  0,
				"site_total_bytes": 0,
			})
			return string(out), "", nil
		}
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: directory not found", ErrRejected)
		}
		return "", "", err
	}

	for _, de := range dirEntries {
		if de.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, infoErr := de.Info()
		if infoErr != nil {
			continue
		}
		entryPath := de.Name()
		if cleanRel != "." {
			entryPath = path.Join(cleanRel, de.Name())
		}
		isDir := de.IsDir()
		size := info.Size()
		if isDir {
			size = 0
		}
		entries = append(entries, fsEntry{
			Name:    de.Name(),
			Path:    entryPath,
			IsDir:   isDir,
			Size:    size,
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
			IsText:  !isDir && isTextFile(de.Name()),
			IsImage: !isDir && isImageFile(de.Name()),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})

	fileCount, totalBytes, err := dirStats(siteRoot)
	if err != nil {
		return "", "", err
	}

	out, _ := json.Marshal(map[string]any{
		"site_key":         p.SiteKey,
		"rel_dir":          displayRel,
		"entries":          entries,
		"site_file_count":  fileCount,
		"site_total_bytes": totalBytes,
	})
	return string(out), "", nil
}

// SiteFSRead reads a file inside a site's sandboxed directory.
func (m *ApplyManager) SiteFSRead(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey  string `json:"site_key"`
		RelPath  string `json:"rel_path"`
		AsBase64 bool   `json:"as_base64"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	_, absPath, cleanRel, err := resolveSitePath(m, p.SiteKey, p.RelPath, false)
	if err != nil {
		return "", "", err
	}

	info, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: file not found", ErrRejected)
		}
		return "", "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
	}
	if info.IsDir() {
		return "", "", fmt.Errorf("%w: cannot read a directory", ErrRejected)
	}

	limit := int64(maxFSReadTextBytes)
	if p.AsBase64 {
		limit = maxFSBinaryBytes
	}
	if info.Size() > limit {
		return "", "", fmt.Errorf("%w: file exceeds read limit (%d bytes)", ErrRejected, limit)
	}

	data, err := os.ReadFile(absPath) // #nosec G304 -- absPath verified inside siteRoot without symlinks.
	if err != nil {
		return "", "", err
	}

	mimeType := mime.TypeByExtension(filepath.Ext(absPath))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}

	encoding := "utf8"
	var content string
	if p.AsBase64 {
		encoding = "base64"
		content = base64.StdEncoding.EncodeToString(data)
	} else {
		if !utf8.Valid(data) {
			return "", "", fmt.Errorf("%w: binary file requires as_base64=true", ErrRejected)
		}
		content = string(data)
	}

	out, _ := json.Marshal(map[string]any{
		"path":     cleanRel,
		"size":     info.Size(),
		"encoding": encoding,
		"content":  content,
		"mime":     mimeType,
	})
	return string(out), "", nil
}

// SiteFSWrite atomically writes a file inside a site's sandboxed directory.
func (m *ApplyManager) SiteFSWrite(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey  string `json:"site_key"`
		RelPath  string `json:"rel_path"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	siteRoot, absPath, cleanRel, err := resolveSitePath(m, p.SiteKey, p.RelPath, false)
	if err != nil {
		return "", "", err
	}

	var data []byte
	switch strings.ToLower(strings.TrimSpace(p.Encoding)) {
	case "", "utf8":
		data = []byte(p.Content)
	case "base64":
		if int64(len(p.Content)) > maxRequestLineBytes {
			return "", "", fmt.Errorf("%w: base64 payload exceeds %d-byte request line limit; use staged path upload", ErrRejected, maxRequestLineBytes)
		}
		data, err = base64.StdEncoding.DecodeString(p.Content)
		if err != nil {
			return "", "", fmt.Errorf("%w: invalid base64 content: %w", ErrRejected, err)
		}
	default:
		return "", "", fmt.Errorf("%w: unsupported encoding %q", ErrRejected, p.Encoding)
	}

	if int64(len(data)) > maxFSBinaryBytes {
		return "", "", fmt.Errorf("%w: file exceeds 50 MiB limit", ErrRejected)
	}

	var existingSize int64
	isNewFile := true
	if info, statErr := os.Lstat(absPath); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
		}
		if info.IsDir() {
			return "", "", fmt.Errorf("%w: destination is a directory", ErrRejected)
		}
		existingSize = info.Size()
		isNewFile = false
	} else if !os.IsNotExist(statErr) {
		return "", "", statErr
	}

	curCount, curBytes, err := dirStats(siteRoot)
	if err != nil {
		return "", "", err
	}
	if isNewFile && curCount+1 > maxSiteFileCount {
		return "", "", fmt.Errorf("%w: site file count exceeds %d", ErrRejected, maxSiteFileCount)
	}
	newTotal := curBytes - existingSize + int64(len(data))
	if newTotal > maxSiteUncompressedBytes {
		return "", "", fmt.Errorf("%w: site total size exceeds %d bytes", ErrRejected, maxSiteUncompressedBytes)
	}

	if err := writeFileInSiteAtomic(absPath, data); err != nil {
		return "", "", err
	}

	out, _ := json.Marshal(map[string]any{
		"path": cleanRel,
		"size": len(data),
	})
	return string(out), "", nil
}

// SiteFSMkdir creates a directory inside a site's sandboxed directory.
func (m *ApplyManager) SiteFSMkdir(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string `json:"site_key"`
		RelPath string `json:"rel_path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	_, absPath, cleanRel, err := resolveSitePath(m, p.SiteKey, p.RelPath, false)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(absPath, 0o755); err != nil {
		return "", "", err
	}
	out, _ := json.Marshal(map[string]any{
		"path":    cleanRel,
		"created": true,
	})
	return string(out), "", nil
}

// SiteFSRename renames a file or directory inside a site's sandboxed directory.
func (m *ApplyManager) SiteFSRename(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey  string `json:"site_key"`
		FromPath string `json:"from_path"`
		ToPath   string `json:"to_path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	_, fromAbs, fromClean, err := resolveSitePath(m, p.SiteKey, p.FromPath, false)
	if err != nil {
		return "", "", err
	}
	_, toAbs, toClean, err := resolveSitePath(m, p.SiteKey, p.ToPath, false)
	if err != nil {
		return "", "", err
	}
	if fromClean == toClean {
		out, _ := json.Marshal(map[string]any{"from_path": fromClean, "to_path": toClean})
		return string(out), "", nil
	}
	if strings.HasPrefix(toClean+"/", fromClean+"/") {
		return "", "", fmt.Errorf("%w: cannot rename directory into its own descendant", ErrRejected)
	}
	if _, err := os.Lstat(fromAbs); err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: source path not found", ErrRejected)
		}
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(toAbs), 0o755); err != nil {
		return "", "", err
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		return "", "", err
	}
	out, _ := json.Marshal(map[string]any{
		"from_path": fromClean,
		"to_path":   toClean,
	})
	return string(out), "", nil
}

// SiteFSDelete deletes one or more files or directories inside a site's sandbox.
func (m *ApplyManager) SiteFSDelete(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string   `json:"site_key"`
		Paths   []string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if len(p.Paths) == 0 {
		return "", "", fmt.Errorf("%w: paths is required", ErrRejected)
	}

	type resolvedTarget struct {
		abs   string
		clean string
	}
	targets := make([]resolvedTarget, 0, len(p.Paths))
	for _, rp := range p.Paths {
		_, absPath, cleanRel, err := resolveSitePath(m, p.SiteKey, rp, false)
		if err != nil {
			return "", "", err
		}
		targets = append(targets, resolvedTarget{abs: absPath, clean: cleanRel})
	}

	deleted := make([]string, 0, len(targets))
	for _, t := range targets {
		if err := os.RemoveAll(t.abs); err != nil {
			return "", "", err
		}
		deleted = append(deleted, t.clean)
	}
	out, _ := json.Marshal(map[string]any{"deleted": deleted})
	return string(out), "", nil
}

// SiteFSCopy copies files or directories within a site's sandboxed directory.
func (m *ApplyManager) SiteFSCopy(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string   `json:"site_key"`
		Sources []string `json:"sources"`
		DestDir string   `json:"dest_dir"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if len(p.Sources) == 0 {
		return "", "", fmt.Errorf("%w: sources is required", ErrRejected)
	}
	siteRoot, destAbs, destClean, err := resolveSitePath(m, p.SiteKey, p.DestDir, true)
	if err != nil {
		return "", "", err
	}
	if info, statErr := os.Lstat(destAbs); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", fmt.Errorf("%w: dest_dir must be a directory", ErrRejected)
		}
	} else if !os.IsNotExist(statErr) {
		return "", "", statErr
	}

	curCount, curBytes, err := dirStats(siteRoot)
	if err != nil {
		return "", "", err
	}

	type copyItem struct {
		srcAbs   string
		srcClean string
		dstAbs   string
	}
	items := make([]copyItem, 0, len(p.Sources))
	var addCount int
	var addBytes int64

	for _, src := range p.Sources {
		_, srcAbs, srcClean, resolveErr := resolveSitePath(m, p.SiteKey, src, false)
		if resolveErr != nil {
			return "", "", resolveErr
		}
		srcInfo, statErr := os.Lstat(srcAbs)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return "", "", fmt.Errorf("%w: source %q not found", ErrRejected, src)
			}
			return "", "", statErr
		}
		if srcInfo.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
		}
		if srcInfo.IsDir() && (destClean == srcClean || strings.HasPrefix(destClean+"/", srcClean+"/")) {
			return "", "", fmt.Errorf("%w: cannot copy directory into itself or descendant", ErrRejected)
		}

		cnt, sz, statsErr := dirStats(srcAbs)
		if statsErr != nil {
			return "", "", statsErr
		}
		if !srcInfo.IsDir() {
			cnt = 1
			sz = srcInfo.Size()
		}
		addCount += cnt
		addBytes += sz

		dstAbs := filepath.Join(destAbs, filepath.Base(srcAbs))
		items = append(items, copyItem{srcAbs: srcAbs, srcClean: srcClean, dstAbs: dstAbs})
	}

	if curCount+addCount > maxSiteFileCount {
		return "", "", fmt.Errorf("%w: site file count would exceed %d", ErrRejected, maxSiteFileCount)
	}
	if curBytes+addBytes > maxSiteUncompressedBytes {
		return "", "", fmt.Errorf("%w: site total size would exceed %d bytes", ErrRejected, maxSiteUncompressedBytes)
	}

	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return "", "", err
	}
	for _, it := range items {
		if err := copyPathRecursive(it.srcAbs, it.dstAbs); err != nil {
			return "", "", err
		}
	}

	out, _ := json.Marshal(map[string]any{
		"copied":   len(items),
		"dest_dir": destClean,
	})
	return string(out), "", nil
}

func copyPathRecursive(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyPathRecursive(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src) // #nosec G304 -- src verified inside siteRoot.
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) // #nosec G304 -- dst verified inside siteRoot.
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// SiteFSMove moves files or directories within a site's sandboxed directory.
func (m *ApplyManager) SiteFSMove(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey string   `json:"site_key"`
		Sources []string `json:"sources"`
		DestDir string   `json:"dest_dir"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if len(p.Sources) == 0 {
		return "", "", fmt.Errorf("%w: sources is required", ErrRejected)
	}
	_, destAbs, destClean, err := resolveSitePath(m, p.SiteKey, p.DestDir, true)
	if err != nil {
		return "", "", err
	}
	if info, statErr := os.Lstat(destAbs); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", fmt.Errorf("%w: dest_dir must be a directory", ErrRejected)
		}
	} else if !os.IsNotExist(statErr) {
		return "", "", statErr
	}

	type moveItem struct {
		srcAbs string
		dstAbs string
	}
	items := make([]moveItem, 0, len(p.Sources))
	for _, src := range p.Sources {
		_, srcAbs, srcClean, resolveErr := resolveSitePath(m, p.SiteKey, src, false)
		if resolveErr != nil {
			return "", "", resolveErr
		}
		srcInfo, statErr := os.Lstat(srcAbs)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return "", "", fmt.Errorf("%w: source %q not found", ErrRejected, src)
			}
			return "", "", statErr
		}
		if srcInfo.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
		}
		if srcInfo.IsDir() && (destClean == srcClean || strings.HasPrefix(destClean+"/", srcClean+"/")) {
			return "", "", fmt.Errorf("%w: cannot move directory into itself or descendant", ErrRejected)
		}
		items = append(items, moveItem{
			srcAbs: srcAbs,
			dstAbs: filepath.Join(destAbs, filepath.Base(srcAbs)),
		})
	}

	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return "", "", err
	}
	for _, it := range items {
		if it.srcAbs == it.dstAbs {
			continue
		}
		if err := os.Rename(it.srcAbs, it.dstAbs); err != nil {
			return "", "", err
		}
	}

	out, _ := json.Marshal(map[string]any{
		"moved":    len(items),
		"dest_dir": destClean,
	})
	return string(out), "", nil
}

// SiteFSCompress creates a zip archive from paths inside a site's sandbox.
func (m *ApplyManager) SiteFSCompress(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey      string   `json:"site_key"`
		Paths        []string `json:"paths"`
		OutputPath   string   `json:"output_path"`
		ReturnBase64 bool     `json:"return_base64"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if len(p.Paths) == 0 {
		return "", "", fmt.Errorf("%w: paths is required", ErrRejected)
	}

	var outAbs, outClean string
	var siteRoot string
	if !p.ReturnBase64 {
		var err error
		siteRoot, outAbs, outClean, err = resolveSitePath(m, p.SiteKey, p.OutputPath, false)
		if err != nil {
			return "", "", err
		}
	} else {
		var err error
		siteRoot, err = m.siteDir(p.SiteKey)
		if err != nil {
			return "", "", err
		}
	}

	type srcItem struct {
		abs   string
		clean string
	}
	sources := make([]srcItem, 0, len(p.Paths))
	for _, rp := range p.Paths {
		_, absPath, cleanRel, err := resolveSitePath(m, p.SiteKey, rp, false)
		if err != nil {
			return "", "", err
		}
		if _, err := os.Lstat(absPath); err != nil {
			if os.IsNotExist(err) {
				return "", "", fmt.Errorf("%w: path %q not found", ErrRejected, rp)
			}
			return "", "", err
		}
		sources = append(sources, srcItem{abs: absPath, clean: cleanRel})
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var archivedCount int
	var archivedBytes int64
	maxRaw := int64(maxSiteUncompressedBytes)
	if p.ReturnBase64 {
		maxRaw = maxFSBinaryBytes
	}

	for _, src := range sources {
		baseParent := filepath.Dir(src.abs)
		err := filepath.WalkDir(src.abs, func(curr string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlinks are forbidden", ErrRejected)
			}
			rel, relErr := filepath.Rel(baseParent, curr)
			if relErr != nil {
				return relErr
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				hdr := &zip.FileHeader{Name: relSlash + "/", Method: zip.Deflate}
				hdr.SetMode(0o755 | os.ModeDir)
				_, err := zw.CreateHeader(hdr)
				return err
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			archivedCount++
			if archivedCount > maxSiteFileCount {
				return fmt.Errorf("%w: archive file count exceeds %d", ErrRejected, maxSiteFileCount)
			}
			archivedBytes += info.Size()
			if archivedBytes > maxRaw {
				return fmt.Errorf("%w: archive input size exceeds limit", ErrRejected)
			}

			hdr, hdrErr := zip.FileInfoHeader(info)
			if hdrErr != nil {
				return hdrErr
			}
			hdr.Name = relSlash
			hdr.Method = zip.Deflate
			w, wErr := zw.CreateHeader(hdr)
			if wErr != nil {
				return wErr
			}
			f, openErr := os.Open(curr) // #nosec G304,G122 -- curr is inside siteRoot and symlinks are rejected above.
			if openErr != nil {
				return openErr
			}
			_, copyErr := io.Copy(w, f)
			_ = f.Close()
			return copyErr
		})
		if err != nil {
			_ = zw.Close()
			return "", "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", "", err
	}

	if p.ReturnBase64 {
		if int64(buf.Len()) > maxFSBinaryBytes {
			return "", "", fmt.Errorf("%w: archive exceeds 50 MiB base64 limit", ErrRejected)
		}
		out, _ := json.Marshal(map[string]any{
			"zip_base64": base64.StdEncoding.EncodeToString(buf.Bytes()),
			"size":       buf.Len(),
		})
		return string(out), "", nil
	}

	if int64(buf.Len()) > maxSiteZipBytes {
		return "", "", fmt.Errorf("%w: archive exceeds %d bytes", ErrRejected, maxSiteZipBytes)
	}
	curCount, curBytes, err := dirStats(siteRoot)
	if err != nil {
		return "", "", err
	}
	if curCount+1 > maxSiteFileCount || curBytes+int64(buf.Len()) > maxSiteUncompressedBytes {
		return "", "", fmt.Errorf("%w: site quota exceeded", ErrRejected)
	}
	if err := writeFileInSiteAtomic(outAbs, buf.Bytes()); err != nil {
		return "", "", err
	}
	out, _ := json.Marshal(map[string]any{
		"path": outClean,
		"size": buf.Len(),
	})
	return string(out), "", nil
}

// SiteFSExtract extracts a zip archive inside a site's sandboxed directory
// with zip-slip, symlink, and size-bomb protections.
func (m *ApplyManager) SiteFSExtract(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey     string `json:"site_key"`
		ArchivePath string `json:"archive_path"`
		DestDir     string `json:"dest_dir"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	siteRoot, archiveAbs, _, err := resolveSitePath(m, p.SiteKey, p.ArchivePath, false)
	if err != nil {
		return "", "", err
	}
	_, destAbs, destClean, err := resolveSitePath(m, p.SiteKey, p.DestDir, true)
	if err != nil {
		return "", "", err
	}

	archiveInfo, err := os.Lstat(archiveAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: archive not found", ErrRejected)
		}
		return "", "", err
	}
	if archiveInfo.Mode()&os.ModeSymlink != 0 || archiveInfo.IsDir() {
		return "", "", fmt.Errorf("%w: invalid archive path", ErrRejected)
	}
	if archiveInfo.Size() > maxSiteZipBytes {
		return "", "", fmt.Errorf("%w: archive exceeds %d bytes", ErrRejected, maxSiteZipBytes)
	}

	zr, err := zip.OpenReader(archiveAbs)
	if err != nil {
		return "", "", fmt.Errorf("%w: invalid zip archive: %w", ErrRejected, err)
	}
	defer func() { _ = zr.Close() }()

	if len(zr.File) > maxSiteFileCount {
		return "", "", fmt.Errorf("%w: archive has too many entries", ErrRejected)
	}

	curCount, curBytes, err := dirStats(siteRoot)
	if err != nil {
		return "", "", err
	}

	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return "", "", err
	}

	var extractedCount int
	var extractedBytes int64
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: symlinks are forbidden in archives (%s)", ErrRejected, f.Name)
		}
		rel, skip, pathErr := sanitizeZipEntryPath(f.Name, "")
		if pathErr != nil {
			return "", "", pathErr
		}
		if skip {
			continue
		}
		target := filepath.Join(destAbs, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, destAbs+string(filepath.Separator)) {
			return "", "", fmt.Errorf("%w: zip-slip path detected: %s", ErrRejected, f.Name)
		}
		if err := ensureNoSymlinksDown(destAbs, rel); err != nil {
			return "", "", err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", "", err
			}
			continue
		}
		extractedCount++
		if curCount+extractedCount > maxSiteFileCount {
			return "", "", fmt.Errorf("%w: extracted file count exceeds %d", ErrRejected, maxSiteFileCount)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", "", err
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return "", "", openErr
		}
		outFile, createErr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) // #nosec G304 -- target verified under destAbs.
		if createErr != nil {
			_ = rc.Close()
			return "", "", createErr
		}
		remaining := maxSiteUncompressedBytes - curBytes - extractedBytes
		if remaining < 0 {
			remaining = 0
		}
		n, copyErr := io.Copy(outFile, io.LimitReader(rc, remaining+1))
		_ = outFile.Close()
		_ = rc.Close()
		if copyErr != nil {
			return "", "", copyErr
		}
		extractedBytes += n
		if curBytes+extractedBytes > maxSiteUncompressedBytes {
			return "", "", fmt.Errorf("%w: uncompressed site exceeds %d bytes", ErrRejected, maxSiteUncompressedBytes)
		}
	}

	out, _ := json.Marshal(map[string]any{
		"dest_dir":    destClean,
		"file_count":  extractedCount,
		"total_bytes": extractedBytes,
	})
	return string(out), "", nil
}
