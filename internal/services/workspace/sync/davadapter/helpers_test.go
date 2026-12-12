package davadapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

const (
	testUser = "alice"
	testPass = "s3cret-Passw0rd"
	bobAddr  = "bob@remote.example"
)

var testSalt = []byte("davadapter-test-salt")

// env 是一个对夹具服务器的适配器会话。
type env struct {
	t   *testing.T
	ctx context.Context
	fx  *davfixture.Server
	ad  synctypes.SpokeAdapter
	cal *calDAV
}

func newEnv(t *testing.T, opts ...davfixture.Option) *env {
	t.Helper()
	fx := davfixture.New(t, append([]davfixture.Option{davfixture.WithCredentials(testUser, testPass)}, opts...)...)
	return attach(t, fx, testUser, testPass)
}

func attach(t *testing.T, fx *davfixture.Server, user, pass string) *env {
	t.Helper()
	f := NewFactory(Deps{
		HTTP: fx.HTTPClient(),
		Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
			return Credentials{Username: user, Password: pass}, nil
		},
		Salt: func(int64) []byte { return testSalt },
	})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{
		SourceID: 7, CollectionID: 9, Owner: synctypes.Owner{TenantID: 1, MailboxID: 1},
		Kind: synctypes.KindCalendar, Endpoint: fx.CollectionURL(davfixture.KindCalendar), Direction: "both",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return &env{t: t, ctx: t.Context(), fx: fx, ad: ad, cal: ad.(*calDAV)}
}

func ics(uid, summary string, extra ...string) []byte {
	lines := make([]string, 0, 9+len(extra)+2)
	lines = append(lines, "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//t//EN", "BEGIN:VEVENT", "UID:"+uid,
		"DTSTAMP:20261201T100000Z", "DTSTART:20261215T090000Z", "DTEND:20261215T100000Z", "SUMMARY:"+summary)
	lines = append(lines, extra...)
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func (e *env) seed(key string, raw []byte) {
	e.t.Helper()
	e.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: key, Raw: raw})
}

func code(err error) synctypes.ErrorCode {
	var ae *synctypes.AdapterError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func uncertain(err error) bool {
	var ae *synctypes.AdapterError
	return errors.As(err, &ae) && ae.Uncertain
}

func mustCode(t *testing.T, err error, want synctypes.ErrorCode) *synctypes.AdapterError {
	t.Helper()
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) || ae.Code != want {
		t.Fatalf("want %s, got %v", want, err)
	}
	return ae
}

func keysOf(items []synctypes.RemoteItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Key)
	}
	return out
}

func asSet(ss []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range ss {
		m[s] = true
	}
	return m
}

func collPath() string {
	return "/dav/calendars/alice/default/"
}

func newName(n int) string { return fmt.Sprintf("urmail-%016x.ics", n) }

// readAll 翻完 Changes 的所有页（至多 50 页）。
func (e *env) readAll(cursor string, limit int) (items []synctypes.RemoteItem, removed []string, last synctypes.Delta) {
	e.t.Helper()
	for range 50 {
		d, err := e.ad.Changes(e.ctx, cursor, limit)
		if err != nil {
			e.t.Fatalf("Changes(%q): %v", cursor, err)
		}
		if d.CursorReset {
			e.t.Fatalf("unexpected CursorReset at %q", cursor)
		}
		items = append(items, d.Items...)
		removed = append(removed, d.Removed...)
		last = d
		if !d.HasMore {
			return
		}
		cursor = d.NextCursor
	}
	e.t.Fatal("paging did not end")
	return
}
