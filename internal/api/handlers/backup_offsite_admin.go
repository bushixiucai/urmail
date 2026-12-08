package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// probeTimeout bounds one test-connection roundtrip.
const probeTimeout = 30 * time.Second

// testBodyLimit bounds the test-connection request body.
const testBodyLimit = 1 << 16

// BackupOffsiteAdminHandler exposes the platform-admin-configured optional
// offsite backup destination (BE-04). Credentials arrive as a JSON object,
// are immediately encrypted with the master key and persist as enc:v1:
// ciphertext; they are never returned, logged or audited.
type BackupOffsiteAdminHandler struct {
	Store   *store.Queries
	Pool    *db.Pool
	Secrets SecretsBox
	Agent   DNSAuthorityAgent
}

// offsiteDestinationInput is the request shape for PUT and test-connection.
type offsiteDestinationInput struct {
	Type         string                             `json:"type"`
	Endpoint     string                             `json:"endpoint"`
	Bucket       string                             `json:"bucket"`
	Prefix       string                             `json:"prefix"`
	Enabled      bool                               `json:"enabled"`
	AgeRecipient string                             `json:"age_recipient"`
	Credentials  *backupauto.DestinationCredentials `json:"credentials"`
}

func (i offsiteDestinationInput) toDestination() backupauto.Destination {
	return backupauto.Destination{
		Type:         i.Type,
		Endpoint:     i.Endpoint,
		Bucket:       i.Bucket,
		Prefix:       i.Prefix,
		Enabled:      i.Enabled,
		AgeRecipient: i.AgeRecipient,
	}
}

func (h *BackupOffsiteAdminHandler) loadDestination(c *gin.Context) (backupauto.Destination, bool, error) {
	q := requestStore(c, h.Store)
	row, err := q.PlatformGetSetting(c.Request.Context(), backupauto.DestinationSettingsKey)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return backupauto.Destination{}, false, nil
	}
	if err != nil {
		return backupauto.Destination{}, false, err
	}
	var destination backupauto.Destination
	if err := json.Unmarshal(row.Value, &destination); err != nil {
		return backupauto.Destination{}, false, err
	}
	return destination, true, nil
}

// Get returns the credential-free destination status. An unconfigured
// destination is an explicit disabled state, never an error.
func (h *BackupOffsiteAdminHandler) Get(c *gin.Context) {
	destination, configured, err := h.loadDestination(c)
	if err == nil && !configured {
		if envStatus, ok := envOffsiteBackupStatus(); ok {
			c.JSON(http.StatusOK, envStatus)
			return
		}
	}
	if err != nil || !configured {
		summary := map[string]bool{}
		if err != nil {
			summary = map[string]bool{"unreadable": true}
		}
		c.JSON(http.StatusOK, gin.H{"configured": err != nil, "enabled": false, "has_credentials": false, "credential_summary": summary})
		return
	}
	status := destination.StatusOf()
	status.CredentialSummary = h.credentialSummary(destination)
	c.JSON(http.StatusOK, status)
}

func envOffsiteBackupStatus() (gin.H, bool) {
	var fileValues map[string]string
	get := func(key string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		if fileValues == nil {
			if envPath := strings.TrimSpace(os.Getenv("URMAIL_ENV_FILE")); envPath != "" {
				if loaded, err := config.LoadEnvFile(envPath); err == nil {
					fileValues = loaded
				} else {
					fileValues = map[string]string{}
				}
			} else {
				fileValues = map[string]string{}
			}
		}
		return strings.TrimSpace(fileValues[key])
	}

	rawURI := get("URMAIL_BACKUP_OFFSITE_URI")
	if rawURI == "" {
		return nil, false
	}
	parsed, err := url.Parse(rawURI)
	if err != nil || strings.TrimSpace(parsed.Scheme) == "" {
		return nil, false
	}

	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	ageRecipient := get("URMAIL_BACKUP_AGE_RECIPIENT")
	s3Endpoint := get("URMAIL_BACKUP_S3_ENDPOINT")
	s3Region := get("URMAIL_BACKUP_S3_REGION")

	var (
		typ         string
		endpoint    string
		bucket      string
		prefix      = strings.TrimPrefix(strings.TrimSpace(parsed.Path), "/")
		hasCreds    bool
		credSummary = map[string]bool{}
	)

	switch scheme {
	case "s3":
		typ = "s3"
		bucket = strings.TrimSpace(parsed.Host)
		endpoint = s3Endpoint
		hasAccess := get("URMAIL_BACKUP_S3_ACCESS_KEY_ID") != "" || get("AWS_ACCESS_KEY_ID") != ""
		hasSecret := get("URMAIL_BACKUP_S3_SECRET_ACCESS_KEY") != "" || get("AWS_SECRET_ACCESS_KEY") != ""
		credSummary["access_key"] = hasAccess
		credSummary["secret_key"] = hasSecret
		hasCreds = hasAccess && hasSecret
	case "sftp":
		typ = "sftp"
		endpoint = parsed.Host
		hasUser := parsed.User != nil && parsed.User.Username() != ""
		uriPass := false
		if parsed.User != nil {
			_, uriPass = parsed.User.Password()
		}
		hasPass := uriPass || get("URMAIL_BACKUP_SFTP_PASSWORD") != ""
		hasKey := get("URMAIL_BACKUP_SFTP_PRIVATE_KEY") != "" || get("URMAIL_BACKUP_SFTP_PRIVATE_KEY_PATH") != ""
		hasHostKey := get("URMAIL_BACKUP_SFTP_HOST_KEY") != "" || get("URMAIL_BACKUP_SFTP_HOST_KEY_FINGERPRINT") != ""
		credSummary["username"] = hasUser
		credSummary["password"] = hasPass
		credSummary["private_key"] = hasKey
		credSummary["host_key_pinned"] = hasHostKey
		hasCreds = hasUser && (hasPass || hasKey)
	case "webdav", "http", "https":
		typ = "webdav"
		cleanScheme := scheme
		if cleanScheme == "webdav" {
			cleanScheme = "https"
		}
		endpoint = cleanScheme + "://" + parsed.Host
		hasUser := get("URMAIL_BACKUP_WEBDAV_USERNAME") != "" || (parsed.User != nil && parsed.User.Username() != "")
		uriPass := false
		if parsed.User != nil {
			_, uriPass = parsed.User.Password()
		}
		hasPass := uriPass || get("URMAIL_BACKUP_WEBDAV_PASSWORD") != ""
		credSummary["username"] = hasUser
		credSummary["password"] = hasPass
		hasCreds = hasUser || hasPass
	default:
		return nil, false
	}

	resp := gin.H{
		"configured":         true,
		"enabled":            true,
		"source":             "env",
		"type":               typ,
		"endpoint":           endpoint,
		"bucket":             bucket,
		"prefix":             prefix,
		"age_recipient":      ageRecipient,
		"has_credentials":    hasCreds,
		"credential_summary": credSummary,
	}
	if s3Region != "" {
		resp["region"] = s3Region
	}
	return resp, true
}

// credentialSummary decrypts the stored blob to report which credential
// kinds exist. It never exposes values; decryption failure degrades to an
// "unreadable" marker instead of leaking anything.
func (h *BackupOffsiteAdminHandler) credentialSummary(destination backupauto.Destination) map[string]bool {
	if destination.Credentials == "" {
		return map[string]bool{}
	}
	if h.Secrets == nil {
		return map[string]bool{"unreadable": true}
	}
	plain, err := h.Secrets.DecryptString(destination.Credentials)
	if err != nil {
		return map[string]bool{"unreadable": true}
	}
	var dc backupauto.DestinationCredentials
	if json.Unmarshal([]byte(plain), &dc) != nil {
		return map[string]bool{"unreadable": true}
	}
	summary := map[string]bool{}
	switch destination.Type {
	case "s3":
		summary["access_key"] = dc.S3.AccessKeyID != ""
		summary["secret_key"] = dc.S3.SecretKey != ""
	case "sftp":
		summary["username"] = dc.SFTPUser != ""
		summary["password"] = dc.SFTP.Password != ""
		summary["private_key"] = dc.SFTP.PrivateKeyPath != ""
		summary["host_key_pinned"] = dc.SFTP.HostKeyFingerprint != ""
	case "webdav":
		summary["username"] = dc.WebDAV.Username != ""
		summary["password"] = dc.WebDAV.Password != ""
	}
	return summary
}

// encryptCredentials marshals and seals the request credentials, enforcing
// the per-type completeness policy. It returns an empty string when the
// type needs no credentials.
func encryptCredentials(box SecretsBox, input offsiteDestinationInput) (string, error) {
	if input.Credentials == nil {
		return "", errors.New("credentials required")
	}
	switch input.Type {
	case "sftp":
		if input.Credentials.SFTPUser == "" || (input.Credentials.SFTP.Password == "" && input.Credentials.SFTP.PrivateKeyPath == "") || input.Credentials.SFTP.HostKeyFingerprint == "" {
			return "", errors.New("sftp requires username, authentication and a pinned host key fingerprint")
		}
	case "s3":
		if input.Credentials.S3.AccessKeyID == "" || input.Credentials.S3.SecretKey == "" {
			return "", errors.New("s3 requires access keys")
		}
	case "webdav":
		// Anonymous WebDAV stays testable for development servers.
	default:
		return "", errors.New("unknown destination type")
	}
	raw, err := json.Marshal(input.Credentials)
	if err != nil {
		return "", err
	}
	cipher, err := box.EncryptString(string(raw))
	if err != nil || !strings.HasPrefix(cipher, "enc:v1:") {
		return "", errors.New("encrypt credentials")
	}
	return cipher, nil
}

// Put validates and persists the destination. type "" clears the stored
// destination (explicit disable). When enabled is false without new
// credentials the previously stored blob is preserved so an operator can
// re-enable without re-entering secrets. The response mirrors Get: no
// credential material, only presence flags.
func (h *BackupOffsiteAdminHandler) Put(c *gin.Context) {
	if h.Secrets == nil {
		authError(c, 503, "SECRETS_UNCONFIGURED")
		return
	}
	var input offsiteDestinationInput
	if c.ShouldBindJSON(&input) != nil {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	q := requestStore(c, h.Store)
	if input.Type == "" {
		if input.Enabled || input.Endpoint != "" || input.Bucket != "" || input.Prefix != "" || input.Credentials != nil {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		if err := q.PlatformDeleteSetting(c.Request.Context(), backupauto.DestinationSettingsKey); err != nil {
			authError(c, 500, "DB_ERROR")
			return
		}
		c.JSON(http.StatusOK, gin.H{"configured": false, "enabled": false, "has_credentials": false})
		return
	}
	destination := input.toDestination()
	if err := destination.Validate(); err != nil {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	switch {
	case input.Credentials != nil:
		cipher, err := encryptCredentials(h.Secrets, input)
		if err != nil {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		destination.Credentials = cipher
	default:
		// Update without inline credentials: preserve the stored blob when
		// the destination type is unchanged; enabling without stored
		// credentials for this type would produce a broken destination.
		saved, configured, err := h.loadDestination(c)
		if err != nil {
			authError(c, 500, "DB_ERROR")
			return
		}
		if configured && saved.Type == destination.Type && saved.Credentials != "" {
			destination.Credentials = saved.Credentials
		} else if input.Enabled {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
	}
	value, err := json.Marshal(destination)
	if err != nil {
		authError(c, 500, "INTERNAL_ERROR")
		return
	}
	if err = q.PlatformUpsertSetting(c.Request.Context(), store.PlatformUpsertSettingParams{Key: backupauto.DestinationSettingsKey, Value: value}); err != nil {
		authError(c, 500, "DB_ERROR")
		return
	}
	status := destination.StatusOf()
	status.CredentialSummary = h.credentialSummary(destination)
	c.JSON(http.StatusOK, status)
}

// TestConnection runs one full upload/download/delete probe. The body is
// either the full destination (with inline credentials, for testing before
// save) or empty (test the saved destination). The response carries at most
// endpoint-level error detail; credential values never appear because the
// transport contract keeps them out of URIs and error strings.
func (h *BackupOffsiteAdminHandler) TestConnection(c *gin.Context) {
	if h.Secrets == nil {
		authError(c, 503, "SECRETS_UNCONFIGURED")
		return
	}
	var destination backupauto.Destination
	if c.Request.Body != nil && c.Request.ContentLength != 0 {
		var input offsiteDestinationInput
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, testBodyLimit))
		if err != nil || json.Unmarshal(raw, &input) != nil {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		if input.Type == "" {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		destination = input.toDestination()
		if err := destination.Validate(); err != nil {
			c.JSON(http.StatusOK, gin.H{"ok": false, "error": "invalid destination"})
			return
		}
		cipher, err := encryptCredentials(h.Secrets, input)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"ok": false, "error": "credentials required to test an unsaved destination"})
			return
		}
		destination.Credentials = cipher
	} else {
		saved, configured, err := h.loadDestination(c)
		if err != nil || !configured {
			c.JSON(http.StatusOK, gin.H{"ok": false, "error": "destination not configured"})
			return
		}
		destination = saved
	}
	if !destination.Enabled {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": "destination disabled"})
		return
	}
	transport, _, err := destination.Store(h.Secrets)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": "invalid destination or credentials"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), probeTimeout)
	defer cancel()
	if err := backupauto.Probe(ctx, transport); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type backupRunView struct {
	ID           int64      `json:"id"`
	RunUID       string     `json:"run_uid"`
	State        string     `json:"state"`
	Scope        string     `json:"scope"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	Bytes        int64      `json:"bytes"`
	DurationMs   int64      `json:"duration_ms"`
	Error        string     `json:"error"`
	ManifestName string     `json:"manifest_name"`
	OffsiteURI   string     `json:"offsite_uri"`
	OffsiteState string     `json:"offsite_state"`
}

// ListRuns returns the latest 25 backup runs from PostgreSQL.
func (h *BackupOffsiteAdminHandler) ListRuns(c *gin.Context) {
	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := store.NewCompat(tx).PlatformListBackupRuns(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	runs := make([]backupRunView, 0, len(rows))
	for _, r := range rows {
		var finishedAt *time.Time
		if r.FinishedAt != 0 {
			t := timeutil.FromMicro(r.FinishedAt).UTC()
			finishedAt = &t
		}
		runs = append(runs, backupRunView{
			ID:           r.ID,
			RunUID:       r.RunUid,
			State:        r.State,
			Scope:        r.Scope,
			StartedAt:    timeutil.FromMicro(r.StartedAt).UTC(),
			FinishedAt:   finishedAt,
			Bytes:        r.Bytes,
			DurationMs:   r.DurationMs,
			Error:        r.Error,
			ManifestName: r.ManifestName,
			OffsiteURI:   r.OffsiteUri,
			OffsiteState: r.OffsiteState,
		})
	}
	pp := parsePageParams(c, 25)
	paged, total := slicePage(runs, pp.Page, pp.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"runs":      paged,
		"total":     total,
		"page":      pp.Page,
		"page_size": pp.PageSize,
	})
}

// TriggerBackup queues an independent complete backup via urmaild-agent's
// allowlisted backup.local.create operation.
func (h *BackupOffsiteAdminHandler) TriggerBackup(c *gin.Context) {
	if h.Agent == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "AGENT_UNAVAILABLE"}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), probeTimeout)
	defer cancel()
	resp, err := h.Agent.Do(ctx, agentd.OpBackupLocalCreate, struct{}{})
	if err != nil || resp == nil || !resp.OK {
		msg := "backup trigger failed"
		if err != nil {
			msg = err.Error()
		} else if resp != nil && resp.Error != nil && resp.Error.Message != "" {
			msg = resp.Error.Message
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "BACKUP_TRIGGER_FAILED", "message": msg}})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"status":  "queued",
		"message": resp.Stdout,
	})
}
