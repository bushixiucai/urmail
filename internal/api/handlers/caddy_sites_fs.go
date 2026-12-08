package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/store"
)

const (
	opSiteFSList           = "site.fs.list"
	opSiteFSRead           = "site.fs.read"
	opSiteFSWrite          = "site.fs.write"
	opSiteFSMkdir          = "site.fs.mkdir"
	opSiteFSRename         = "site.fs.rename"
	opSiteFSDelete         = "site.fs.delete"
	opSiteFSCopy           = "site.fs.copy"
	opSiteFSMove           = "site.fs.move"
	opSiteFSCompress       = "site.fs.compress"
	opSiteFSExtract        = "site.fs.extract"
	opSiteReleasesList     = "site.releases.list"
	opSiteReleasesRollback = "site.releases.rollback"
	opCaddyCapabilities    = "caddy.capabilities"
	opSiteLogsQuery        = "site.logs.query"
	opSystemListeningPorts = "system.listening_ports"
)

const maxFSUploadTotalBytes = 50 << 20 // 50 MiB

func (h *CaddySitesHandler) loadCaddySiteCommitted(c *gin.Context) (store.CaddySite, bool) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return store.CaddySite{}, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return store.CaddySite{}, false
	}
	fallback := requestStore(c, h.Store)
	if h.AppPool == nil && fallback == nil {
		authError(c, http.StatusServiceUnavailable, "STORE_UNAVAILABLE")
		return store.CaddySite{}, false
	}
	var site store.CaddySite
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, fallback, tenant, func(q *store.Queries) error {
		var txErr error
		site, txErr = q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{
			TenantID: tenant,
			ID:       id,
		})
		return txErr
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return store.CaddySite{}, false
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_LOAD_FAILED")
		return store.CaddySite{}, false
	}
	return site, true
}

func (h *CaddySitesHandler) loadCaddySiteForAgent(c *gin.Context) (store.CaddySite, *agent.Client, bool) {
	site, ok := h.loadCaddySiteCommitted(c)
	if !ok {
		return store.CaddySite{}, nil, false
	}
	client := h.agentClient()
	if client == nil {
		authError(c, http.StatusServiceUnavailable, "AGENT_UNAVAILABLE")
		return store.CaddySite{}, nil, false
	}
	return site, client, true
}

func callAgentJSON(c *gin.Context, client *agent.Client, timeout time.Duration, op string, params map[string]any, errCode string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	resp, agentErr := client.Do(ctx, op, params)
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadGateway, errCode)
		return
	}
	var out any
	if resp != nil && strings.TrimSpace(resp.Stdout) != "" {
		_ = json.Unmarshal([]byte(resp.Stdout), &out)
	}
	if out == nil {
		out = gin.H{"ok": true}
	}
	c.JSON(http.StatusOK, out)
}

func sanitizeDownloadFilename(name, fallback string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.NewReplacer(`"`, "", "\r", "", "\n", "", "/", "_", "\\", "_").Replace(base)
	if base == "" || base == "." || base == ".." {
		return fallback
	}
	return base
}

func trimRelPath(p string) string {
	trimmed := strings.TrimSpace(p)
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "." {
		return ""
	}
	return trimmed
}

// FSList lists directory entries inside a site's static root.
func (h *CaddySitesHandler) FSList(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	dir := trimRelPath(c.DefaultQuery("dir", ""))
	callAgentJSON(c, client, 15*time.Second, opSiteFSList, map[string]any{
		"site_key": site.SiteKey,
		"rel_dir":  dir,
	}, "SITE_FS_LIST_FAILED")
}

// FSRead reads a text file inside a site's static root.
func (h *CaddySitesHandler) FSRead(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	filePath := trimRelPath(c.Query("path"))
	if filePath == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	asBase64 := c.Query("base64") == "1" || strings.EqualFold(c.Query("base64"), "true")
	callAgentJSON(c, client, 15*time.Second, opSiteFSRead, map[string]any{
		"site_key":  site.SiteKey,
		"rel_path":  filePath,
		"as_base64": asBase64,
	}, "SITE_FS_READ_FAILED")
}

// FSDownload downloads a file from a site's static root as an attachment.
func (h *CaddySitesHandler) FSDownload(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	filePath := trimRelPath(c.Query("path"))
	if filePath == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	resp, agentErr := client.Do(ctx, opSiteFSRead, map[string]any{
		"site_key":  site.SiteKey,
		"rel_path":  filePath,
		"as_base64": true,
	})
	cancel()
	if agentErr != nil || resp == nil {
		authError(c, http.StatusBadGateway, "SITE_FS_DOWNLOAD_FAILED")
		return
	}
	var payload struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal([]byte(resp.Stdout), &payload); err != nil {
		authError(c, http.StatusBadGateway, "SITE_FS_DOWNLOAD_FAILED")
		return
	}
	var data []byte
	if payload.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(payload.Content)
		if err != nil {
			authError(c, http.StatusBadGateway, "SITE_FS_DOWNLOAD_FAILED")
			return
		}
		data = decoded
	} else {
		data = []byte(payload.Content)
	}
	filename := sanitizeDownloadFilename(path.Base(filePath), "download.bin")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/octet-stream", data)
}

// FSUpload uploads one or more files via multipart form into a site's directory (max 50 MiB total).
func (h *CaddySitesHandler) FSUpload(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	form, err := c.MultipartForm()
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	files := form.File["files"]
	if len(files) == 0 {
		files = form.File["file"]
	}
	if len(files) == 0 {
		authError(c, http.StatusBadRequest, "SITE_FILES_REQUIRED")
		return
	}
	var totalBytes int64
	for _, fh := range files {
		totalBytes += fh.Size
	}
	if totalBytes > maxFSUploadTotalBytes {
		authError(c, http.StatusRequestEntityTooLarge, "SITE_UPLOAD_TOO_LARGE")
		return
	}

	dir := trimRelPath(c.PostForm("dir"))
	var uploaded []string
	var readSoFar int64
	for _, fh := range files {
		name := sanitizeDownloadFilename(fh.Filename, "")
		if name == "" {
			authError(c, http.StatusBadRequest, "INVALID_INPUT")
			return
		}
		f, err := fh.Open()
		if err != nil {
			authError(c, http.StatusBadRequest, "SITE_FILE_OPEN_FAILED")
			return
		}
		remaining := maxFSUploadTotalBytes - readSoFar
		raw, readErr := io.ReadAll(io.LimitReader(f, remaining+1))
		_ = f.Close()
		if readErr != nil {
			authError(c, http.StatusBadRequest, "SITE_FILE_READ_FAILED")
			return
		}
		readSoFar += int64(len(raw))
		if readSoFar > maxFSUploadTotalBytes {
			authError(c, http.StatusRequestEntityTooLarge, "SITE_UPLOAD_TOO_LARGE")
			return
		}
		targetPath := name
		if dir != "" {
			targetPath = path.Join(dir, name)
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
		_, agentErr := client.Do(ctx, opSiteFSWrite, map[string]any{
			"site_key": site.SiteKey,
			"rel_path": targetPath,
			"content":  base64.StdEncoding.EncodeToString(raw),
			"encoding": "base64",
		})
		cancel()
		if agentErr != nil {
			authError(c, http.StatusBadGateway, "SITE_FS_UPLOAD_FAILED")
			return
		}
		uploaded = append(uploaded, targetPath)
	}
	c.JSON(http.StatusOK, gin.H{"uploaded": len(uploaded), "paths": uploaded})
}

// FSWrite writes text content to a file inside a site's static root.
func (h *CaddySitesHandler) FSWrite(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	relPath := ""
	if c.ShouldBindJSON(&input) == nil {
		relPath = trimRelPath(input.Path)
	}
	if relPath == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 15*time.Second, opSiteFSWrite, map[string]any{
		"site_key": site.SiteKey,
		"rel_path": relPath,
		"content":  input.Content,
		"encoding": "utf8",
	}, "SITE_FS_WRITE_FAILED")
}

// FSMkdir creates a directory inside a site's static root.
func (h *CaddySitesHandler) FSMkdir(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Path string `json:"path"`
	}
	relPath := ""
	if c.ShouldBindJSON(&input) == nil {
		relPath = trimRelPath(input.Path)
	}
	if relPath == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 15*time.Second, opSiteFSMkdir, map[string]any{
		"site_key": site.SiteKey,
		"rel_path": relPath,
	}, "SITE_FS_MKDIR_FAILED")
}

// FSRename renames or moves a single file/directory inside a site's static root.
func (h *CaddySitesHandler) FSRename(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		FromPath string `json:"from_path"`
		ToPath   string `json:"to_path"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	fromPath := trimRelPath(input.FromPath)
	toPath := trimRelPath(input.ToPath)
	if fromPath == "" || toPath == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 15*time.Second, opSiteFSRename, map[string]any{
		"site_key":  site.SiteKey,
		"from_path": fromPath,
		"to_path":   toPath,
	}, "SITE_FS_RENAME_FAILED")
}

// FSDelete deletes one or more files/directories inside a site's static root.
func (h *CaddySitesHandler) FSDelete(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Paths []string `json:"paths"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.Paths) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	cleaned := make([]string, 0, len(input.Paths))
	for _, p := range input.Paths {
		if cp := trimRelPath(p); cp != "" {
			cleaned = append(cleaned, cp)
		}
	}
	if len(cleaned) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 30*time.Second, opSiteFSDelete, map[string]any{
		"site_key": site.SiteKey,
		"paths":    cleaned,
	}, "SITE_FS_DELETE_FAILED")
}

// FSCopy copies files/directories inside a site's static root.
func (h *CaddySitesHandler) FSCopy(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Sources []string `json:"sources"`
		DestDir string   `json:"dest_dir"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.Sources) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	sources := make([]string, 0, len(input.Sources))
	for _, s := range input.Sources {
		if cs := trimRelPath(s); cs != "" {
			sources = append(sources, cs)
		}
	}
	if len(sources) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 30*time.Second, opSiteFSCopy, map[string]any{
		"site_key": site.SiteKey,
		"sources":  sources,
		"dest_dir": trimRelPath(input.DestDir),
	}, "SITE_FS_COPY_FAILED")
}

// FSMove moves files/directories inside a site's static root.
func (h *CaddySitesHandler) FSMove(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Sources []string `json:"sources"`
		DestDir string   `json:"dest_dir"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.Sources) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	sources := make([]string, 0, len(input.Sources))
	for _, s := range input.Sources {
		if cs := trimRelPath(s); cs != "" {
			sources = append(sources, cs)
		}
	}
	if len(sources) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 30*time.Second, opSiteFSMove, map[string]any{
		"site_key": site.SiteKey,
		"sources":  sources,
		"dest_dir": trimRelPath(input.DestDir),
	}, "SITE_FS_MOVE_FAILED")
}

// FSCompress creates a zip archive inside a site's static root.
func (h *CaddySitesHandler) FSCompress(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		Paths      []string `json:"paths"`
		OutputPath string   `json:"output_path"`
	}
	if c.ShouldBindJSON(&input) != nil || trimRelPath(input.OutputPath) == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	paths := make([]string, 0, len(input.Paths))
	for _, p := range input.Paths {
		if cp := trimRelPath(p); cp != "" {
			paths = append(paths, cp)
		}
	}
	callAgentJSON(c, client, 60*time.Second, opSiteFSCompress, map[string]any{
		"site_key":    site.SiteKey,
		"paths":       paths,
		"output_path": trimRelPath(input.OutputPath),
	}, "SITE_FS_COMPRESS_FAILED")
}

// FSExtract extracts an archive inside a site's static root.
func (h *CaddySitesHandler) FSExtract(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		ArchivePath string `json:"archive_path"`
		DestDir     string `json:"dest_dir"`
	}
	if c.ShouldBindJSON(&input) != nil || trimRelPath(input.ArchivePath) == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	callAgentJSON(c, client, 60*time.Second, opSiteFSExtract, map[string]any{
		"site_key":     site.SiteKey,
		"archive_path": trimRelPath(input.ArchivePath),
		"dest_dir":     trimRelPath(input.DestDir),
	}, "SITE_FS_EXTRACT_FAILED")
}

// FSExportZip compresses the site's static root and streams it as <site_key>.zip.
func (h *CaddySitesHandler) FSExportZip(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	resp, agentErr := client.Do(ctx, opSiteFSCompress, map[string]any{
		"site_key":      site.SiteKey,
		"paths":         []string{},
		"return_base64": true,
	})
	cancel()
	if agentErr != nil || resp == nil {
		authError(c, http.StatusBadGateway, "SITE_FS_EXPORT_FAILED")
		return
	}
	var payload struct {
		ZipBase64     string `json:"zip_base64"`
		ContentBase64 string `json:"content_base64"`
	}
	if err := json.Unmarshal([]byte(resp.Stdout), &payload); err != nil {
		authError(c, http.StatusBadGateway, "SITE_FS_EXPORT_FAILED")
		return
	}
	b64 := payload.ZipBase64
	if b64 == "" {
		b64 = payload.ContentBase64
	}
	zipBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		authError(c, http.StatusBadGateway, "SITE_FS_EXPORT_FAILED")
		return
	}
	filename := sanitizeDownloadFilename(site.SiteKey+".zip", "site.zip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/zip", zipBytes)
}

// ListReleases lists static deployment releases for a site.
func (h *CaddySitesHandler) ListReleases(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	callAgentJSON(c, client, 15*time.Second, opSiteReleasesList, map[string]any{
		"site_key": site.SiteKey,
	}, "SITE_RELEASES_LIST_FAILED")
}

// RollbackRelease rolls back a site's static deployment to a previous release and triggers reconcile.
func (h *CaddySitesHandler) RollbackRelease(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	var input struct {
		ReleaseID string `json:"release_id"`
	}
	if c.ShouldBindJSON(&input) != nil || strings.TrimSpace(input.ReleaseID) == "" {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	resp, agentErr := client.Do(ctx, opSiteReleasesRollback, map[string]any{
		"site_key":   site.SiteKey,
		"release_id": strings.TrimSpace(input.ReleaseID),
	})
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadGateway, "SITE_RELEASE_ROLLBACK_FAILED")
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	var out any
	if resp != nil && strings.TrimSpace(resp.Stdout) != "" {
		_ = json.Unmarshal([]byte(resp.Stdout), &out)
	}
	if out == nil {
		out = gin.H{"rolled_back": true}
	}
	c.JSON(http.StatusOK, out)
}

// QueryLogs queries access or WAF logs for a site via agentd.
func (h *CaddySitesHandler) QueryLogs(c *gin.Context) {
	site, client, ok := h.loadCaddySiteForAgent(c)
	if !ok {
		return
	}
	logType := strings.TrimSpace(c.DefaultQuery("type", "access"))
	if logType != "access" && logType != "waf" {
		authError(c, http.StatusBadRequest, "INVALID_LOG_TYPE")
		return
	}
	limit := 100
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil {
			if n < 1 {
				n = 1
			} else if n > 500 {
				n = 500
			}
			limit = n
		}
	}
	callAgentJSON(c, client, 15*time.Second, opSiteLogsQuery, map[string]any{
		"site_key":     site.SiteKey,
		"log_type":     logType,
		"status_class": strings.TrimSpace(c.Query("status")),
		"q":            strings.TrimSpace(c.Query("q")),
		"limit":        limit,
	}, "SITE_LOGS_QUERY_FAILED")
}
