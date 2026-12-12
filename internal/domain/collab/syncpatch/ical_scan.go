// Package syncpatch 是 M5 可写同步的「属性级补丁器」（设计文档 §15、附录 C.3 T3a）：
// 对来源上的 iCalendar 原文做逐字节保留的行级编辑——只改本地改过的属性，其余字节（折行、行尾、X- 属性、
// 会议链接、附件、VALARM 等）原样保留；无法无损补丁的条目一律返回 synctypes.ErrUnpatchable，由引擎锁为只读。
//
// 本包实现 synctypes.Patcher 的日历部分（NewICalPatcher）。通讯录（vCard）补丁归 T7。
package syncpatch

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"
)

// 解析上限。
const (
	maxDocBytes  = 1 << 20
	maxDocLines  = 20000
	maxCompDepth = 4
)

var errBadICS = errors.New("syncpatch: malformed iCalendar")

// icsLine 是一条逻辑内容行（折行已展开），并记录它在原文里占据的字节区间（含全部折行与行尾）。
type icsLine struct {
	start, end int // raw[start:end]
	blank      bool
	name       string // 大写属性名
	params     string // 参数原文（不含前导 ';'）
	value      string // 值原文（仍是转义形式）
	text       string // 展开后的整行（不含行尾）
}

// comp 是一个组件（VCALENDAR / VEVENT / VALARM / VTIMEZONE …）。
type comp struct {
	name       string
	begin, end int // BEGIN / END 行下标
	props      []int
	kids       []*comp
	parent     *comp
}

// doc 是一份被扫描过的 iCalendar 原文。
type doc struct {
	raw   []byte
	lines []icsLine
	eol   string
	root  *comp
}

// parseDoc 扫描并建立组件树。任何结构问题（非 UTF-8、控制字符、孤立 CR、BEGIN/END 不配对、
// 多个 VCALENDAR、嵌套过深）都返回 errBadICS。
func parseDoc(raw []byte) (*doc, error) {
	if len(raw) == 0 || len(raw) > maxDocBytes || !utf8.Valid(raw) {
		return nil, errBadICS
	}
	for _, c := range raw {
		if c == 0 || (c < 0x20 && c != '\t' && c != '\r' && c != '\n') || c == 0x7f {
			return nil, errBadICS
		}
	}
	d := &doc{raw: raw, eol: "\r\n"}
	if !bytes.Contains(raw, []byte("\r\n")) && bytes.Contains(raw, []byte("\n")) {
		d.eol = "\n"
	}
	i := 0
	for i < len(raw) {
		next := len(raw)
		lineEnd := len(raw)
		if j := bytes.IndexByte(raw[i:], '\n'); j >= 0 {
			lineEnd = i + j
			next = i + j + 1
		}
		content := raw[i:lineEnd]
		if n := len(content); n > 0 && content[n-1] == '\r' {
			content = content[:n-1]
		}
		if bytes.IndexByte(content, '\r') >= 0 {
			return nil, errBadICS
		}
		if n := len(d.lines); n > 0 && len(content) > 0 && (content[0] == ' ' || content[0] == '\t') && !d.lines[n-1].blank {
			d.lines[n-1].text += string(content[1:])
			d.lines[n-1].end = next
		} else {
			d.lines = append(d.lines, icsLine{start: i, end: next, blank: len(content) == 0, text: string(content)})
		}
		if len(d.lines) > maxDocLines {
			return nil, errBadICS
		}
		i = next
	}
	for k := range d.lines {
		l := &d.lines[k]
		if l.blank {
			continue
		}
		if err := splitContentLine(l); err != nil {
			return nil, err
		}
	}
	return d, d.buildTree()
}

// splitContentLine 把展开后的行拆成 name / params / value（引号内的 ':' ';' 不分隔）。
func splitContentLine(l *icsLine) error {
	t := l.text
	quoted := false
	colon := -1
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '"':
			quoted = !quoted
		case ':':
			if !quoted {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon <= 0 {
		return errBadICS
	}
	head := t[:colon]
	l.value = t[colon+1:]
	name := head
	if semi := strings.IndexByte(head, ';'); semi >= 0 {
		name, l.params = head[:semi], head[semi+1:]
	}
	if name == "" {
		return errBadICS
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return errBadICS
		}
	}
	l.name = strings.ToUpper(name)
	return nil
}

func (d *doc) buildTree() error {
	var stack []*comp
	var top []*comp
	for idx := range d.lines {
		l := &d.lines[idx]
		if l.blank {
			continue
		}
		switch l.name {
		case "BEGIN":
			c := &comp{name: strings.ToUpper(strings.TrimSpace(l.value)), begin: idx, end: -1}
			if c.name == "" || l.params != "" {
				return errBadICS
			}
			if n := len(stack); n > 0 {
				c.parent = stack[n-1]
				stack[n-1].kids = append(stack[n-1].kids, c)
			} else {
				top = append(top, c)
			}
			stack = append(stack, c)
			if len(stack) > maxCompDepth {
				return errBadICS
			}
		case "END":
			n := len(stack)
			if n == 0 || stack[n-1].name != strings.ToUpper(strings.TrimSpace(l.value)) {
				return errBadICS
			}
			stack[n-1].end = idx
			stack = stack[:n-1]
		default:
			n := len(stack)
			if n == 0 {
				return errBadICS
			}
			stack[n-1].props = append(stack[n-1].props, idx)
		}
	}
	if len(stack) != 0 || len(top) != 1 || top[0].name != "VCALENDAR" {
		return errBadICS
	}
	d.root = top[0]
	return nil
}

// propsNamed 返回组件直属属性中名为 name 的行下标。
func (d *doc) propsNamed(c *comp, name string) []int {
	var out []int
	for _, i := range c.props {
		if d.lines[i].name == name {
			out = append(out, i)
		}
	}
	return out
}

// events 返回 VCALENDAR 直属的 VEVENT 组件。
func (d *doc) events() []*comp {
	var out []*comp
	for _, k := range d.root.kids {
		if k.name == "VEVENT" {
			out = append(out, k)
		}
	}
	return out
}

// timezoneIDs 返回文档里声明了 VTIMEZONE 的 TZID 集合。
func (d *doc) timezoneIDs() map[string]bool {
	out := map[string]bool{}
	for _, k := range d.root.kids {
		if k.name != "VTIMEZONE" {
			continue
		}
		for _, i := range d.propsNamed(k, "TZID") {
			out[strings.TrimSpace(d.lines[i].value)] = true
		}
	}
	return out
}

// param 是一个属性参数。
type param struct{ name, value string } // name 大写；value 保持原样（含引号）

func (p param) unquoted() string { return strings.Trim(p.value, "\"") }

// splitParams 按引号感知的 ';' 拆分参数原文。
func splitParams(raw string) []param {
	if raw == "" {
		return nil
	}
	var out []param
	start := 0
	quoted := false
	flush := func(end int) {
		part := raw[start:end]
		if part == "" {
			return
		}
		name, value, _ := strings.Cut(part, "=")
		out = append(out, param{name: strings.ToUpper(name), value: value})
	}
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			quoted = !quoted
		case ';':
			if !quoted {
				flush(i)
				start = i + 1
			}
		}
	}
	flush(len(raw))
	return out
}

func joinParams(ps []param) string {
	parts := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.value == "" {
			parts = append(parts, p.name)
		} else {
			parts = append(parts, p.name+"="+p.value)
		}
	}
	return strings.Join(parts, ";")
}

func paramGet(ps []param, name string) (param, bool) {
	for _, p := range ps {
		if p.name == name {
			return p, true
		}
	}
	return param{}, false
}

func paramsWithout(ps []param, names ...string) []param {
	var out []param
outer:
	for _, p := range ps {
		for _, n := range names {
			if p.name == n {
				continue outer
			}
		}
		out = append(out, p)
	}
	return out
}

// normAddr 规整地址：去空白、去 mailto: 前缀、小写。
func normAddr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		s = s[7:]
	}
	return strings.ToLower(strings.TrimSpace(s))
}
