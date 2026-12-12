package pipeline

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 归档导出状态。
const (
	ExportQueued    = "queued"
	ExportRunning   = "running"
	ExportSucceeded = "succeeded"
	ExportFailed    = "failed"
	ExportCanceled  = "canceled"
	ExportExpired   = "expired"
)

const (
	maxActiveExportsPerTenant = 3
	maxExportFetchBytes       = 512 << 20
	exportLease               = 5 * time.Minute
	exportMaxAttempts         = 2
)

// ExportRequest 是租户管理员发起的导出申请。
type ExportRequest struct {
	PluginID           string     `json:"plugin_id"`
	Target             string     `json:"target"`
	Format             string     `json:"format"`
	MailboxIDs         []int64    `json:"mailbox_ids"`
	Folder             string     `json:"folder"`
	From               *time.Time `json:"from,omitempty"`
	To                 *time.Time `json:"to,omitempty"`
	IncludeAttachments bool       `json:"include_attachments"`
	MaxMessages        int        `json:"max_messages"`
}

// Export 是 integration.archive_exports 的一行（不含产物字节）。
type Export struct {
	ID                 int64      `json:"id"`
	PluginID           string     `json:"plugin_id"`
	Target             string     `json:"target"`
	Format             string     `json:"format"`
	RequestedBy        string     `json:"requested_by"`
	MailboxIDs         []int64    `json:"mailbox_ids"`
	Folder             string     `json:"folder"`
	From               *time.Time `json:"from,omitempty"`
	To                 *time.Time `json:"to,omitempty"`
	IncludeAttachments bool       `json:"include_attachments"`
	MaxMessages        int        `json:"max_messages"`
	Status             string     `json:"status"`
	MessageCount       int        `json:"message_count"`
	ArtifactName       string     `json:"artifact_name,omitempty"`
	ArtifactSize       int64      `json:"artifact_size,omitempty"`
	Reference          string     `json:"reference,omitempty"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	ErrorCode          string     `json:"error_code,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`

	TenantID int64 `json:"-"`
}

const exportCols = `id, tenant_id, plugin_id, target, format, requested_by, mailbox_ids, folder, date_from, date_to,
	include_attachments, max_messages, status, message_count, COALESCE(artifact_name,''), COALESCE(artifact_size,0),
	COALESCE(reference,''), expires_at, COALESCE(error_code,''), created_at, finished_at`

func scanExport(row pgx.Row) (Export, error) {
	var e Export
	err := row.Scan(&e.ID, &e.TenantID, &e.PluginID, &e.Target, &e.Format, &e.RequestedBy, &e.MailboxIDs, &e.Folder, &e.From, &e.To,
		&e.IncludeAttachments, &e.MaxMessages, &e.Status, &e.MessageCount, &e.ArtifactName, &e.ArtifactSize,
		&e.Reference, &e.ExpiresAt, &e.ErrorCode, &e.CreatedAt, &e.FinishedAt)
	return e, err
}

// authorizeExport verifies that the requesting admin (if AdminAuthz is wired),
// the app's archive.export stage, its current manifest declaration, and (when
// IncludeAttachments is requested) its attachment:scan_content scope and
// content_granted flag are all currently authorized.
func (s *Service) authorizeExport(ctx context.Context, e Export) (Grant, error) {
	if s.AdminAuthz != nil {
		if err := s.AdminAuthz(ctx, e.RequestedBy); err != nil {
			return Grant{}, err
		}
	}
	g, err := s.Auth.App(ctx, e.PluginID, StageArchiveExport)
	if err != nil {
		return Grant{}, err
	}
	raw, ok := Declarations(g.Record.Manifest, plugingo.ProviderArchiveExport)[e.Target]
	if !ok {
		return Grant{}, fmt.Errorf("%w: export target is no longer declared", ErrNotAuthorized)
	}
	var decl struct {
		Formats            []string `json:"formats"`
		IncludeAttachments bool     `json:"include_attachments"`
	}
	_ = json.Unmarshal(raw, &decl)
	if !slices.Contains(decl.Formats, e.Format) {
		return Grant{}, fmt.Errorf("%w: export format is no longer declared", ErrNotAuthorized)
	}
	if e.IncludeAttachments && (!decl.IncludeAttachments || !g.Settings.ContentGranted ||
		!slices.Contains(g.Record.ApprovedScopes, contracts.ScopeAttachmentContent)) {
		return Grant{}, fmt.Errorf("%w: attachment content is not granted to this app", ErrNotAuthorized)
	}
	return g, nil
}

// CreateExport 校验并创建导出作业。授权要点：
//   - 阶段由超级管理员按应用启用、scope 已批准（Authorizer.App）；
//   - 发起人具备 archive:content + 全域范围 + Step-Up，requestedBy 写入作业与审计；
//   - target / format 必须是应用声明过的；
//   - 邮箱必须全部属于本租户且应用对其已启用，任何一个不满足整个申请被拒绝（不做部分导出）；
//   - 附件字节只有在应用声明 include_attachments 且管理员授予 content_granted 时才会包含。
func (s *Service) CreateExport(ctx context.Context, tenantID int64, requestedBy string, req ExportRequest) (Export, error) {
	if tenantID <= 0 || strings.TrimSpace(requestedBy) == "" {
		return Export{}, ErrInvalid
	}
	if s.AdminAuthz != nil {
		if err := s.AdminAuthz(ctx, requestedBy); err != nil {
			return Export{}, err
		}
	}
	g, err := s.Auth.App(ctx, req.PluginID, StageArchiveExport)
	if err != nil {
		return Export{}, err
	}
	raw, ok := Declarations(g.Record.Manifest, plugingo.ProviderArchiveExport)[req.Target]
	if !ok {
		return Export{}, invalid("unknown export target")
	}
	var decl struct {
		Formats            []string `json:"formats"`
		IncludeAttachments bool     `json:"include_attachments"`
	}
	_ = json.Unmarshal(raw, &decl)
	if !slices.Contains(decl.Formats, req.Format) {
		return Export{}, invalid("unsupported format for this target")
	}
	if req.IncludeAttachments && (!decl.IncludeAttachments || !g.Settings.ContentGranted ||
		!slices.Contains(g.Record.ApprovedScopes, contracts.ScopeAttachmentContent)) {
		return Export{}, fmt.Errorf("%w: attachment content is not granted to this app", ErrNotAuthorized)
	}
	ids := slices.Clone(req.MailboxIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) < 1 || len(ids) > MaxExportMailboxes || slices.ContainsFunc(ids, func(id int64) bool { return id <= 0 }) {
		return Export{}, invalid("choose 1-%d mailboxes", MaxExportMailboxes)
	}
	if req.MaxMessages == 0 {
		req.MaxMessages = 10000
	}
	if req.MaxMessages < 1 || req.MaxMessages > MaxExportMessages {
		return Export{}, invalid("max_messages must be between 1 and %d", MaxExportMessages)
	}
	if req.From != nil && req.To != nil && req.To.Before(*req.From) {
		return Export{}, invalid("to must not be before from")
	}
	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		folder = "INBOX"
	}
	if len(folder) > 128 || strings.ContainsAny(folder, "\x00\r\n") {
		return Export{}, invalid("invalid folder")
	}
	var out Export
	err = tenantTx(ctx, s.Pool, tenantID, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.mailboxes WHERE tenant_id=$1 AND id = ANY($2) AND status='active'`,
			tenantID, ids).Scan(&n); err != nil {
			return err
		}
		if n != len(ids) {
			return ErrNotFound
		}
		for _, id := range ids {
			if err := s.Auth.Mailbox(ctx, g, tenantID, id); err != nil {
				return fmt.Errorf("%w: app is not enabled for every selected mailbox", ErrNotAuthorized)
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM integration.archive_exports WHERE tenant_id=$1 AND status IN ('queued','running')`,
			tenantID).Scan(&n); err != nil {
			return err
		}
		if n >= maxActiveExportsPerTenant {
			return fmt.Errorf("%w: too many active exports", ErrQuota)
		}
		var err error
		out, err = scanExport(tx.QueryRow(ctx, `INSERT INTO integration.archive_exports
			(tenant_id, plugin_id, target, format, requested_by, mailbox_ids, folder, date_from, date_to, include_attachments, max_messages)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+exportCols,
			tenantID, req.PluginID, req.Target, req.Format, truncateBytes(requestedBy, 255), ids, folder, req.From, req.To, req.IncludeAttachments, req.MaxMessages))
		return err
	})
	return out, err
}

// ListExports 返回租户的导出作业（最近的在前）。
func (s *Service) ListExports(ctx context.Context, tenantID int64) ([]Export, error) {
	out := []Export{}
	err := tenantTx(ctx, s.Pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+exportCols+` FROM integration.archive_exports WHERE tenant_id=$1 ORDER BY id DESC LIMIT 100`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanExport(rows)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// CancelExport 取消排队中 / 运行中的导出，并清掉已有产物。
func (s *Service) CancelExport(ctx context.Context, tenantID, id int64) error {
	return tenantTx(ctx, s.Pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.archive_exports
			SET status='canceled', artifact=NULL, lease_until=NULL, finished_at=now(), updated_at=now()
			WHERE id=$1 AND tenant_id=$2 AND status IN ('queued','running','succeeded')`, id, tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// Download 返回导出产物。只有本租户、成功且未过期的导出可下载；过期产物不可恢复。
func (s *Service) Download(ctx context.Context, tenantID, id int64) (name string, data []byte, err error) {
	err = tenantTx(ctx, s.Pool, tenantID, func(tx pgx.Tx) error {
		qerr := tx.QueryRow(ctx, `SELECT COALESCE(artifact_name,'export.bin'), artifact FROM integration.archive_exports
			WHERE id=$1 AND tenant_id=$2 AND status='succeeded' AND artifact IS NOT NULL AND expires_at > now()`, id, tenantID).Scan(&name, &data)
		if errors.Is(qerr, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return qerr
	})
	return name, data, err
}

// ExportRunner 认领并执行导出作业（多实例并行安全）。
type ExportRunner struct {
	S    *Service
	Poll time.Duration
	// Paused 返回 true 时本轮不调度。
	Paused func() bool
}

// Run 循环执行直到 ctx 结束。
func (r *ExportRunner) Run(ctx context.Context) {
	poll := r.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if r.Paused != nil && r.Paused() {
			continue
		}
		_ = r.S.expireExports(ctx)
		_, _ = r.RunOnce(ctx)
	}
}

func (s *Service) expireExports(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `UPDATE integration.archive_exports SET artifact=NULL, status='expired', updated_at=now()
		WHERE status='succeeded' AND expires_at < now()`)
	return err
}

// RunOnce 认领并执行一个导出；没有到期作业时返回 false。
func (r *ExportRunner) RunOnce(ctx context.Context) (bool, error) {
	s := r.S
	var (
		e       Export
		attempt int
	)
	row := s.Pool.QueryRow(ctx, `
		WITH due AS (
			SELECT id FROM integration.archive_exports
			WHERE status='queued' OR (status='running' AND lease_until < now())
			ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
		UPDATE integration.archive_exports x SET status='running', attempt=x.attempt+1,
			lease_until=now()+make_interval(secs => $1), updated_at=now()
		FROM due WHERE x.id=due.id
		RETURNING x.id, x.tenant_id, x.plugin_id, x.target, x.format, x.requested_by, x.mailbox_ids, x.folder, x.date_from, x.date_to,
			x.include_attachments, x.max_messages, x.status, x.message_count, COALESCE(x.artifact_name,''), COALESCE(x.artifact_size,0),
			COALESCE(x.reference,''), x.expires_at, COALESCE(x.error_code,''), x.created_at, x.finished_at, x.attempt`, exportLease.Seconds())
	err := row.Scan(&e.ID, &e.TenantID, &e.PluginID, &e.Target, &e.Format, &e.RequestedBy, &e.MailboxIDs, &e.Folder, &e.From, &e.To,
		&e.IncludeAttachments, &e.MaxMessages, &e.Status, &e.MessageCount, &e.ArtifactName, &e.ArtifactSize,
		&e.Reference, &e.ExpiresAt, &e.ErrorCode, &e.CreatedAt, &e.FinishedAt, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if attempt > exportMaxAttempts {
		return true, s.finishExport(ctx, e, "failed", "lease_expired", nil, "")
	}
	art, ref, count, runErr := s.runExport(ctx, e)
	e.MessageCount = count
	if runErr != nil {
		code := CodeAppError
		var te *TaskError
		switch {
		case errors.As(runErr, &te):
			code = te.Code
		case errors.Is(runErr, ErrNotAuthorized):
			code = CodeNotAuthorized
		case errors.Is(runErr, ErrQuota):
			code = "too_large"
		}
		s.logger().Warn("pipeline archive export failed", zap.Int64("export_id", e.ID), zap.String("plugin_id", e.PluginID), zap.String("code", code))
		return true, s.finishExport(ctx, e, "failed", code, nil, "")
	}
	return true, s.finishExport(ctx, e, "succeeded", "", art, ref)
}

type exportArtifact struct {
	name, contentType string
	data              []byte
}

func (s *Service) finishExport(ctx context.Context, e Export, status, code string, art *exportArtifact, ref string) error {
	var (
		name, ctype *string
		size        *int64
		data        []byte
		expires     *time.Time
	)
	if status == "succeeded" {
		exp := s.now().Add(ExportTTL)
		expires = &exp
		if art != nil {
			name, ctype, data = &art.name, &art.contentType, art.data
			n := int64(len(art.data))
			size = &n
		}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE integration.archive_exports
		SET status=$2, error_code=NULLIF($3,''), message_count=$4, artifact_name=$5, artifact_type=$6, artifact_size=$7, artifact=$8,
			reference=NULLIF($9,''), expires_at=$10, lease_until=NULL, finished_at=now(), updated_at=now()
		WHERE id=$1 AND status='running'`, e.ID, status, code, e.MessageCount, name, ctype, size, data, ref, expires)
	return err
}

// runExport 读取邮件、分批交给应用，最后让应用给出产物。每一批前都重新复核授权：
// 导出期间撤销批准 / 关闭阶段 / 收回邮箱启用，立刻中止，已交出的批次之外不再泄露任何内容。
func (s *Service) runExport(ctx context.Context, e Export) (*exportArtifact, string, int, error) {
	if s.Mail == nil {
		return nil, "", 0, &TaskError{Code: CodeMailAccess, Err: errors.New("mail access is not configured")}
	}
	emails, err := s.exportMailboxes(ctx, e)
	if err != nil {
		return nil, "", 0, err
	}
	var (
		seq     int
		count   int
		fetched int64
	)
	call := func(mailboxID int64, op string, items []plugingo.ArchiveItem) (json.RawMessage, error) {
		g, err := s.authorizeExport(ctx, e)
		if err != nil {
			return nil, err
		}
		if err := s.Auth.Mailbox(ctx, g, e.TenantID, mailboxID); err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(plugingo.ArchiveExportRequest{ExportID: e.ID, Target: e.Target, Format: e.Format, Sequence: seq, Items: items})
		seq++
		return s.callProvider(ctx, e.PluginID, g.Settings.TimeoutMS, plugingo.ProviderRequest{
			Contract: plugingo.ProviderArchiveExport, ID: e.Target, Operation: op, MailboxID: mailboxID, Payload: payload,
		})
	}
	// Re-verify export authorization before opening any mailbox (covers jobs
	// whose attachment/content/admin authorization was revoked while queued).
	if _, err := s.authorizeExport(ctx, e); err != nil {
		return nil, "", 0, err
	}
	for _, mailboxID := range e.MailboxIDs {
		if count >= e.MaxMessages {
			break
		}
		g, err := s.authorizeExport(ctx, e)
		if err != nil {
			return nil, "", count, err
		}
		if err := s.Auth.Mailbox(ctx, g, e.TenantID, mailboxID); err != nil {
			return nil, "", count, err
		}
		sess, err := s.Mail.Open(ctx, e.TenantID, mailboxID, emails[mailboxID])
		if err != nil {
			return nil, "", count, &TaskError{Code: CodeMailAccess, Err: err}
		}
		uids, validity, err := sess.ListUIDs(ctx, e.Folder, e.From, e.To, e.MaxMessages-count)
		if err != nil {
			_ = sess.Close()
			return nil, "", count, &TaskError{Code: CodeMailAccess, Err: err}
		}
		var (
			batch      []plugingo.ArchiveItem
			batchBytes int64
		)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			_, err := call(mailboxID, plugingo.ArchiveOpBatch, batch)
			batch, batchBytes = nil, 0
			return err
		}
		for _, uid := range uids {
			if len(batch) == 0 {
				// Re-verify manifest, scope, content_granted, and admin authz
				// before fetching the next batch (prevents reading attachments
				// after cross-batch revocation).
				bg, berr := s.authorizeExport(ctx, e)
				if berr != nil {
					_ = sess.Close()
					return nil, "", count, berr
				}
				if berr := s.Auth.Mailbox(ctx, bg, e.TenantID, mailboxID); berr != nil {
					_ = sess.Close()
					return nil, "", count, berr
				}
			}
			item, err := sess.Fetch(ctx, e.Folder, uid, validity, e.IncludeAttachments)
			if err != nil {
				if errors.Is(err, ErrMailIdentityChanged) {
					break
				}
				_ = sess.Close()
				return nil, "", count, &TaskError{Code: CodeMailAccess, Err: err}
			}
			item.MailboxID = mailboxID
			batch = append(batch, item)
			count++
			batchBytes += item.Size
			fetched += item.Size
			if fetched > maxExportFetchBytes {
				_ = sess.Close()
				return nil, "", count, fmt.Errorf("%w: export exceeds the size limit", ErrQuota)
			}
			if len(batch) >= ExportBatchMessages || batchBytes >= ExportBatchBytes {
				if err := flush(); err != nil {
					_ = sess.Close()
					return nil, "", count, err
				}
			}
		}
		err = flush()
		_ = sess.Close()
		if err != nil {
			return nil, "", count, err
		}
	}
	data, err := call(e.MailboxIDs[0], plugingo.ArchiveOpFinish, nil)
	if err != nil {
		return nil, "", count, err
	}
	var res plugingo.ArchiveExportResult
	if len(data) > 0 && json.Unmarshal(data, &res) != nil {
		return nil, "", count, &TaskError{Code: CodeInvalid, Permanent: true}
	}
	if res.Download != nil {
		raw, err := base64.StdEncoding.DecodeString(res.Download.ContentBase64)
		if err != nil || len(raw) > MaxExportBytes {
			return nil, "", count, fmt.Errorf("%w: artifact is invalid or too large", ErrQuota)
		}
		return &exportArtifact{name: exportFilename(res.Download.Filename, e), contentType: "application/octet-stream", data: raw}, "", count, nil
	}
	return nil, truncateBytes(strings.TrimSpace(res.Reference), 512), count, nil
}

func exportFilename(name string, e Export) string {
	name = SafeFilename(strings.TrimSpace(name))
	if name == "" || strings.HasPrefix(name, ".") {
		name = fmt.Sprintf("export-%d.%s", e.ID, "bin")
	}
	return name
}

func (s *Service) exportMailboxes(ctx context.Context, e Export) (map[int64]string, error) {
	out := map[int64]string{}
	err := tenantTx(ctx, s.Pool, e.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, address FROM public.mailboxes WHERE tenant_id=$1 AND id = ANY($2) AND status='active'`, e.TenantID, e.MailboxIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var addr string
			if err := rows.Scan(&id, &addr); err != nil {
				return err
			}
			out[id] = addr
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if len(out) != len(e.MailboxIDs) {
		return nil, ErrNotFound
	}
	return out, nil
}

// ExportTarget 是控制台发起导出时可选择的「应用 + 目标 + 格式」。
type ExportTarget struct {
	PluginID           string   `json:"plugin_id"`
	PluginName         string   `json:"plugin_name"`
	Target             string   `json:"target"`
	LabelKey           string   `json:"label_key"`
	Formats            []string `json:"formats"`
	IncludeAttachments bool     `json:"include_attachments"`
	// ContentGranted 为 true 时才能选择包含附件字节（需要管理员授予 + scope 已批准）。
	ContentGranted bool `json:"content_granted"`
}

// ExportTargets 列出当前可用（应用已启用、阶段已启用、scope 已批准）的导出目标。
func (s *Service) ExportTargets(ctx context.Context) ([]ExportTarget, error) {
	all, err := s.Settings.ListWithStage(ctx, StageArchiveExport)
	if err != nil {
		return nil, err
	}
	out := []ExportTarget{}
	for _, st := range all {
		g, err := s.Auth.App(ctx, st.PluginID, StageArchiveExport)
		if err != nil {
			continue
		}
		decls := Declarations(g.Record.Manifest, plugingo.ProviderArchiveExport)
		ids := make([]string, 0, len(decls))
		for id := range decls {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			var d struct {
				LabelKey           string   `json:"label_key"`
				Formats            []string `json:"formats"`
				IncludeAttachments bool     `json:"include_attachments"`
			}
			if json.Unmarshal(decls[id], &d) != nil {
				continue
			}
			name := g.Record.Manifest.Name
			if name == "" {
				name = g.Record.ID
			}
			out = append(out, ExportTarget{
				PluginID: g.Record.ID, PluginName: name, Target: id, LabelKey: d.LabelKey, Formats: d.Formats,
				IncludeAttachments: d.IncludeAttachments,
				ContentGranted:     g.Settings.ContentGranted && slices.Contains(g.Record.ApprovedScopes, contracts.ScopeAttachmentContent),
			})
		}
	}
	return out, nil
}
