package davadapter

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
)

const (
	nsDAV    = "DAV:"
	nsCalDAV = "urn:ietf:params:xml:ns:caldav"
	nsCS     = "http://calendarserver.org/ns/"

	maxXMLDepth = 24
	maxXMLNodes = 150000
)

// xnode 是有界 XML DOM 的一个元素。
type xnode struct {
	name  xml.Name
	attrs []xml.Attr
	text  string
	kids  []*xnode
}

var errXML = errors.New("davadapter: invalid XML")

// parseXMLDoc 把不可信的 XML 解析为有界 DOM：限制嵌套深度与节点总数；拒绝带实体声明的 DOCTYPE
// （Go 的解码器本就不展开自定义实体，这里再多一道闸，避免「十亿笑声」类放大）。
func parseXMLDoc(data []byte) (*xnode, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errXML
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	var (
		root  *xnode
		stack []*xnode
		nodes int
	)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			nodes++
			if nodes > maxXMLNodes || len(stack) >= maxXMLDepth {
				return nil, errXML
			}
			n := &xnode{name: t.Name, attrs: append([]xml.Attr(nil), t.Attr...)}
			switch {
			case len(stack) > 0:
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			case root == nil:
				root = n
			default:
				return nil, errXML
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errXML
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		case xml.Directive:
			if bytes.Contains(bytes.ToUpper(t), []byte("ENTITY")) {
				return nil, errXML
			}
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, errXML
	}
	return root, nil
}

func (n *xnode) child(space, local string) *xnode {
	if n == nil {
		return nil
	}
	for _, c := range n.kids {
		if c.name.Space == space && c.name.Local == local {
			return c
		}
	}
	return nil
}

func (n *xnode) children(space, local string) []*xnode {
	if n == nil {
		return nil
	}
	var out []*xnode
	for _, c := range n.kids {
		if c.name.Space == space && c.name.Local == local {
			out = append(out, c)
		}
	}
	return out
}

func (n *xnode) attr(local string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func (n *xnode) trimmed() string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.text)
}

// ---- multistatus ----

// propstat 是一组共享同一状态的属性。
type propstat struct {
	status int
	props  []*xnode
}

// msResponse 是 multistatus 的一个 response（href 已展开：多 href 的 status-only 响应拆成多条）。
type msResponse struct {
	href      string
	status    int // response 级状态（status-only 响应，如 sync-collection 的 404 / 507）
	propstats []propstat
}

// prop 返回 2xx propstat 里的属性节点。
func (r *msResponse) prop(space, local string) (*xnode, bool) {
	for _, ps := range r.propstats {
		if ps.status < 200 || ps.status >= 300 {
			continue
		}
		for _, p := range ps.props {
			if p.name.Space == space && p.name.Local == local {
				return p, true
			}
		}
	}
	return nil, false
}

// multistatus 是解析后的 207 响应。
type multistatus struct {
	responses []msResponse
	syncToken string
}

// parseStatusLine 解析 "HTTP/1.1 404 Not Found" 的状态码；失败返回 0。
func parseStatusLine(s string) int {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) < 2 {
		return 0
	}
	n, err := strconv.Atoi(f[1])
	if err != nil || n < 100 || n > 599 {
		return 0
	}
	return n
}

func parseMultistatus(body []byte) (*multistatus, error) {
	root, err := parseXMLDoc(body)
	if err != nil || root.name.Space != nsDAV || root.name.Local != "multistatus" {
		return nil, errXML
	}
	ms := &multistatus{syncToken: root.child(nsDAV, "sync-token").trimmed()}
	for _, rn := range root.children(nsDAV, "response") {
		var hrefs []string
		for _, h := range rn.children(nsDAV, "href") {
			if v := h.trimmed(); v != "" {
				hrefs = append(hrefs, v)
			}
		}
		if len(hrefs) == 0 {
			return nil, errXML
		}
		status := 0
		if st := rn.child(nsDAV, "status"); st != nil {
			status = parseStatusLine(st.text)
			if status == 0 {
				return nil, errXML
			}
		}
		var pss []propstat
		for _, pn := range rn.children(nsDAV, "propstat") {
			ps := propstat{status: parseStatusLine(pn.child(nsDAV, "status").trimmed())}
			if ps.status == 0 {
				return nil, errXML
			}
			if p := pn.child(nsDAV, "prop"); p != nil {
				ps.props = p.kids
			}
			pss = append(pss, ps)
		}
		for _, h := range hrefs {
			ms.responses = append(ms.responses, msResponse{href: h, status: status, propstats: pss})
		}
		if len(ms.responses) > maxMultistatusResponses {
			return nil, errTooManyRows
		}
	}
	return ms, nil
}

// maxMultistatusResponses 与只读镜像的条目上限一致（davsource.MaxListItems），多留 1 个给集合自身。
const maxMultistatusResponses = davsource.MaxListItems + 1

// ---- 请求体 ----

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

const (
	hdrXML = `<?xml version="1.0" encoding="utf-8"?>` + "\n"

	propfindCollection = hdrXML + `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/"><d:prop>` +
		`<d:resourcetype/><d:current-user-privilege-set/><d:supported-report-set/><cs:getctag/><d:sync-token/>` +
		`<c:supported-calendar-component-set/><c:max-resource-size/><d:current-user-principal/><d:owner/>` +
		`</d:prop></d:propfind>`

	propfindCursor = hdrXML + `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop>` +
		`<cs:getctag/><d:sync-token/></d:prop></d:propfind>`

	propfindPrincipal = hdrXML + `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop>` +
		`<c:calendar-user-address-set/><c:schedule-outbox-URL/><c:schedule-inbox-URL/>` +
		`</d:prop></d:propfind>`

	propfindETag = hdrXML + `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><d:resourcetype/></d:prop></d:propfind>`

	// VEVENT 过滤：VTODO / VJOURNAL 之类的资源不进入列表（本适配器只同步事件）。
	calendarQueryETags = hdrXML + `<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/></d:prop>` +
		`<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"/></c:comp-filter></c:filter></c:calendar-query>`
)

func syncCollectionBody(token string, limit int) string {
	var b strings.Builder
	b.WriteString(hdrXML + `<d:sync-collection xmlns:d="DAV:"><d:sync-token>`)
	b.WriteString(xmlEscape(token))
	b.WriteString(`</d:sync-token><d:sync-level>1</d:sync-level>`)
	if limit > 0 {
		b.WriteString(`<d:limit><d:nresults>` + strconv.Itoa(limit) + `</d:nresults></d:limit>`)
	}
	b.WriteString(`<d:prop><d:getetag/></d:prop></d:sync-collection>`)
	return b.String()
}

func multigetBody(hrefs []string) string {
	var b strings.Builder
	b.WriteString(hdrXML + `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><d:getlastmodified/><c:calendar-data/></d:prop>`)
	for _, h := range hrefs {
		b.WriteString(`<d:href>` + xmlEscape(h) + `</d:href>`)
	}
	b.WriteString(`</c:calendar-multiget>`)
	return b.String()
}
