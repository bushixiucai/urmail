package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Typed read-only telemetry operations accept no caller-controlled paths.
const (
	OpMailLogRead             = "mail.log.read"
	OpPostfixQueue            = "postfix.queue.read"
	maxTelemetryBytes         = 256 << 10
	composeMailLogPath        = "/var/log/urmail/mail.log"
	composeMailLogRotatedPath = "/var/log/urmail/mail.log.1"
	hostMailLogPath           = "/var/log/mail.log"
	hostMailLogRotatedPath    = "/var/log/mail.log.1"
	mailLogMaxBytes           = 50 << 20 // 50 MiB
)

// MailLogReadParams selects a bounded cursor, never a caller-controlled path.
type MailLogReadParams struct {
	Identity string `json:"identity"`
	Offset   int64  `json:"offset"`
}

// MailLogBatch is a complete-line tail read from one stable source generation.
type MailLogBatch struct {
	Identity      string    `json:"identity"`
	StartOffset   int64     `json:"start_offset"`
	EndOffset     int64     `json:"end_offset"`
	Data          string    `json:"data"`
	Reset         bool      `json:"reset"`
	GapReason     string    `json:"gap_reason,omitempty"`
	MoreAvailable bool      `json:"more_available"`
	ObservedAt    time.Time `json:"observed_at"`
}

func decodeTelemetryParams(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: invalid telemetry parameters", ErrRejected)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing telemetry parameters", ErrRejected)
	}
	return nil
}

func selectMailLogPaths() (current, rotated string, isCompose bool) {
	if strings.TrimSpace(os.Getenv("URMAIL_RENDERED_CONFIG_DIR")) != "" {
		return composeMailLogPath, composeMailLogRotatedPath, true
	}
	if _, err := os.Lstat(composeMailLogPath); err == nil {
		return composeMailLogPath, composeMailLogRotatedPath, true
	}
	return hostMailLogPath, hostMailLogRotatedPath, false
}

func composeRenderDir() string {
	dir := strings.TrimSpace(os.Getenv("URMAIL_RENDERED_CONFIG_DIR"))
	if dir == "" {
		return "/srv/urmail/config"
	}
	cleaned := filepath.Clean(dir)
	if !filepath.IsAbs(cleaned) || cleaned == "/" {
		return "/srv/urmail/config"
	}
	return cleaned
}

func reopenComposeMailLogs() {
	renderDir := composeRenderDir()
	dovecotConf := filepath.Join(renderDir, "dovecot", "dovecot.conf")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/doveadm", "-c", dovecotConf, "log", "reopen").Run(); err != nil { // #nosec G204 -- fixed doveadm binary and validated config root.
		slog.Warn("failed to reopen dovecot logs after rotation", "error", err)
	}

	stampPath := filepath.Join(renderDir, "postfix", ".reload-stamp")
	if info, err := os.Stat(filepath.Dir(stampPath)); err == nil && info.IsDir() {
		stamp := []byte(fmt.Sprintf("log-rotate %s\n", time.Now().UTC().Format(time.RFC3339Nano)))
		if err := os.WriteFile(stampPath, stamp, 0o644); err != nil {
			slog.Warn("failed to write postfix reload stamp after log rotation", "path", stampPath, "error", err)
		}
	}
}

func rotateMailLogIfNeeded(current, rotated string, maxBytes int64, reopen func()) (bool, error) {
	if maxBytes <= 0 {
		return false, nil
	}
	info, err := os.Lstat(current)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("mail log is not a regular file")
	}
	if info.Size() <= maxBytes {
		return false, nil
	}
	if err := os.Rename(current, rotated); err != nil {
		return false, err
	}
	// Recreate the shared log file with mode 0660 and group urmail-mail so
	// postfix/dovecot can continue writing without world-writable permissions.
	f, err := os.OpenFile(current, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o660) // #nosec G304 -- private helper; caller supplies fixed log path; O_NOFOLLOW rejects symlinks.
	if err == nil {
		_ = f.Close()
		_ = os.Chmod(current, 0o660)
		if grp, grpErr := user.LookupGroup("urmail-mail"); grpErr == nil {
			if gid, convErr := strconv.Atoi(grp.Gid); convErr == nil {
				_ = os.Chown(current, -1, gid)
			}
		}
	} else if !os.IsExist(err) {
		return true, err
	}
	if reopen != nil {
		reopen()
	}
	return true, nil
}

// ReadMailLog exposes only the primary mail log and its first renamed
// rotation. Missing generations produce a gap instead of a healthy empty log.
func ReadMailLog(raw json.RawMessage) (string, string, error) {
	var params MailLogReadParams
	if err := decodeTelemetryParams(raw, &params); err != nil {
		return "", "", err
	}
	if params.Offset < 0 || len(params.Identity) > 160 {
		return "", "", fmt.Errorf("%w: invalid log cursor", ErrRejected)
	}
	current, rotated, isCompose := selectMailLogPaths()
	batch, err := readMailLogFiles(current, rotated, params)
	if err != nil {
		return "", "", err
	}
	if isCompose {
		_, _ = rotateMailLogIfNeeded(current, rotated, mailLogMaxBytes, reopenComposeMailLogs)
	}
	encoded, err := json.Marshal(batch)
	return string(encoded), "", err
}

func logFileIdentity(file *os.File) (string, int64, error) {
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("mail log is not a regular file")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", 0, errors.New("mail log identity unavailable")
	}
	// The first complete line remains stable on append, and differentiates an
	// inode reused after rotation. Empty logs are not checkpointed by readers.
	head := make([]byte, 1024)
	n, readErr := file.ReadAt(head, 0)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return "", 0, readErr
	}
	head = head[:n]
	if len(head) == 0 {
		return "", info.Size(), errors.New("mail log has no complete first line yet")
	}
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		head = head[:i+1]
	} else if n < 1024 {
		return "", info.Size(), errors.New("mail log has no complete first line yet")
	}
	digest := sha256.Sum256(head)
	return fmt.Sprintf("%d:%d:%s", stat.Dev, stat.Ino, hex.EncodeToString(digest[:16])), info.Size(), nil
}

func readMailLogFiles(current, rotated string, p MailLogReadParams) (MailLogBatch, error) {
	batch := MailLogBatch{ObservedAt: time.Now().UTC()}
	// The production caller supplies only these two fixed paths. O_NOFOLLOW
	// rejects replaced log symlinks even if a log directory is misconfigured.
	file, err := os.OpenFile(current, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- private helper; production supplies a fixed log path only; O_NOFOLLOW rejects symlinks.
	if err != nil {
		return batch, fmt.Errorf("read fixed mail log: %w", err)
	}
	defer func() { _ = file.Close() }()
	identity, size, identityErr := logFileIdentity(file)
	start := p.Offset
	readingRotation := false
	if identityErr != nil || (p.Identity != "" && p.Identity != identity) {
		if p.Identity != "" {
			old, openErr := os.OpenFile(rotated, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- private helper; production supplies the fixed first rotation only; O_NOFOLLOW rejects symlinks.
			if openErr == nil {
				oldIdentity, oldSize, oldIDErr := logFileIdentity(old)
				if oldIDErr == nil && oldIdentity == p.Identity && p.Offset < oldSize {
					_ = file.Close()
					file = old
					readingRotation = true
					identity = oldIdentity
					size = oldSize
					identityErr = nil
					defer func() { _ = old.Close() }()
				} else {
					_ = old.Close()
					if identityErr == nil {
						start = 0
						batch.Reset = true
						if oldIDErr != nil || oldIdentity != p.Identity {
							batch.GapReason = "rotation_generation_missing"
						}
					}
				}
			} else if identityErr == nil {
				start = 0
				batch.Reset = true
				batch.GapReason = "rotation_generation_missing"
			}
		}
		if identityErr != nil {
			return batch, identityErr
		}
	} else if p.Identity == "" {
		start = 0
		batch.Reset = true
	}
	if start > size {
		start = 0
		batch.Reset = true
		batch.GapReason = "source_truncated"
	}
	if _, err = file.Seek(start, io.SeekStart); err != nil {
		return batch, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxTelemetryBytes+1))
	if err != nil {
		return batch, err
	}
	if len(raw) > maxTelemetryBytes {
		raw = raw[:maxTelemetryBytes]
	}
	complete := bytes.LastIndexByte(raw, '\n') + 1
	if complete == 0 && len(raw) == maxTelemetryBytes {
		return batch, errors.New("mail log line exceeds bounded batch; collection gap requires operator review")
	}
	if readingRotation && complete == 0 && len(raw) != 0 {
		return batch, errors.New("rotated mail log has an incomplete final line; operator review required")
	}
	batch.Identity = identity
	batch.StartOffset = start
	batch.EndOffset = start + int64(complete)
	batch.Data = string(raw[:complete])
	batch.MoreAvailable = batch.EndOffset < size
	return batch, nil
}

// QueueEntry contains only queue envelope metadata, never message bodies.
type QueueEntry struct {
	QueueID     string           `json:"queue_id"`
	QueueName   string           `json:"queue_name"`
	ArrivalTime int64            `json:"arrival_time"`
	MessageSize int64            `json:"message_size"`
	Sender      string           `json:"sender"`
	Recipients  []QueueRecipient `json:"recipients"`
}

// QueueRecipient is a queued envelope recipient and its last delay reason.
type QueueRecipient struct {
	Address     string `json:"address"`
	DelayReason string `json:"delay_reason,omitempty"`
}

// QueueSnapshot distinguishes a successful bounded observation from failure.
type QueueSnapshot struct {
	Entries    []QueueEntry `json:"entries"`
	Truncated  bool         `json:"truncated"`
	ObservedAt time.Time    `json:"observed_at"`
}

type boundedTelemetryOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedTelemetryOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxTelemetryBytes {
		b.overflow = true
		return 0, errors.New("telemetry output exceeds limit")
	}
	return b.Buffer.Write(p)
}

func postfixConfigArgs() []string {
	if _, err := os.Stat("/srv/urmail/config/postfix/main.cf"); err == nil {
		return []string{"-c", "/srv/urmail/config/postfix"}
	}
	return nil
}

// ReadPostfixQueue runs one fixed read-only command with no supplied argv.
func ReadPostfixQueue(raw json.RawMessage) (string, string, error) {
	var p struct{}
	if err := decodeTelemetryParams(raw, &p); err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := append(postfixConfigArgs(), "-j")
	command := exec.CommandContext(ctx, "/usr/sbin/postqueue", args...) // #nosec G204 -- fixed binary and static config path.
	var output boundedTelemetryOutput
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return "", "", fmt.Errorf("%w: fixed queue snapshot unavailable", ErrFailed)
	}
	if output.overflow {
		return "", "", fmt.Errorf("%w: queue output too large", ErrFailed)
	}
	snapshot, err := parseQueueSnapshot(output.Bytes())
	if err != nil {
		return "", "", fmt.Errorf("%w: invalid queue snapshot", ErrFailed)
	}
	encoded, err := json.Marshal(snapshot)
	return string(encoded), "", err
}

// OpPostfixQueueFlush and OpPostfixQueueDelete are whitelisted queue control ops.
const (
	OpPostfixQueueFlush  = "mail.queue.flush"
	OpPostfixQueueDelete = "mail.queue.delete"
)

var queueIDPattern = regexp.MustCompile(`^[A-Za-z0-9]{4,64}$`)

// QueueActionParams carries an optional or required Postfix queue ID.
type QueueActionParams struct {
	QueueID string `json:"queue_id"`
}

func validateQueueID(raw string, required bool) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		if required {
			return "", fmt.Errorf("%w: queue_id is required", ErrRejected)
		}
		return "", nil
	}
	if strings.EqualFold(id, "ALL") || !queueIDPattern.MatchString(id) {
		return "", fmt.Errorf("%w: invalid queue_id %q", ErrRejected, raw)
	}
	return id, nil
}

// FlushPostfixQueue triggers delivery for one queue entry or the entire queue.
func FlushPostfixQueue(raw json.RawMessage) (string, string, error) {
	var p QueueActionParams
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := decodeTelemetryParams(raw, &p); err != nil {
			return "", "", err
		}
	}
	id, err := validateQueueID(p.QueueID, false)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var args []string
	args = append(args, postfixConfigArgs()...)
	if id == "" {
		args = append(args, "-f")
	} else {
		args = append(args, "-i", id)
	}
	command := exec.CommandContext(ctx, "/usr/sbin/postqueue", args...) // #nosec G204 -- id validated by strict alphanumeric whitelist.
	output, err := command.CombinedOutput()
	if err != nil {
		return "", string(output), fmt.Errorf("%w: postqueue flush failed: %w", ErrFailed, err)
	}
	return "flushed", string(output), nil
}

// DeletePostfixQueueEntry removes a single validated queue entry via postsuper -d.
func DeletePostfixQueueEntry(raw json.RawMessage) (string, string, error) {
	var p QueueActionParams
	if err := decodeTelemetryParams(raw, &p); err != nil {
		return "", "", err
	}
	id, err := validateQueueID(p.QueueID, true)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := append(postfixConfigArgs(), "-d", id)
	command := exec.CommandContext(ctx, "/usr/sbin/postsuper", args...) // #nosec G204 -- id validated by strict alphanumeric whitelist; ALL explicitly rejected.
	output, err := command.CombinedOutput()
	if err != nil {
		return "", string(output), fmt.Errorf("%w: postsuper delete failed: %w", ErrFailed, err)
	}
	return "deleted", string(output), nil
}

func parseQueueSnapshot(raw []byte) (QueueSnapshot, error) {
	snapshot := QueueSnapshot{Entries: []QueueEntry{}, ObservedAt: time.Now().UTC()}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		var entry QueueEntry
		err := decoder.Decode(&entry)
		if errors.Is(err, io.EOF) {
			return snapshot, nil
		}
		if err != nil {
			return snapshot, err
		}
		if entry.QueueID == "" || len(entry.QueueID) > 128 || strings.ContainsAny(entry.QueueID, "/\\\r\n\x00") || entry.ArrivalTime < 0 || entry.MessageSize < 0 {
			return snapshot, errors.New("invalid queue envelope")
		}
		if len(snapshot.Entries) >= 1000 {
			snapshot.Truncated = true
			return snapshot, nil
		}
		snapshot.Entries = append(snapshot.Entries, entry)
	}
}
