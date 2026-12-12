package davfixture

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 本文件是夹具内部的「够用即可」iCalendar / vCard 行级工具：展开折行、拆属性与参数、
// 按需改写属性。夹具故意不复用 collab 的解析器——被测代码用 collab，夹具若同样解析，
// 会把被测代码的缺陷也一并「模拟」进服务器。

// unfoldLines 展开折行并按逻辑行返回（接受 CRLF / LF，丢弃空行）。
func unfoldLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && len(out) > 0 {
			out[len(out)-1] += line[1:]
			continue
		}
		out = append(out, line)
	}
	return out
}

// foldLine 按 75 字节折行（尽量不拆开 UTF-8 码点）。
func foldLine(line string) string {
	if len(line) <= 75 {
		return line
	}
	var b strings.Builder
	limit := 75
	for len(line) > limit {
		cut := limit
		for cut > 0 && (line[cut]&0xC0) == 0x80 {
			cut--
		}
		b.WriteString(line[:cut])
		b.WriteString("\r\n ")
		line = line[cut:]
		limit = 74
	}
	b.WriteString(line)
	return b.String()
}

// joinLines 把逻辑行重新折叠并以 CRLF 连接，结尾带 CRLF。
func joinLines(lines []string) []byte {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(foldLine(l))
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

// splitProp 把一行拆成属性名（大写）、参数（原文 K=V，保持顺序）与值。引号内的 ; : 不分割。
func splitProp(line string) (name string, params []string, value string) {
	inQuote := false
	nameEnd, start := -1, 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"':
			inQuote = !inQuote
		case inQuote:
		case c == ';' && nameEnd < 0:
			nameEnd = i
			start = i + 1
		case c == ';':
			params = append(params, line[start:i])
			start = i + 1
		case c == ':':
			if nameEnd < 0 {
				return strings.ToUpper(line[:i]), nil, line[i+1:]
			}
			params = append(params, line[start:i])
			return strings.ToUpper(line[:nameEnd]), params, line[i+1:]
		}
	}
	return strings.ToUpper(line), nil, ""
}

func joinProp(name string, params []string, value string) string {
	var b strings.Builder
	b.WriteString(name)
	for _, p := range params {
		b.WriteByte(';')
		b.WriteString(p)
	}
	b.WriteByte(':')
	b.WriteString(value)
	return b.String()
}

// paramValue 取参数值（去引号）；不存在返回 ""。
func paramValue(params []string, key string) string {
	for _, p := range params {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, key) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// setParam 设置（或追加）参数；value 为空则删除。
func setParam(params []string, key, value string) []string {
	out := params[:0:0]
	done := false
	for _, p := range params {
		if k, _, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, key) {
			if value != "" && !done {
				out = append(out, key+"="+value)
			}
			done = true
			continue
		}
		out = append(out, p)
	}
	if !done && value != "" {
		out = append(out, key+"="+value)
	}
	return out
}

// vevent 是一个 VEVENT 组件在逻辑行里的位置与其关键属性。
type vevent struct {
	start, end   int // lines[start]=BEGIN:VEVENT, lines[end]=END:VEVENT
	uid          string
	recurrenceID string
	sequence     int
	organizer    string // 小写地址
	organizerIdx int
	attendees    []attendee
}

type attendee struct {
	idx      int // 逻辑行下标
	addr     string
	partstat string
	agent    string // 大写；空 = SERVER
	status   string // 现有 SCHEDULE-STATUS
}

// parseEvents 列出文档里的全部 VEVENT。
func parseEvents(lines []string) []vevent {
	var out []vevent
	depth := 0
	cur := -1
	for i, l := range lines {
		name, _, value := splitProp(l)
		switch {
		case name == "BEGIN" && strings.EqualFold(value, "VEVENT") && depth == 1:
			out = append(out, vevent{start: i, organizerIdx: -1})
			cur = len(out) - 1
			depth++
			continue
		case name == "BEGIN":
			depth++
			continue
		case name == "END":
			if cur >= 0 && strings.EqualFold(value, "VEVENT") && depth == 2 {
				out[cur].end = i
				cur = -1
			}
			depth--
			continue
		}
		if cur < 0 || depth != 2 {
			continue
		}
		name, params, value := splitProp(l)
		ev := &out[cur]
		switch name {
		case "UID":
			ev.uid = value
		case "RECURRENCE-ID":
			ev.recurrenceID = value
		case "SEQUENCE":
			ev.sequence, _ = strconv.Atoi(strings.TrimSpace(value))
		case "ORGANIZER":
			ev.organizer = normalizeAddress(value)
			ev.organizerIdx = i
		case "ATTENDEE":
			ev.attendees = append(ev.attendees, attendee{
				idx: i, addr: normalizeAddress(value),
				partstat: strings.ToUpper(paramValue(params, "PARTSTAT")),
				agent:    strings.ToUpper(paramValue(params, "SCHEDULE-AGENT")),
				status:   paramValue(params, "SCHEDULE-STATUS"),
			})
		}
	}
	return out
}

// directProps 返回 VEVENT 直属属性（不含嵌套的 VALARM）的规范化行集合，剔除服务器管理类属性。
func directProps(lines []string, ev vevent, ignore map[string]bool) []string {
	var out []string
	depth := 0
	for i := ev.start + 1; i < ev.end; i++ {
		name, params, value := splitProp(lines[i])
		if name == "BEGIN" {
			depth++
			continue
		}
		if name == "END" {
			depth--
			continue
		}
		if depth != 0 {
			continue
		}
		if ignore[name] || strings.HasPrefix(name, "X-FIXTURE-") {
			continue
		}
		if name == "ATTENDEE" {
			params = setParam(params, "SCHEDULE-STATUS", "")
		}
		out = append(out, joinProp(name, params, value))
	}
	sort.Strings(out)
	return out
}

var serverManaged = map[string]bool{"DTSTAMP": true, "LAST-MODIFIED": true, "SEQUENCE": true, "CREATED": true}

// canonicalDoc 返回忽略服务器管理属性与折行 / 顺序差异的规范形态（用于「内容是否真的变了」）。
func canonicalDoc(raw []byte) string {
	lines := unfoldLines(string(raw))
	var b strings.Builder
	events := parseEvents(lines)
	if len(events) == 0 {
		var rest []string
		for _, l := range lines {
			name, _, _ := splitProp(l)
			if serverManaged[name] || name == "REV" || strings.HasPrefix(name, "X-FIXTURE-") {
				continue
			}
			rest = append(rest, l)
		}
		sort.Strings(rest)
		return strings.Join(rest, "\n")
	}
	sort.Slice(events, func(i, j int) bool { return events[i].recurrenceID < events[j].recurrenceID })
	for _, ev := range events {
		b.WriteString(ev.recurrenceID)
		b.WriteByte('\n')
		b.WriteString(strings.Join(directProps(lines, ev, serverManaged), "\n"))
		b.WriteString("\n--\n")
	}
	return b.String()
}

// stampTime 把时间格式化为 iCalendar UTC 时间。
func stampTime(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// rewriteDocument 模拟服务器规范化改写：刷新 DTSTAMP / LAST-MODIFIED（vCard 为 REV）、重排属性顺序、
// 追加服务器 X- 属性。每个 VEVENT / VCARD 内属性按名称排序，VERSION / UID 在前，嵌套组件在后。
func rewriteDocument(kind string, raw []byte, now time.Time, n int) []byte {
	lines := unfoldLines(string(raw))
	var out []string
	stamp := stampTime(now)
	if kind == KindContacts {
		var props []string
		for _, l := range lines {
			name, _, _ := splitProp(l)
			if name == "BEGIN" || name == "END" || name == "REV" || strings.HasPrefix(name, "X-FIXTURE-") {
				continue
			}
			props = append(props, l)
		}
		sort.SliceStable(props, func(i, j int) bool { return propRank(props[i]) < propRank(props[j]) })
		out = append(out, "BEGIN:VCARD")
		out = append(out, props...)
		out = append(out, "REV:"+stamp, "X-FIXTURE-REWRITE:"+strconv.Itoa(n), "END:VCARD")
		return joinLines(out)
	}
	events := parseEvents(lines)
	pos := 0
	for _, ev := range events {
		out = append(out, lines[pos:ev.start+1]...)
		var props, nested []string
		depth := 0
		for i := ev.start + 1; i < ev.end; i++ {
			name, _, _ := splitProp(lines[i])
			if name == "BEGIN" {
				depth++
			}
			if depth > 0 {
				nested = append(nested, lines[i])
				if name == "END" {
					depth--
				}
				continue
			}
			if name == "DTSTAMP" || name == "LAST-MODIFIED" || strings.HasPrefix(name, "X-FIXTURE-") {
				continue
			}
			props = append(props, lines[i])
		}
		sort.SliceStable(props, func(i, j int) bool { return propRank(props[i]) < propRank(props[j]) })
		out = append(out, props...)
		out = append(out, "DTSTAMP:"+stamp, "LAST-MODIFIED:"+stamp, "X-FIXTURE-REWRITE:"+strconv.Itoa(n))
		out = append(out, nested...)
		out = append(out, lines[ev.end])
		pos = ev.end + 1
	}
	out = append(out, lines[pos:]...)
	return joinLines(out)
}

// propRank 给属性排序：VERSION / UID 最前，其余按名称。
func propRank(line string) string {
	name, _, _ := splitProp(line)
	switch name {
	case "VERSION":
		return "0"
	case "UID":
		return "1"
	}
	return "2" + name
}

// setEventSequence 设置某个 VEVENT 的 SEQUENCE（不存在则追加）。返回新逻辑行与该事件新的 end 偏移。
func setEventSequence(lines []string, ev vevent, seq int) []string {
	for i := ev.start + 1; i < ev.end; i++ {
		if name, _, _ := splitProp(lines[i]); name == "SEQUENCE" {
			lines[i] = fmt.Sprintf("SEQUENCE:%d", seq)
			return lines
		}
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:ev.end]...)
	out = append(out, fmt.Sprintf("SEQUENCE:%d", seq))
	out = append(out, lines[ev.end:]...)
	return out
}

// looksLikeCalendar / looksLikeVCard 只做结构校验（BEGIN/END 成对、关键属性存在）。
func looksLikeCalendar(raw []byte) bool {
	lines := unfoldLines(string(raw))
	if len(lines) < 2 || !strings.EqualFold(lines[0], "BEGIN:VCALENDAR") || !strings.EqualFold(lines[len(lines)-1], "END:VCALENDAR") {
		return false
	}
	depth := 0
	hasEvent := false
	for _, l := range lines {
		name, _, value := splitProp(l)
		switch name {
		case "BEGIN":
			depth++
			if strings.EqualFold(value, "VEVENT") {
				hasEvent = true
			}
		case "END":
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0 && hasEvent
}

func looksLikeVCard(raw []byte) bool {
	lines := unfoldLines(string(raw))
	if len(lines) < 3 || !strings.EqualFold(lines[0], "BEGIN:VCARD") || !strings.EqualFold(lines[len(lines)-1], "END:VCARD") {
		return false
	}
	for _, l := range lines {
		if name, _, _ := splitProp(l); name == "VERSION" {
			return true
		}
	}
	return false
}

// docUID 取文档 UID（日历取第一个 VEVENT 的 UID；vCard 取 UID 属性）。
func docUID(kind string, raw []byte) string {
	lines := unfoldLines(string(raw))
	if kind == KindCalendar {
		for _, ev := range parseEvents(lines) {
			if ev.uid != "" {
				return ev.uid
			}
		}
		return ""
	}
	for _, l := range lines {
		if name, _, value := splitProp(l); name == "UID" {
			return value
		}
	}
	return ""
}
