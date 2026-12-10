package eas

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestActiveSyncDAVMirrorLifecyclePG(t *testing.T) {
	f := newPGFixture(t)
	ctx := t.Context()
	owner := appcollab.Principal{TenantID: f.tenant, MailboxID: f.mailboxA}
	r, _ := newEASRouter(t, f, webmail.Session{TenantID: f.tenant, MailboxID: f.mailboxA})
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	end := start.Add(time.Hour)
	var updated, writes atomic.Bool
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "REPORT" {
			writes.Store(true)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		username, password, ok := req.BasicAuth()
		if !ok || username != "member" || password != "fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		if len(parts) != 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		title := parts[0] + " " + parts[1]
		if updated.Load() && parts[0] == "alpha" {
			title += " updated"
		}
		prop, data, ext := "address-data", "BEGIN:VCARD\nVERSION:3.0\nUID:shared\nFN:"+title+"\nEND:VCARD", "vcf"
		ns := "urn:ietf:params:xml:ns:carddav"
		if parts[1] == davsource.Calendar {
			ns, prop, ext = "urn:ietf:params:xml:ns:caldav", "calendar-data", "ics"
			data = fmt.Sprintf("BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VEVENT\nUID:shared\nDTSTART:%s\nDTEND:%s\nSUMMARY:%s\nEND:VEVENT\nEND:VCALENDAR", start.Format("20060102T150405Z"), end.Format("20060102T150405Z"), title)
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprintf(w, `<d:multistatus xmlns:d="DAV:" xmlns:v="%s"><d:response><d:href>%sitem.%s</d:href><d:propstat><d:prop><v:%s>%s</v:%s></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`, ns, req.URL.Path, ext, prop, html.EscapeString(data), prop)
	}))
	defer upstream.Close()
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	sources := davsource.Service{Pool: f.platform, Secrets: box, Client: davsource.Client{HTTP: upstream.Client()}}
	native := appcollab.Service{Q: store.New(f.platform.Pool)}
	if _, err = native.CreateContact(ctx, owner, f.book, collab.Contact{DisplayName: "native contacts"}); err != nil {
		t.Fatal(err)
	}
	if _, err = native.CreateEvent(ctx, owner, f.cal, "native-event", collab.Event{Summary: "native calendar", StartsAt: start, EndsAt: end, Status: "confirmed"}); err != nil {
		t.Fatal(err)
	}

	type collection struct {
		name, folder, item, key string
		source                  int64
		folderType              int
		page, field             byte
	}
	all := make([]*collection, 0, 6)
	for _, group := range []string{"native", "alpha", "bravo"} {
		for _, kind := range []string{davsource.Calendar, davsource.Contacts} {
			c := &collection{name: group + " " + kind, key: "0", folderType: folderTypeUserContacts, page: pageContacts, field: tokContactFileAs}
			id, prefix, defaultType := f.book, "ab:", folderTypeContactsDefault
			if kind == davsource.Calendar {
				id, prefix, defaultType = f.cal, "cal:", folderTypeCalendarDefault
				c.folderType, c.page, c.field = folderTypeUserCalendar, pageCalendar, tokCalSubject
			}
			if group == "native" {
				c.folderType = defaultType
			} else {
				bound, err := sources.Bind(ctx, owner, c.name, davsource.Collection{Kind: kind, URL: upstream.URL + "/" + group + "/" + kind + "/", Username: "member", Password: "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				id, c.source = bound.CollectionID, bound.ID
			}
			c.folder = prefix + strconv.FormatInt(id, 10)
			all = append(all, c)
		}
	}
	folderRound := func(key string) *Node {
		t.Helper()
		res := decodeResponse(t, postWBXML(t, r, Element(pageFolderHierarchy, tokFolderSync, Text(pageFolderHierarchy, tokFSyncKey, key))))
		if res.ChildText(tokFStatus) != folderSyncSuccess {
			t.Fatalf("FolderSync status %s", res.ChildText(tokFStatus))
		}
		return res
	}
	initial := folderRound("0")
	discovered := map[string]*Node{}
	initialChanges := initial.Child(tokChanges)
	if initialChanges == nil {
		t.Fatal("FolderSync returned no folders")
	}
	for _, change := range initialChanges.Children {
		if change.Token == tokFAdd {
			discovered[change.ChildText(tokFolderID)] = change
		}
	}
	round := func(c *collection, want string, cmds ...*Node) *Node {
		t.Helper()
		col := Element(pageAirSync, tokCollection, Text(pageAirSync, tokSyncKey, c.key), Text(pageAirSync, tokCollectionID, c.folder))
		if len(cmds) > 0 {
			col.Add(Element(pageAirSync, tokCommands, cmds...))
		}
		result := firstCollection(t, syncCollection(t, r, col))
		if got := result.ChildText(tokStatus); got != want {
			t.Fatalf("%s Sync status %s, want %s", c.name, got, want)
		}
		if want == syncStatusSuccess {
			c.key = result.ChildText(tokSyncKey)
		}
		return result
	}
	expectItem := func(c *collection, res *Node, command byte, title string) string {
		t.Helper()
		commands := commandChildren(t, res)
		if len(commands) != 1 || commands[0].Token != command || commands[0].Child(tokApplicationData) == nil || commands[0].Child(tokApplicationData).ChildText(c.field) != title {
			t.Fatalf("%s did not deliver %s: %+v", c.name, title, commands)
		}
		return commands[0].ChildText(tokServerID)
	}
	for _, c := range all {
		folder := discovered[c.folder]
		if folder == nil || folder.ChildText(tokType) != strconv.Itoa(c.folderType) || (c.source != 0 && folder.ChildText(tokDisplayName) != c.name) {
			t.Fatalf("missing or incorrectly classified folder %s: %+v", c.name, folder)
		}
		c.item = expectItem(c, round(c, syncStatusSuccess), tokAdd, c.name)
		if c.item == "" {
			t.Fatal("missing item ID", c.name)
		}
	}

	updated.Store(true)
	for _, c := range all {
		if !strings.HasPrefix(c.name, "alpha ") {
			continue
		}
		if err := sources.Refresh(ctx, owner, c.source); err != nil {
			t.Fatal(err)
		}
		if id := expectItem(c, round(c, syncStatusSuccess), tokChange, c.name+" updated"); id != c.item {
			t.Fatalf("item ID changed %s to %s", c.item, id)
		}
		data := contactAppData(collab.Contact{DisplayName: "device add"})
		if c.page == pageCalendar {
			data = calendarAppData(collab.Event{Summary: "device add", StartsAt: start, EndsAt: end, Status: "confirmed"}, time.Time{}, nil, "device-uid")
		}
		res := round(c, syncStatusSuccess,
			Element(pageAirSync, tokAdd, Text(pageAirSync, tokClientID, "client-"+c.folder), data),
			Element(pageAirSync, tokChange, Text(pageAirSync, tokServerID, c.item), Element(pageAirSync, tokApplicationData, Text(c.page, c.field, "device change"))),
			Element(pageAirSync, tokDelete, Text(pageAirSync, tokServerID, c.item)))
		replies := res.Child(tokResponses)
		if replies == nil || len(replies.Children) != 3 {
			t.Fatalf("%s missing command responses", c.name)
		}
		for _, cmd := range []byte{tokAdd, tokChange, tokDelete} {
			reply := replies.Child(cmd)
			if reply == nil || reply.ChildText(tokStatus) != syncStatusConflict {
				t.Fatalf("%s command %d should refuse writes: %+v", c.name, cmd, reply)
			}
		}
		c.key = "0"
		if id := expectItem(c, round(c, syncStatusSuccess), tokAdd, c.name+" updated"); id != c.item {
			t.Fatal("read-only item changed after device write")
		}
		if err := sources.Revoke(ctx, owner, c.source); err != nil {
			t.Fatal(err)
		}
	}
	if writes.Load() {
		t.Fatal("device write reached upstream DAV")
	}
	delta := folderRound(initial.ChildText(tokFSyncKey))
	changes := delta.Child(tokChanges)
	if changes == nil || changes.ChildText(tokFCount) != "2" {
		t.Fatalf("expected precisely two FolderSync deletes: %+v", changes)
	}
	removed := map[string]bool{}
	for _, entry := range changes.Children {
		if entry.Token == tokFDelete {
			removed[entry.ChildText(tokFolderID)] = true
		}
	}
	for _, c := range all {
		if strings.HasPrefix(c.name, "alpha ") {
			if !removed[c.folder] {
				t.Fatalf("revoked folder still visible: %s", c.name)
			}
			round(c, syncStatusObjectDeleted)
			continue
		}
		if removed[c.folder] {
			t.Fatal("surviving folder removed", c.name)
		}
		if changes := commandChildren(t, round(c, syncStatusSuccess)); len(changes) != 0 {
			t.Fatalf("surviving %s changed: %+v", c.name, changes)
		}
		c.key = "0"
		if id := expectItem(c, round(c, syncStatusSuccess), tokAdd, c.name); id != c.item {
			t.Fatal("surviving item ID changed", c.name)
		}
	}
	if res := folderRound(delta.ChildText(tokFSyncKey)); res.Child(tokChanges) != nil {
		t.Fatal("folder removals repeated")
	}
}
