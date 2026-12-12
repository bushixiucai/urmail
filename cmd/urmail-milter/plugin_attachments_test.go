package main

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mailspam"
)

func hdrs(contentType string) []mailspam.Header {
	return []mailspam.Header{{Name: "From", Value: "a@x.test"}, {Name: "Content-Type", Value: contentType}}
}

func TestExtractHookAttachmentsParsesBase64AndSkipsBodies(t *testing.T) {
	payload := "MZ-fake-binary"
	body := "--B\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
		"--B\r\nContent-Type: application/octet-stream; name=\"evil.exe\"\r\nContent-Disposition: attachment; filename=\"evil.exe\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString([]byte(payload)) + "\r\n--B--\r\n"
	got := extractHookAttachments(hdrs(`multipart/mixed; boundary="B"`), []byte(body))
	if len(got) != 1 {
		t.Fatalf("want 1 attachment, got %+v", got)
	}
	a := got[0]
	if a.Filename != "evil.exe" || a.Size != int64(len(payload)) || a.SHA256 == "" {
		t.Fatalf("metadata: %+v", a)
	}
	raw, _ := base64.StdEncoding.DecodeString(a.ContentBase64)
	if string(raw) != payload {
		t.Fatalf("content = %q", raw)
	}
}

func TestExtractHookAttachmentsSanitizesNamesAndLimitsCount(t *testing.T) {
	var b strings.Builder
	for i := 0; i < maxScanAttachments+5; i++ {
		b.WriteString("--B\r\nContent-Disposition: attachment; filename=\"../../etc/passwd\"\r\n\r\nx\r\n")
	}
	b.WriteString("--B--\r\n")
	got := extractHookAttachments(hdrs(`multipart/mixed; boundary="B"`), []byte(b.String()))
	if len(got) != maxScanAttachments {
		t.Fatalf("count = %d", len(got))
	}
	if strings.ContainsAny(got[0].Filename, "/\\") {
		t.Fatalf("filename not sanitized: %q", got[0].Filename)
	}
}

func TestExtractHookAttachmentsOversizedKeepsNoContent(t *testing.T) {
	big := strings.Repeat("A", maxScanAttachmentBytes+10)
	body := "--B\r\nContent-Disposition: attachment; filename=\"big.bin\"\r\n\r\n" + big + "\r\n--B--\r\n"
	got := extractHookAttachments(hdrs(`multipart/mixed; boundary="B"`), []byte(body))
	if len(got) != 1 || got[0].ContentBase64 != "" || got[0].SHA256 != "" {
		t.Fatalf("oversized attachment must carry no content/hash: %+v", got)
	}
}

func TestExtractHookAttachmentsIgnoresPlainAndMalformed(t *testing.T) {
	if got := extractHookAttachments(hdrs("text/plain"), []byte("hello")); len(got) != 0 {
		t.Fatalf("plain mail: %+v", got)
	}
	if got := extractHookAttachments(hdrs(`multipart/mixed; boundary="B"`), []byte("garbage")); len(got) != 0 {
		t.Fatalf("malformed: %+v", got)
	}
	if got := extractHookAttachments(nil, nil); got != nil {
		t.Fatalf("empty: %+v", got)
	}
}

func TestExtractHookAttachmentsNestedDepthIsBounded(t *testing.T) {
	// 深层嵌套 multipart 不能导致无限递归。
	inner := "--D\r\nContent-Disposition: attachment; filename=\"deep.bin\"\r\n\r\nx\r\n--D--\r\n"
	body := inner
	for i := 0; i < maxScanMIMEDepth+4; i++ {
		body = "--D\r\nContent-Type: multipart/mixed; boundary=\"D\"\r\n\r\n" + body + "\r\n--D--\r\n"
	}
	_ = extractHookAttachments(hdrs(`multipart/mixed; boundary="D"`), []byte(body))
}

func TestSanitizeAttachmentName(t *testing.T) {
	if got := sanitizeAttachmentName("a/b\\c\x01d.exe"); got != "a_b_c_d.exe" {
		t.Fatalf("got %q", got)
	}
	if got := sanitizeAttachmentName(strings.Repeat("é", 300)); len(got) > 200 {
		t.Fatalf("len=%d", len(got))
	}
}
