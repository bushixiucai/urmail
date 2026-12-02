package webmail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestMIMETextTransferAndCharset(t *testing.T) {
	for _, tc := range []struct {
		name, label, transfer, wire, want string
	}{
		{"GB2312 base64", "GB2312", "base64", "suLK1NPKvP4=", "测试邮件"},
		{"GBK quoted printable soft break", "gbk", "quoted-printable", "=C4=E3=\r\n=BA=C3", "你好"},
		{"GB18030 supplementary character", "gb18030", "8bit", "\xc4\xe3\xba\xc3\x95\x32\x82\x36", "你好𠀀"},
		{"Big5", "big5", "8bit", "\xb4\xfa\xb8\xd5", "測試"},
		{"Latin 1", "iso-8859-1", "quoted-printable", "caf=E9", "café"},
		{"UTF-8", "utf-8", "8bit", "收件成功", "收件成功"},
		{"undeclared UTF-8", "", "8bit", "收件成功", "收件成功"},
		{"unknown label with UTF-8", "x-unknown", "8bit", "收件成功", "收件成功"},
		{"unknown label with invalid bytes", "x-unknown", "8bit", "OK\xff!", "OK�!"},
		{"UTF-8 with ASCII declaration", "US-ASCII", "8bit", "早上好", "早上好"},
		{"UTF-16 BOM overrides MIME", "gbk", "base64", "//5gT31Z", "你好"},
		{"UTF-8 BOM", "", "8bit", "\xef\xbb\xbf早上好", "早上好"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := "text/plain"
			if tc.label != "" {
				ct += "; charset=" + tc.label
			}
			raw := []byte("Content-Type: " + ct + "\r\nContent-Transfer-Encoding: " + tc.transfer + "\r\n\r\n" + tc.wire)
			text, html, atts, err := parseMIMEBodyStrict(raw)
			if err != nil || text != tc.want || html != "" || len(atts) != 0 {
				t.Fatalf("body = %q, html = %q, attachments = %d, err = %v", text, html, len(atts), err)
			}
			if got := previewFromRaw(raw); got != tc.want {
				t.Errorf("preview = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMIMEHTMLCharsetSelection(t *testing.T) {
	longPrefix := strings.Repeat(" ", 1100)
	for _, tc := range []struct{ name, ct, prefix, body string }{
		{"HTML5 meta", "text/html", "<meta charset=gbk>", "\xc4\xe3\xba\xc3"},
		{"http equiv meta", "text/html; charset=x-unknown", "<meta http-equiv='Content-Type' content='text/html; charset=gbk'>", "\xc4\xe3\xba\xc3"},
		{"MIME precedes meta", "text/html; charset=UTF-8", "<meta charset=gbk>", "你好"},
		{"UTF-8 after ASCII prefix", "text/html", longPrefix, "你好"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("Content-Type: " + tc.ct + "\r\n\r\n" + tc.prefix + "<p>" + tc.body + "</p>")
			_, html, _, err := parseMIMEBodyStrict(raw)
			if err != nil || !strings.Contains(html, "<p>你好</p>") {
				t.Fatalf("html = %q, err = %v", html, err)
			}
			if got := previewFromRaw(raw); got != "你好" {
				t.Errorf("preview = %q", got)
			}
		})
	}
	for _, meta := range []string{"<meta charset=windows-1252>", "<meta http-equiv=content-type content='text/html; charset=windows-1252'>"} {
		raw := []byte("Content-Type: text/html\r\n\r\n" + meta + "<p>\xc2\xa9</p>")
		_, rendered, _, err := parseMIMEBodyStrict(raw)
		if err != nil || !strings.Contains(rendered, "<p>Â©</p>") || previewFromRaw(raw) != "Â©" {
			t.Fatalf("explicit Windows-1252 declaration lost: %q, %v", rendered, err)
		}
	}
	raw := []byte("Content-Type: text/plain\r\n\r\n<meta charset=gbk>你好")
	text, _, _, err := parseMIMEBodyStrict(raw)
	if err != nil || text != "<meta charset=gbk>你好" {
		t.Fatalf("plaintext interpreted as markup: %q, err = %v", text, err)
	}
}

func TestMIMENestedBodiesAttachmentsAndSanitizing(t *testing.T) {
	original := []byte{0x00, 0xc4, 0xe3, 0xff, '\r', '\n'}
	raw := []byte("Content-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\nContent-Type: multipart/alternative; boundary=alt\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=gbk\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n=C4=E3=BA=C3\r\n" +
		"--alt\r\nContent-Type: text/html\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString([]byte("<meta charset=gbk><p>\xc4\xe3\xba\xc3</p><script>removed()</script>")) +
		"\r\n--alt--\r\n--outer\r\nContent-Type: text/plain; charset=gbk\r\nContent-Disposition: attachment; filename=original.txt\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(original) + "\r\n--outer--\r\n")
	text, html, atts, err := parseMIMEBodyStrict(raw)
	if err != nil || text != "你好" || len(atts) != 1 || atts[0].PartID != "2" || atts[0].Size != int64(len(original)) {
		t.Fatalf("text = %q, attachments = %+v, err = %v", text, atts, err)
	}
	safe, _ := SanitizeHTML(html)
	if !strings.Contains(safe, "<p>你好</p>") || strings.Contains(safe, "script") || strings.Contains(safe, "removed()") {
		t.Fatalf("sanitized HTML = %q", safe)
	}
	name, ct, download, err := extractMIMEPart(raw, atts[0].PartID)
	if err != nil || name != "original.txt" || ct != "text/plain; charset=gbk" || !bytes.Equal(download, original) {
		t.Fatalf("download = %x, name = %q, type = %q, err = %v", download, name, ct, err)
	}
}

func TestMIMETextInvalidTransferRefused(t *testing.T) {
	raw := []byte("Content-Type: text/plain; charset=GBK\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!!")
	_, _, _, err := parseMIMEBodyStrict(raw)
	if !errors.Is(err, ErrInvalidMIME) {
		t.Fatalf("bad transfer data: got %v, want ErrInvalidMIME", err)
	}
}
