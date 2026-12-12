// Package pipelinetpl 实现 M4 写信模板的变量替换：纯文本、单遍、不执行任何脚本。
//
// 安全约束：
//   - 占位符只有 {{name}} 一种形式，name 必须匹配 [a-z][a-z0-9_]{0,39}；
//   - 替换只做一遍：变量值里出现的 {{...}} 不会被再次展开（防止模板注入 / 递归放大）；
//   - 变量值先清理控制字符并限长；HTML 输出对模板文本与变量值统一转义，因此模板不能携带标签或脚本；
//   - 整个输出受 MaxOutputBytes 限制。
package pipelinetpl

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxValueBytes 是单个变量值的上限。
	MaxValueBytes = 1024
	// MaxOutputBytes 是渲染结果的上限。
	MaxOutputBytes = 64 << 10
)

var placeholderPattern = regexp.MustCompile(`\{\{\s*([a-z][a-z0-9_]{0,39})\s*\}\}`)

// builtinVariables 是核心为所有模板提供的变量，模板无需在 variables 里声明。
var builtinVariables = map[string]struct{}{
	"mailbox_email": {}, "display_name": {}, "date": {},
}

// IsBuiltinVariable 报告 name 是否是核心提供的内建变量。
func IsBuiltinVariable(name string) bool {
	_, ok := builtinVariables[name]
	return ok
}

// PlaceholderNames 按出现顺序返回文本中去重后的占位符名。
func PlaceholderNames(text string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, m := range placeholderPattern.FindAllStringSubmatch(text, -1) {
		if _, ok := seen[m[1]]; ok {
			continue
		}
		seen[m[1]] = struct{}{}
		out = append(out, m[1])
	}
	return out
}

// SanitizeValue 去掉控制字符（保留换行与制表）、修复非法 UTF-8 并截断到 MaxValueBytes。
func SanitizeValue(v string) string { return SanitizeText(v, MaxValueBytes) }

// SanitizeText 与 SanitizeValue 相同，但上限由调用方指定（用于整段正文）。
func SanitizeText(v string, maxBytes int) string {
	v = strings.ToValidUTF8(v, "")
	v = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, v)
	if len(v) > maxBytes {
		v = v[:maxBytes]
		for len(v) > 0 && !utf8.ValidString(v) {
			v = v[:len(v)-1]
		}
	}
	return v
}

// RenderText 把 vars 代入 text。未提供的变量替换为空串。结果超限时返回 ok=false。
func RenderText(text string, vars map[string]string) (string, bool) {
	var b strings.Builder
	last := 0
	for _, loc := range placeholderPattern.FindAllStringSubmatchIndex(text, -1) {
		b.WriteString(text[last:loc[0]])
		b.WriteString(SanitizeValue(vars[text[loc[2]:loc[3]]]))
		last = loc[1]
		if b.Len() > MaxOutputBytes {
			return "", false
		}
	}
	b.WriteString(text[last:])
	if b.Len() > MaxOutputBytes {
		return "", false
	}
	return b.String(), true
}

// ToHTML 把纯文本转成安全的 HTML 片段：整体转义，换行变成 <br>。
func ToHTML(text string) string {
	escaped := html.EscapeString(text)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	return strings.ReplaceAll(escaped, "\n", "<br>")
}
