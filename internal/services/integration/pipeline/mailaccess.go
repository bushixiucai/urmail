package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/webmail"
)

// MailSession 是管线访问某个邮箱的最小能力集合。生产实现经 IMAP master 登录；测试用内存假实现。
// 所有方法都绑定 (folder, uid, uidValidity)：UIDVALIDITY 变化即邮件身份失效，操作被拒绝而不是落到别的邮件上。
type MailSession interface {
	// Snippet 返回正文摘要（纯文本，已截断）。
	Snippet(ctx context.Context, folder string, uid, validity uint32) (string, error)
	// Attachments 返回附件元数据与 SHA256；withContent 为 true 时才带内容；超过 maxBytes 的附件不下载（SHA256 为空）。
	Attachments(ctx context.Context, folder string, uid, validity uint32, maxBytes int64, withContent bool) ([]ScannedAttachment, error)
	// Apply 把一个安全效果作用于这封邮件。
	Apply(ctx context.Context, folder string, uid, validity uint32, effect plugingo.RuleEffect) error
	// Quarantine 把邮件移入隔离文件夹（复用垃圾邮件文件夹），返回目标文件夹名。
	Quarantine(ctx context.Context, folder string, uid, validity uint32) (string, error)
	// Fetch 返回导出用的已解析邮件。
	Fetch(ctx context.Context, folder string, uid, validity uint32, includeAttachments bool) (plugingo.ArchiveItem, error)
	// ListUIDs 按日期范围列出文件夹内的 UID（最新的在前，最多 limit 封），并返回当前 UIDVALIDITY。
	ListUIDs(ctx context.Context, folder string, from, to *time.Time, limit int) ([]uint32, uint32, error)
	Close() error
}

// ScannedAttachment 是核心侧下载并计算过哈希的附件。
type ScannedAttachment struct {
	PartID      string
	Filename    string
	ContentType string
	Size        int64
	SHA256      string
	// Content 仅在 withContent 时填充；永远不会写入日志 / 数据库。
	Content []byte
}

// MailAccess 打开邮箱会话。
type MailAccess interface {
	Open(ctx context.Context, tenantID, mailboxID int64, email string) (MailSession, error)
}

// ErrMailIdentityChanged 表示 UIDVALIDITY 已变化，原邮件身份失效。
var ErrMailIdentityChanged = errors.New("pipeline: mailbox generation changed")

// IMAPAccess 用 webmail.Client 实现 MailAccess；Dial 由 urmaild 注入（master 登录，邮箱密码不落地）。
type IMAPAccess struct {
	Dial func(ctx context.Context, tenantID, mailboxID int64, email string) (webmail.Client, error)
}

// Open 实现 MailAccess。
func (a IMAPAccess) Open(ctx context.Context, tenantID, mailboxID int64, email string) (MailSession, error) {
	if a.Dial == nil {
		return nil, errors.New("pipeline: mail access is not configured")
	}
	client, err := a.Dial(ctx, tenantID, mailboxID, email)
	if err != nil {
		return nil, err
	}
	return &imapSession{client: client}, nil
}

type imapSession struct{ client webmail.Client }

func (s *imapSession) Close() error { return s.client.Close() }

func (s *imapSession) check(ctx context.Context, folder string, validity uint32) error {
	if validity == 0 {
		return nil
	}
	current, err := s.client.FolderUIDValidity(ctx, folder)
	if err != nil {
		return err
	}
	if current != validity {
		return ErrMailIdentityChanged
	}
	return nil
}

func (s *imapSession) Snippet(ctx context.Context, folder string, uid, validity uint32) (string, error) {
	if err := s.check(ctx, folder, validity); err != nil {
		return "", err
	}
	msg, err := s.client.GetMessage(ctx, folder, uid)
	if err != nil {
		return "", err
	}
	return MakeSnippet(msg.Text), nil
}

// MakeSnippet 把正文压成单行摘要：折叠空白、去控制字符、按字符数截断。
func MakeSnippet(text string) string {
	text = strings.ToValidUTF8(text, "")
	text = strings.Join(strings.Fields(text), " ")
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, text)
	if utf8.RuneCountInString(text) > MaxSnippetRunes {
		text = string([]rune(text)[:MaxSnippetRunes])
	}
	return text
}

func (s *imapSession) Attachments(ctx context.Context, folder string, uid, validity uint32, maxBytes int64, withContent bool) ([]ScannedAttachment, error) {
	if err := s.check(ctx, folder, validity); err != nil {
		return nil, err
	}
	msg, err := s.client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}
	var out []ScannedAttachment
	for _, meta := range msg.Attachments {
		if len(out) >= MaxAttachmentsScan {
			break
		}
		item := ScannedAttachment{PartID: meta.PartID, Filename: SafeFilename(meta.Filename), ContentType: meta.ContentType, Size: meta.Size}
		if maxBytes > 0 && meta.Size > maxBytes {
			// 超限附件不下载：无法给出哈希，由调用方按 error 裁决 / fail mode 处理。
			out = append(out, item)
			continue
		}
		_, _, data, err := s.client.GetAttachment(ctx, folder, uid, meta.PartID)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		item.SHA256 = hex.EncodeToString(sum[:])
		item.Size = int64(len(data))
		if withContent {
			item.Content = data
		}
		out = append(out, item)
	}
	return out, nil
}

var labelValuePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ValidEffect 检查规则动作返回的效果是否在白名单内、参数合法。
func ValidEffect(e plugingo.RuleEffect) error {
	switch e.Op {
	case plugingo.EffectMarkRead, plugingo.EffectStar:
		return nil
	case plugingo.EffectLabel:
		if !labelValuePattern.MatchString(e.Value) {
			return fmt.Errorf("%w: invalid label", ErrInvalid)
		}
		return nil
	case plugingo.EffectMove:
		if v := strings.TrimSpace(e.Value); v == "" || len(v) > 128 || strings.ContainsAny(v, "\x00\r\n") {
			return fmt.Errorf("%w: invalid folder", ErrInvalid)
		}
		return nil
	}
	return fmt.Errorf("%w: unsupported effect %q", ErrInvalid, e.Op)
}

func (s *imapSession) Apply(ctx context.Context, folder string, uid, validity uint32, e plugingo.RuleEffect) error {
	if err := ValidEffect(e); err != nil {
		return err
	}
	if err := s.check(ctx, folder, validity); err != nil {
		return err
	}
	uids := []uint32{uid}
	switch e.Op {
	case plugingo.EffectMarkRead:
		return s.client.SetFlags(ctx, folder, uids, []string{`\Seen`}, nil)
	case plugingo.EffectStar:
		return s.client.SetFlags(ctx, folder, uids, []string{`\Flagged`}, nil)
	case plugingo.EffectLabel:
		return s.client.SetFlags(ctx, folder, uids, []string{"$urmail_l_" + e.Value}, nil)
	case plugingo.EffectMove:
		// 只能移动到该邮箱已存在的文件夹：不创建、不跨邮箱。
		folders, err := s.client.ListFolders(ctx)
		if err != nil {
			return err
		}
		for _, f := range folders {
			if f.Name == e.Value {
				_, err := s.client.MoveMessages(ctx, folder, uids, f.Name)
				return err
			}
		}
		return fmt.Errorf("%w: folder does not exist", ErrInvalid)
	}
	return nil
}

func (s *imapSession) Quarantine(ctx context.Context, folder string, uid, validity uint32) (string, error) {
	if err := s.check(ctx, folder, validity); err != nil {
		return "", err
	}
	folders, err := s.client.ListFolders(ctx)
	if err != nil {
		return "", err
	}
	target := ""
	for _, f := range folders {
		if hasFlag(f.Flags, `\Junk`) {
			target = f.Name
			break
		}
	}
	if target == "" {
		for _, f := range folders {
			if strings.EqualFold(f.Name, "Junk") || strings.EqualFold(f.Name, "Spam") {
				target = f.Name
				break
			}
		}
	}
	if target == "" {
		return "", errors.New("pipeline: no junk folder to quarantine into")
	}
	if _, err := s.client.MoveMessages(ctx, folder, []uint32{uid}, target); err != nil {
		return "", err
	}
	return target, nil
}

func hasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, want) {
			return true
		}
	}
	return false
}

func (s *imapSession) ListUIDs(ctx context.Context, folder string, from, to *time.Time, limit int) ([]uint32, uint32, error) {
	var (
		uids     []uint32
		validity uint32
		offset   int
	)
	for len(uids) < limit {
		page, err := s.client.ListMessages(ctx, folder, webmail.ListOpts{Limit: webmail.MaxPageSize, Offset: offset, SortBy: "date", SortDesc: true})
		if err != nil {
			return nil, 0, err
		}
		validity = page.UIDValidity
		if len(page.Messages) == 0 {
			break
		}
		for _, m := range page.Messages {
			when := m.InternalDate
			if when == nil {
				when = m.Date
			}
			if when != nil {
				if from != nil && when.Before(*from) {
					continue
				}
				if to != nil && when.After(*to) {
					continue
				}
			}
			uids = append(uids, m.UID)
			if len(uids) >= limit {
				break
			}
		}
		offset += len(page.Messages)
		if len(page.Messages) < webmail.MaxPageSize {
			break
		}
	}
	return uids, validity, nil
}

func addrs(list []webmail.Address) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		if e := strings.TrimSpace(a.Email); e != "" {
			out = append(out, e)
		}
	}
	return out
}

func (s *imapSession) Fetch(ctx context.Context, folder string, uid, validity uint32, includeAttachments bool) (plugingo.ArchiveItem, error) {
	if err := s.check(ctx, folder, validity); err != nil {
		return plugingo.ArchiveItem{}, err
	}
	msg, err := s.client.GetMessage(ctx, folder, uid)
	if err != nil {
		return plugingo.ArchiveItem{}, err
	}
	item := plugingo.ArchiveItem{
		PipelineMessage: plugingo.PipelineMessage{
			MessageID: MessageKey(msg.MessageID, validity, uid), Folder: folder, UID: uid, UIDValidity: validity,
			Subject: msg.Subject, To: addrs(msg.To), Size: msg.Size, HasAttachments: msg.HasAttachments, Flags: msg.Flags,
		},
		Cc:   addrs(msg.Cc),
		Text: truncateBytes(msg.Text, 200_000),
		HTML: truncateBytes(msg.HTML, 400_000),
	}
	if len(msg.From) > 0 {
		item.From = msg.From[0].Email
	}
	if msg.Date != nil {
		item.ReceivedAt = msg.Date.UTC().Format(time.RFC3339)
	}
	for _, meta := range msg.Attachments {
		if len(item.Attachments) >= MaxAttachmentsScan*4 {
			break
		}
		att := plugingo.ArchiveAttachment{Filename: SafeFilename(meta.Filename), ContentType: meta.ContentType, Size: meta.Size}
		if includeAttachments && meta.Size <= 4<<20 {
			_, _, data, err := s.client.GetAttachment(ctx, folder, uid, meta.PartID)
			if err != nil {
				return plugingo.ArchiveItem{}, err
			}
			sum := sha256.Sum256(data)
			att.SHA256 = hex.EncodeToString(sum[:])
			att.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		}
		item.Attachments = append(item.Attachments, att)
	}
	return item, nil
}

func truncateBytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= maxBytes {
		return s
	}
	s = s[:maxBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// SafeFilename 去掉路径分隔符与控制字符并限长；文件名只作元数据展示，绝不用于落盘路径。
func SafeFilename(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return truncateBytes(name, 200)
}
