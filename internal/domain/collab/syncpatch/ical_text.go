package syncpatch

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// errUnpatchable 包装 synctypes.ErrUnpatchable 并附上稳定的原因标签（不含任何内容）。
func errUnpatchable(why string) error {
	return fmt.Errorf("%w: %s", synctypes.ErrUnpatchable, why)
}

// escapeText 把本地文本写成 iCalendar TEXT 值：转义 \ ; , 与换行；换行统一为 \n；
// 其余控制字符（含 NUL）一律拒绝，绝不让用户文本变成新的属性行（注入防护）。
func escapeText(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errUnpatchable("invalid utf-8 in text")
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == ';':
			b.WriteString(`\;`)
		case r == ',':
			b.WriteString(`\,`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteByte('\t')
		case r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x2029 || r == 0x85:
			return "", errUnpatchable("control character in text")
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// foldLogical 把一条逻辑行折成 ≤75 字节的物理行（续行以单个空格开头，不拆开 UTF-8 码点），行尾用 eol。
// 返回的字符串以 eol 结尾。
func foldLogical(line, eol string) string {
	var b strings.Builder
	limit := 75
	for len(line) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		if cut == 0 {
			cut = limit
		}
		b.WriteString(line[:cut])
		b.WriteString(eol)
		b.WriteByte(' ')
		line = line[cut:]
		limit = 74
	}
	b.WriteString(line)
	b.WriteString(eol)
	return b.String()
}

// mkLine 拼出一条逻辑行。
func mkLine(name, params, value string) string {
	if params != "" {
		return name + ";" + params + ":" + value
	}
	return name + ":" + value
}

func stampUTC(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// validEmail 与 collab 的参会人校验一致，且额外拒绝会破坏行结构的字符。
func validEmail(email string) bool {
	if len(email) == 0 || len(email) > 200 || strings.ContainsAny(email, " \t\r\n,;:\"<>()[]\\") {
		return false
	}
	name, domain, ok := strings.Cut(email, "@")
	if !ok || name == "" || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	for _, r := range email {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

// validUID 校验 UID：非空、≤255 字符、无控制字符。
func validUID(uid string) bool {
	if uid == "" || utf8.RuneCountInString(uid) > 255 || !utf8.ValidString(uid) {
		return false
	}
	for _, r := range uid {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// rewrittenUID 报告 uid 是否是只读镜像改写出的 "dav-<sha>@urmail" 形式（不得沿用到上游）。
func rewrittenUID(uid string) bool {
	return strings.HasPrefix(uid, "dav-") && strings.HasSuffix(uid, "@urmail")
}

// randomUID 生成独立的随机 UID：<uuid-v4>@urmail。
func randomUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:] + "@urmail"
}

// loadLoc 严格加载 IANA 时区（不做 Windows 名映射：映射后无法保证无损回写）。
func loadLoc(name string) (*time.Location, error) {
	name = strings.TrimSpace(strings.Trim(name, "\""))
	if name == "" || strings.EqualFold(name, "UTC") {
		return time.UTC, nil
	}
	if strings.ContainsAny(name, " \\") {
		return nil, errBadICS
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, errBadICS
	}
	return loc, nil
}

// normalizeNewlines 把 CRLF / CR 统一成 LF：iCalendar TEXT 里换行只能以 \n 表达，补丁前先对本地文本做同样的规整，
// 这样「补丁结果回读」与「本地模型」才能逐字段比对。
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
