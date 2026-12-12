package davfixture

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	nsDAV    = "DAV:"
	nsCalDAV = "urn:ietf:params:xml:ns:caldav"
	nsCard   = "urn:ietf:params:xml:ns:carddav"
	nsCS     = "http://calendarserver.org/ns/"
)

// xnode 是请求体的极简 XML 树。
type xnode struct {
	Name     xml.Name
	Attrs    []xml.Attr
	Text     string
	Children []*xnode
}

func (n *xnode) child(space, local string) *xnode {
	for _, c := range n.Children {
		if c.Name.Space == space && c.Name.Local == local {
			return c
		}
	}
	return nil
}

func (n *xnode) attr(local string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

var errEmptyXML = errors.New("empty xml")

// parseXML 解析（至多 maxDepth 层）请求体；空体返回 errEmptyXML。
func parseXML(body []byte) (*xnode, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errEmptyXML
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = true
	var stack []*xnode
	var root *xnode
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xnode{Name: t.Name, Attrs: append([]xml.Attr(nil), t.Attr...)}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Children = append(p.Children, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
			if len(stack) > 32 {
				return nil, io.ErrUnexpectedEOF
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			}
		}
	}
	if root == nil {
		return nil, io.ErrUnexpectedEOF
	}
	return root, nil
}

var prefixes = map[string]string{nsDAV: "d", nsCalDAV: "c", nsCard: "card", nsCS: "cs"}

// qname 返回元素的限定名；未知命名空间用 x: 并就地声明。
func qname(ns, local string) (name, decl string) {
	if p, ok := prefixes[ns]; ok {
		return p + ":" + local, ""
	}
	return "x:" + local, ` xmlns:x="` + xmlEscape(ns) + `"`
}

func elem(ns, local, inner string) string {
	name, decl := qname(ns, local)
	if inner == "" {
		return "<" + name + decl + "/>"
	}
	return "<" + name + decl + ">" + inner + "</" + name + ">"
}

func hrefElem(href string) string { return "<d:href>" + xmlEscape(href) + "</d:href>" }

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

const multistatusOpen = `<?xml version="1.0" encoding="utf-8"?>` +
	`<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:card="urn:ietf:params:xml:ns:carddav" xmlns:cs="http://calendarserver.org/ns/">`

const multistatusClose = `</d:multistatus>`

func statusLine(code int) string {
	return "HTTP/1.1 " + itoa(code) + " " + statusText(code)
}

func statusText(code int) string {
	switch code {
	case 200:
		return "OK"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 507:
		return "Insufficient Storage"
	}
	return "Status"
}

func itoa(i int) string { return strconv.Itoa(i) }

// errorBody 生成 DAV:error 正文。precond 形如 "DAV: need-privileges" / "caldav: valid-calendar-data"。
func errorBody(ns, local string) string {
	return `<?xml version="1.0" encoding="utf-8"?><d:error xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:card="urn:ietf:params:xml:ns:carddav">` +
		elem(ns, local, "") + `</d:error>`
}

// splitResponses 把 multistatus 拆成 头 / response 列表 / 尾。
func splitResponses(body string) (head string, resps []string, tail string) {
	const open, closeTag = "<d:response>", "</d:response>"
	first := strings.Index(body, open)
	if first < 0 {
		return body, nil, ""
	}
	head = body[:first]
	rest := body[first:]
	for {
		i := strings.Index(rest, open)
		if i < 0 {
			break
		}
		j := strings.Index(rest[i:], closeTag)
		if j < 0 {
			break
		}
		end := i + j + len(closeTag)
		resps = append(resps, rest[i:end])
		rest = rest[end:]
	}
	return head, resps, rest
}
