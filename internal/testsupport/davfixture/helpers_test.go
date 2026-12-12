package davfixture

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type dresp struct {
	code   int
	header http.Header
	body   string
}

// noRedirectClient 返回信任夹具证书、不跟随重定向的客户端。
func noRedirectClient(fx *Server) *http.Client {
	c := *fx.HTTPClient()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func do(t testing.TB, fx *Server, method, path string, hdr map[string]string, body string) dresp {
	t.Helper()
	r, err := doErr(fx, method, path, hdr, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return r
}

func doErr(fx *Server, method, path string, hdr map[string]string, body string) (dresp, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, fx.URL()+path, strings.NewReader(body))
	if err != nil {
		return dresp{}, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := noRedirectClient(fx).Do(req)
	if err != nil {
		return dresp{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return dresp{code: resp.StatusCode, header: resp.Header, body: string(data)}, err
}

func ics(uid, summary string, extra ...string) []byte {
	lines := make([]string, 0, 9+len(extra)+2)
	lines = append(lines, "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//fixture//EN", "BEGIN:VEVENT", "UID:"+uid,
		"DTSTAMP:20261201T100000Z", "DTSTART:20261215T090000Z", "DTEND:20261215T100000Z", "SUMMARY:"+summary)
	lines = append(lines, extra...)
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func vcf(uid, name string) []byte {
	return []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nFN:" + name + "\r\nN:" + name + ";;;;\r\nEND:VCARD\r\n")
}

const reportQueryCal = `<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:calendar-data/></d:prop>` +
	`<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"/></c:comp-filter></c:filter></c:calendar-query>`

func syncReport(token string, limit int) string {
	lim := ""
	if limit > 0 {
		lim = `<d:limit><d:nresults>` + itoa(limit) + `</d:nresults></d:limit>`
	}
	return `<d:sync-collection xmlns:d="DAV:"><d:sync-token>` + token + `</d:sync-token><d:sync-level>1</d:sync-level>` + lim +
		`<d:prop><d:getetag/></d:prop></d:sync-collection>`
}
