package carddav

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/store"
)

func TestCardDAVExternalSourceRevocationPG(t *testing.T) {
	f := newCarddavFixture(t)
	ctx := t.Context()
	var writes atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "REPORT" {
			writes.Add(1)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		user, password, ok := r.BasicAuth()
		if !ok || user != "member" || password != "test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		name := strings.Trim(r.URL.Path, "/")
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = fmt.Fprintf(w, `<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav"><D:response><D:href>/%s/item.vcf</D:href><D:propstat><D:prop><C:address-data><![CDATA[BEGIN:VCARD
VERSION:3.0
FN:%s
UID:shared-upstream-id
END:VCARD]]></C:address-data></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`, name, name)
	}))
	defer upstream.Close()
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	sources := davsource.Service{Pool: f.pool, Secrets: box, Client: davsource.Client{HTTP: upstream.Client()}}
	p := appcollab.Principal{TenantID: f.tenant, MailboxID: f.mailboxA}
	bind := func(name string) davsource.Source {
		t.Helper()
		source, err := sources.Bind(ctx, p, name, davsource.Collection{Kind: davsource.Contacts, URL: upstream.URL + "/" + name + "/", Username: "member", Password: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return source
	}
	first := bind("alpha")
	_ = bind("bravo")
	base := "/api/v1/carddav/" + strconv.FormatInt(f.mailboxA, 10) + "/"
	card := "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Native\r\nEND:VCARD\r\n"
	request := func(method, path, body string, headers map[string]string, status int) string {
		t.Helper()
		response := f.do(t, method, path, body, headers, true)
		defer func() { _ = response.Body.Close() }()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s %s: %d, %v: %s", method, path, response.StatusCode, err, raw)
		}
		return string(raw)
	}
	request(http.MethodPut, base+"native.vcf", card, nil, http.StatusCreated)
	handles := map[string]string{}
	rows, err := f.queries.PlatformListContacts(ctx, store.PlatformListContactsParams{TenantID: f.tenant, MailboxID: f.mailboxA, PageLimit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		handles[row.DisplayName] = base + strconv.FormatInt(row.ID, 10) + ".vcf"
	}
	if len(handles) != 3 {
		t.Fatalf("want three distinct contacts across upstream collections, got %v", handles)
	}
	discovery := request("PROPFIND", "/api/v1/carddav/", `<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav"><D:prop><C:addressbook-home-set/><D:resourcetype/></D:prop></D:propfind>`, map[string]string{"Depth": "1"}, http.StatusMultiStatus)
	if !strings.Contains(discovery, "<C:addressbook-home-set>") || !strings.Contains(discovery, base) || !strings.Contains(discovery, "<C:addressbook/>") {
		t.Fatalf("incomplete home discovery: %s", discovery)
	}
	sync := func(token string) string {
		t.Helper()
		body := `<D:sync-collection xmlns:D="DAV:"><D:sync-token>` + token + `</D:sync-token><D:sync-level>1</D:sync-level></D:sync-collection>`
		return request("REPORT", base, body, nil, http.StatusMultiStatus)
	}
	initial := sync("")
	for name, href := range handles {
		if !strings.Contains(initial, href) || !strings.Contains(initial, "FN:"+name) {
			t.Fatalf("initial download missing %s", name)
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		request(method, handles["alpha"], card, nil, http.StatusForbidden)
	}
	if writes.Load() != 0 {
		t.Fatal("downstream write reached upstream")
	}
	if err := sources.Revoke(ctx, p, first.ID); err != nil {
		t.Fatal(err)
	}
	delta := sync(tokenFrom(initial))
	if strings.Count(delta, "<D:response>") != 1 || !strings.Contains(delta, handles["alpha"]) || !strings.Contains(delta, "404 Not Found") {
		t.Fatalf("wrong revocation delta: %s", delta)
	}
	for _, name := range []string{"Native", "bravo"} {
		if !strings.Contains(request(http.MethodGet, handles[name], "", nil, http.StatusOK), "FN:"+name) {
			t.Fatalf("surviving %s unavailable", name)
		}
	}
	request(http.MethodGet, handles["alpha"], "", nil, http.StatusNotFound)
}
