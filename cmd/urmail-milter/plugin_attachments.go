package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/mailspam"
)

// M4 attachment.scan@1（inline）：milter 把解析出的附件交给插件宿主；宿主按「管理员是否授予内容访问」
// 决定每个钩子能不能看到字节（见 pluginhost.scopeRequestForHook）。这里始终携带内容，信任边界在宿主。
const (
	attachmentScanStage        = plugingo.HookStageAttachmentScan
	maxScanAttachments         = 8
	maxScanAttachmentBytes     = 8 << 20
	maxScanTotalAttachmentSize = 16 << 20
	maxScanMIMEDepth           = 6
)

// extractHookAttachments 从完整邮件里解析附件：文件名、类型、大小、SHA256，以及（受大小限制的）内容。
// 解析失败 / 无附件返回 nil；任何情况下都不会 panic 或读取超过上限的数据。
func extractHookAttachments(headers []mailspam.Header, body []byte) []plugingo.HookAttachment {
	if len(body) == 0 {
		return nil
	}
	raw := append(headersBytes(headers), body...)
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var out []plugingo.HookAttachment
	total := 0
	walkMIME(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Disposition"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body, 0, &out, &total)
	return out
}

func walkMIME(contentType, disposition, encoding string, body io.Reader, depth int, out *[]plugingo.HookAttachment, total *int) {
	if depth > maxScanMIMEDepth || len(*out) >= maxScanAttachments {
		return
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType, params = "text/plain", nil
	}
	if strings.HasPrefix(mediaType, "multipart/") && params["boundary"] != "" {
		mr := multipart.NewReader(body, params["boundary"])
		for len(*out) < maxScanAttachments {
			part, err := mr.NextRawPart()
			if err != nil {
				return
			}
			walkMIME(part.Header.Get("Content-Type"), part.Header.Get("Content-Disposition"),
				part.Header.Get("Content-Transfer-Encoding"), part, depth+1, out, total)
		}
		return
	}
	dispType, dispParams, _ := mime.ParseMediaType(disposition)
	filename := dispParams["filename"]
	if filename == "" {
		filename = params["name"]
	}
	isAttachment := strings.EqualFold(dispType, "attachment") || filename != ""
	if !isAttachment {
		return
	}
	data, size := readDecoded(body, encoding)
	sum := sha256.Sum256(data)
	att := plugingo.HookAttachment{
		Filename: sanitizeAttachmentName(filename), ContentType: mediaType, Size: size,
	}
	if size <= maxScanAttachmentBytes && *total+len(data) <= maxScanTotalAttachmentSize {
		att.SHA256 = hex.EncodeToString(sum[:])
		att.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		*total += len(data)
	}
	*out = append(*out, att)
}

// readDecoded 按 Content-Transfer-Encoding 解码，最多读取 maxScanAttachmentBytes+1 字节；
// 返回已读到的字节与（解码后）大小，超过上限时大小为 maxScanAttachmentBytes+1（只表示「超限」）。
func readDecoded(r io.Reader, encoding string) ([]byte, int64) {
	var src = r
	if strings.EqualFold(strings.TrimSpace(encoding), "base64") {
		src = base64.NewDecoder(base64.StdEncoding, &newlineStripper{r: r})
	}
	data, _ := io.ReadAll(io.LimitReader(src, maxScanAttachmentBytes+1))
	return data, int64(len(data))
}

// newlineStripper 去掉 base64 正文里的换行 / 空白，让标准解码器可以直接读取。
type newlineStripper struct{ r io.Reader }

func (n *newlineStripper) Read(p []byte) (int, error) {
	count, err := n.r.Read(p)
	w := 0
	for i := 0; i < count; i++ {
		switch p[i] {
		case '\r', '\n', ' ', '\t':
		default:
			p[w] = p[i]
			w++
		}
	}
	return w, err
}

func sanitizeAttachmentName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	if len(name) > 200 {
		name = strings.ToValidUTF8(name[:200], "")
	}
	return name
}
