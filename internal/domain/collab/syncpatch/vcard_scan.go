package syncpatch

// 本文件：vCard（3.0 / 4.0）原文的逐行扫描。与 ical_scan.go 同一思路——记录每条逻辑行（折行已展开）
// 在原文里占据的字节区间，使补丁只改动被编辑的行，其余字节（折行、行尾、分组属性、X- 属性、PHOTO 的 base64 折行）原样保留。
//
// 本包只补丁「单张名片、版本 3.0 / 4.0、UTF-8」的原文；2.1、QUOTED-PRINTABLE、非 UTF-8 字符集、
// 远程 URI 的 PHOTO、缺 VERSION / FN 的残缺名片一律判为不可补丁（调用方据此锁只读）。

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"
)

// maxVCardBytes 与引擎 / 适配器的单条上限一致。
const maxVCardBytes = 262144

var errBadVCard = errors.New("syncpatch: malformed vCard")

// vprop 是名片里的一条属性（BEGIN / END 之间）。
type vprop struct {
	idx    int    // 在 doc.lines 里的下标
	head   string // 冒号之前的原文：[group.]NAME[;params]
	group  string // 分组前缀（保持原大小写，可空）
	name   string // 大写属性名（不含分组）
	params string // 参数原文（不含前导 ';'）
	value  string // 值原文（仍是转义形式）
}

// vcard 是一张被扫描过的名片。
type vcard struct {
	d       *doc // 只用 raw / lines / eol；root 恒为 nil
	begin   int  // BEGIN:VCARD 的行下标
	end     int  // END:VCARD 的行下标
	props   []vprop
	version string // "3.0" | "4.0"（扫描时不强制，见 patchable）
}

// parseVCard 扫描原文并建立属性列表。任何结构问题（非 UTF-8、控制字符、孤立 CR、BEGIN / END 不配对、
// 多张名片、卡外非空内容、超长）都返回 errBadVCard。
func parseVCard(raw []byte) (*vcard, error) {
	if len(raw) == 0 || len(raw) > maxVCardBytes || !utf8.Valid(raw) {
		return nil, errBadVCard
	}
	for _, c := range raw {
		if c == 0 || (c < 0x20 && c != '\t' && c != '\r' && c != '\n') || c == 0x7f {
			return nil, errBadVCard
		}
	}
	d := &doc{raw: raw, eol: "\r\n"}
	if !bytes.Contains(raw, []byte("\r\n")) && bytes.Contains(raw, []byte("\n")) {
		d.eol = "\n"
	}
	i := 0
	for i < len(raw) {
		next, lineEnd := len(raw), len(raw)
		if j := bytes.IndexByte(raw[i:], '\n'); j >= 0 {
			lineEnd = i + j
			next = i + j + 1
		}
		content := raw[i:lineEnd]
		if n := len(content); n > 0 && content[n-1] == '\r' {
			content = content[:n-1]
		}
		if bytes.IndexByte(content, '\r') >= 0 {
			return nil, errBadVCard
		}
		if n := len(d.lines); n > 0 && len(content) > 0 && (content[0] == ' ' || content[0] == '\t') && !d.lines[n-1].blank {
			d.lines[n-1].text += string(content[1:])
			d.lines[n-1].end = next
		} else {
			d.lines = append(d.lines, icsLine{start: i, end: next, blank: len(content) == 0, text: string(content)})
		}
		if len(d.lines) > maxDocLines {
			return nil, errBadVCard
		}
		i = next
	}
	c := &vcard{d: d, begin: -1, end: -1}
	for idx := range d.lines {
		l := &d.lines[idx]
		if l.blank {
			continue
		}
		p, ok := splitVCardLine(l.text)
		if !ok {
			return nil, errBadVCard
		}
		p.idx = idx
		switch {
		case p.group == "" && p.name == "BEGIN":
			if c.begin >= 0 || p.params != "" || !strings.EqualFold(strings.TrimSpace(p.value), "VCARD") {
				return nil, errBadVCard
			}
			c.begin = idx
		case p.group == "" && p.name == "END":
			if c.begin < 0 || c.end >= 0 || p.params != "" || !strings.EqualFold(strings.TrimSpace(p.value), "VCARD") {
				return nil, errBadVCard
			}
			c.end = idx
		default:
			if c.begin < 0 || c.end >= 0 {
				return nil, errBadVCard // 卡外有内容
			}
			c.props = append(c.props, p)
		}
	}
	if c.begin < 0 || c.end < 0 {
		return nil, errBadVCard
	}
	for _, p := range c.props {
		if p.name == "VERSION" && c.version == "" {
			c.version = strings.TrimSpace(p.value)
		}
	}
	return c, nil
}

// splitVCardLine 把展开后的行拆成 head / group / name / params / value（引号内的 ':' ';' 不分隔）。
func splitVCardLine(t string) (vprop, bool) {
	quoted := false
	colon := -1
	for i := 0; i < len(t) && colon < 0; i++ {
		switch t[i] {
		case '"':
			quoted = !quoted
		case ':':
			if !quoted {
				colon = i
			}
		}
	}
	if colon <= 0 {
		return vprop{}, false
	}
	p := vprop{head: t[:colon], value: t[colon+1:]}
	nameWithGroup := p.head
	if semi := strings.IndexByte(p.head, ';'); semi >= 0 {
		nameWithGroup, p.params = p.head[:semi], p.head[semi+1:]
	}
	if dot := strings.LastIndexByte(nameWithGroup, '.'); dot >= 0 {
		p.group, nameWithGroup = nameWithGroup[:dot], nameWithGroup[dot+1:]
		if p.group == "" || !validVToken(p.group) {
			return vprop{}, false
		}
	}
	if nameWithGroup == "" || !validVToken(nameWithGroup) {
		return vprop{}, false
	}
	p.name = strings.ToUpper(nameWithGroup)
	return p, true
}

func validVToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// named 返回名为 name 的属性（按出现顺序）。
func (c *vcard) named(name string) []vprop {
	var out []vprop
	for _, p := range c.props {
		if p.name == name {
			out = append(out, p)
		}
	}
	return out
}

// last 返回名为 name 的最后一条属性（collab.ParseVCard 对单值属性「后者覆盖前者」）。
func (c *vcard) last(name string) (vprop, bool) {
	ps := c.named(name)
	if len(ps) == 0 {
		return vprop{}, false
	}
	return ps[len(ps)-1], true
}

// isGroup 报告名片是否为联系人分组（vCard 4.0 KIND:group 或 Apple 的 X-ADDRESSBOOKSERVER-KIND:group）。
func (c *vcard) isGroup() bool {
	for _, p := range c.props {
		if (p.name == "KIND" || p.name == "X-ADDRESSBOOKSERVER-KIND") && strings.EqualFold(strings.TrimSpace(p.value), "group") {
			return true
		}
	}
	return false
}

// IsVCardGroup 报告原文是否为联系人分组条目（不是联系人）。无法扫描的原文返回 false（由「不可解析」路径处理）。
func IsVCardGroup(raw []byte) bool {
	c, err := parseVCard(raw)
	return err == nil && c.isGroup()
}

// 不可补丁原因（稳定标签，不含任何内容）。
const (
	whyVersion  = "version"
	whyNoFN     = "no-fn"
	whyEncoding = "encoding"
	whyPhotoURI = "photo-uri"
	whyGroup    = "group"
	whyTooLarge = "too-large"
)

// patchable 判定名片能否做属性级补丁；返回空串表示可以，否则是稳定的原因标签。
func (c *vcard) patchable() string {
	if c.version != "3.0" && c.version != "4.0" {
		return whyVersion
	}
	if c.isGroup() {
		return whyGroup
	}
	fn, ok := c.last("FN")
	if !ok || strings.TrimSpace(fn.value) == "" {
		return whyNoFN
	}
	for _, p := range c.props {
		for _, pr := range splitParams(p.params) {
			v := strings.ToUpper(strings.Trim(pr.value, "\""))
			switch pr.name {
			case "ENCODING":
				// 与 collab.ParseVCard 一致：除 PHOTO 的 b / BASE64 外只认 8BIT；
				// QUOTED-PRINTABLE 等一律拒绝（补丁无法保证无损，也不会把它当作 UTF-8 文本改写）。
				ok := v == "8BIT"
				if p.name == "PHOTO" {
					ok = ok || v == "B" || v == "BASE64"
				}
				if !ok {
					return whyEncoding
				}
			case "CHARSET":
				if !strings.EqualFold(v, "UTF-8") {
					return whyEncoding
				}
			}
		}
		if p.name == "PHOTO" {
			if photoIsRemote(p) {
				return whyPhotoURI
			}
		}
	}
	return ""
}

// photoIsRemote 报告 PHOTO 是否指向远程 URI（非 data: 内联）。本系统永不抓取远程图片，也无法在本地表达它。
func photoIsRemote(p vprop) bool {
	v := strings.TrimSpace(p.value)
	prs := splitParams(p.params)
	if enc, ok := paramGet(prs, "ENCODING"); ok {
		u := strings.ToUpper(enc.unquoted())
		if u == "B" || u == "BASE64" {
			return false
		}
	}
	if vt, ok := paramGet(prs, "VALUE"); ok && strings.EqualFold(vt.unquoted(), "uri") && !strings.HasPrefix(strings.ToLower(v), "data:") {
		return true
	}
	if i := strings.IndexByte(v, ':'); i > 0 && !strings.HasPrefix(strings.ToLower(v), "data:") {
		scheme := strings.ToLower(v[:i])
		if scheme == "http" || scheme == "https" || scheme == "ftp" || scheme == "file" || scheme == "cid" {
			return true
		}
	}
	return false
}

// withVersion3 返回把 VERSION 行替换为 3.0 的原文副本（用于经 collab.ParseVCard 取得模型；4.0 原文本身会被它拒绝）。
func (c *vcard) withVersion3() []byte {
	if c.version == "3.0" {
		return c.d.raw
	}
	var out bytes.Buffer
	for idx := range c.d.lines {
		l := c.d.lines[idx]
		seg := c.d.raw[l.start:l.end]
		isVer := false
		for _, p := range c.props {
			if p.idx == idx && p.name == "VERSION" && p.group == "" {
				isVer = true
				break
			}
		}
		if !isVer {
			out.Write(seg)
			continue
		}
		out.WriteString("VERSION:3.0")
		if bytes.HasSuffix(seg, []byte("\r\n")) {
			out.WriteString("\r\n")
		} else if bytes.HasSuffix(seg, []byte("\n")) {
			out.WriteString("\n")
		}
	}
	return out.Bytes()
}

// VCardUID 返回名片里最后一个 UID 属性的值（无法扫描 / 没有 UID ⇒ 空串）。适配器据此判断「创建被重放」。
func VCardUID(raw []byte) string {
	c, err := parseVCard(raw)
	if err != nil {
		return ""
	}
	if p, ok := c.last("UID"); ok {
		return strings.TrimSpace(p.value)
	}
	return ""
}
