// Package davsource mirrors mailbox-owned CalDAV and CardDAV collections.
package davsource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

// Supported DAV collection kinds and snapshot limits.
const (
	Calendar       = "calendar"
	Contacts       = "contacts"
	maxReportBytes = 16 << 20
	maxReportItems = 2500
)

// Errors reported when an external collection cannot be read safely.
var (
	ErrInvalid     = errors.New("invalid DAV source")
	ErrForbidden   = errors.New("DAV source rejected the credentials")
	ErrIncomplete  = errors.New("DAV source returned an incomplete snapshot")
	ErrUnavailable = errors.New("DAV source is unreachable")
)

const calendarQuery = `<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop><d:getetag/><c:calendar-data/></d:prop>
  <c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"/></c:comp-filter></c:filter>
</c:calendar-query>`

const contactsQuery = `<c:addressbook-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav">
  <d:prop><d:getetag/><c:address-data/></d:prop>
</c:addressbook-query>`

// Collection identifies an upstream DAV resource and its credentials.
type Collection struct {
	Kind     string
	URL      string
	Username string
	Password string
}

// Item is a normalized resource in a complete snapshot.
type Item struct {
	Key     string
	Digest  string
	Event   *collab.Event
	Contact *collab.Contact
}

// Client retrieves read-only snapshots from a DAV server.
type Client struct {
	HTTP *http.Client
}

var (
	defaultHTTPOnce   sync.Once
	defaultHTTPClient *http.Client
)

func defaultClient() *http.Client {
	defaultHTTPOnce.Do(func() {
		defaultHTTPClient = (&ssrf.Guard{}).NewHTTPClient(25 * time.Second)
	})
	return defaultHTTPClient
}

// NewClient constructs a DAV client backed by a shared SSRF-guarded HTTP client.
func NewClient() Client {
	return Client{HTTP: defaultClient()}
}

// Fetch retrieves a complete collection snapshot, or returns an error without
// yielding a partial list that a caller could mistake for upstream deletions.
func collectionURL(source Collection) (*url.URL, error) {
	base, err := url.Parse(strings.TrimSpace(source.URL))
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.RawQuery != "" || base.Fragment != "" || len(source.Username) > 512 || len(source.Password) > 4096 {
		return nil, ErrInvalid
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
		if base.RawPath != "" {
			base.RawPath += "/"
		}
	}
	return base, nil
}

// Fetch validates and reads a complete snapshot of the upstream collection.
func (c Client) Fetch(ctx context.Context, source Collection) ([]Item, error) {
	base, err := collectionURL(source)
	if err != nil {
		return nil, err
	}
	query := ""
	switch source.Kind {
	case Calendar:
		query = calendarQuery
	case Contacts:
		query = contactsQuery
	default:
		return nil, ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, "REPORT", base.String(), strings.NewReader(query))
	if err != nil {
		return nil, ErrInvalid
	}
	if source.Username != "" || source.Password != "" {
		req.SetBasicAuth(source.Username, source.Password)
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	client := c.HTTP
	if client == nil {
		client = defaultClient()
	}
	bounded := *client
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := bounded.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrForbidden
	case http.StatusMultiStatus:
	default:
		return nil, fmt.Errorf("%w (HTTP %d)", ErrUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReportBytes+1))
	if err != nil || len(body) > maxReportBytes {
		return nil, ErrIncomplete
	}
	return parseReport(base, source.Kind, body)
}

func parseReport(base *url.URL, kind string, body []byte) ([]Item, error) {
	var report struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Href       string `xml:"DAV: href"`
			Status     string `xml:"DAV: status"`
			Properties []struct {
				Status string `xml:"DAV: status"`
				Prop   struct {
					Event   string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
					Contact string `xml:"urn:ietf:params:xml:ns:carddav address-data"`
				} `xml:"DAV: prop"`
			} `xml:"DAV: propstat"`
		} `xml:"DAV: response"`
	}
	if err := xml.Unmarshal(body, &report); err != nil || len(report.Responses) > maxReportItems {
		return nil, ErrIncomplete
	}
	seen := make(map[string]bool, len(report.Responses))
	items := make([]Item, 0, len(report.Responses))
	for _, response := range report.Responses {
		href, err := base.Parse(strings.TrimSpace(response.Href))
		if err != nil || href.Scheme != base.Scheme || href.Host != base.Host ||
			!strings.HasPrefix(href.Path, base.Path) || href.RawQuery != "" || href.Fragment != "" || href.User != nil {
			return nil, ErrIncomplete
		}
		if href.Path == base.Path {
			continue
		}
		key := href.EscapedPath()
		if seen[key] || len(key) > 2048 {
			return nil, ErrIncomplete
		}
		seen[key] = true
		var raw string
		for _, stat := range response.Properties {
			parts := strings.Fields(stat.Status)
			if len(parts) < 2 || parts[1] != "200" {
				continue
			}
			if kind == Calendar {
				raw = stat.Prop.Event
			} else {
				raw = stat.Prop.Contact
			}
			if raw != "" {
				break
			}
		}
		if raw == "" {
			return nil, ErrIncomplete
		}
		item, err := parseItem(kind, key, raw)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func parseItem(kind, key, raw string) (Item, error) {
	sum := sha256.Sum256([]byte(raw))
	item := Item{Key: key, Digest: hex.EncodeToString(sum[:])}
	if kind == Calendar {
		event, err := collab.ParseICalendar(raw)
		if err != nil {
			return Item{}, ErrIncomplete
		}
		item.Event = &event
	} else {
		contact, err := collab.ParseVCard(raw)
		if err != nil {
			return Item{}, ErrIncomplete
		}
		item.Contact = &contact
	}
	return item, nil
}
