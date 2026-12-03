package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	ci "github.com/bushixiucai/urmail/internal/conversationindex"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type indexedHTTPFixture struct {
	*selectionFixture
	stamps       map[string]webmail.ConversationStamp
	fetched      [][]uint32
	summaryError error
}

func (f *indexedHTTPFixture) ConversationStamp(_ context.Context, folder string) (webmail.ConversationStamp, error) {
	return f.stamps[folder], nil
}
func (f *indexedHTTPFixture) ConversationSummaries(_ context.Context, folder string, validity uint32, uids []uint32, _ bool) ([]webmail.MessageSummary, error) {
	if f.summaryError != nil {
		return nil, f.summaryError
	}
	f.fetched = append(f.fetched, uids)
	rows := make([]webmail.MessageSummary, len(uids))
	for i, uid := range uids {
		rows[i] = webmail.MessageSummary{UID: uid, UIDValidity: validity}
	}
	return rows, nil
}
func TestIndexedConversationHTTPPostgres(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	_, e := platform.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('http','http');INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'http','http','active');INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'example.test','active','x',now());INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'alice','alice@example.test','x')`)
	if e != nil {
		t.Fatal(e)
	}
	owner := webmail.Session{TokenHash: "conversation-http-fixture", TenantID: 1, MailboxID: 1, Address: "alice@example.test", ExpiresAt: time.Now().Add(time.Hour)}
	stamp := ci.Stamp{GUID: strings.Repeat("a", 32), Validity: 9, Next: 4, Count: 3, Modseq: 5}
	sent := ci.Stamp{GUID: strings.Repeat("b", 32), Validity: 19, Next: 2, Count: 1, Modseq: 3}
	inbox := ci.Folder{Name: "INBOX", Before: &stamp, After: &stamp, Flags: []ci.FlagRow{{UID: 1, Flags: []string{}}, {UID: 2, Flags: []string{}}, {UID: 3, Flags: []string{}}}, Headers: []ci.Header{
		{UID: 1, MessageID: "<parent@example.test>", Date: "Tue, 1 Dec 2026 09:00:00 +0000"},
		{UID: 2, MessageID: "<single@example.test>"},
		{UID: 3, References: "<parent@example.test>", Date: "Tue, 1 Dec 2026 11:00:00 +0000"},
	}}
	sentFolder := ci.Folder{Name: "Sent", Before: &sent, After: &sent, Flags: []ci.FlagRow{{UID: 1, Flags: []string{}}}, Headers: []ci.Header{{UID: 1, References: "<parent@example.test>", Date: "Tue, 1 Dec 2026 10:00:00 +0000"}}}
	o := ci.Owner{TenantID: 1, MailboxID: 1}
	snap := ci.Snapshot{Owner: o, Address: owner.Address, Folders: []ci.Folder{inbox, sentFolder}}
	if e = ci.Sync(ctx, platform, snap); e != nil {
		t.Fatal(e)
	}
	if e = ci.Enable(ctx, platform, o, "INBOX", true); e != nil {
		t.Fatal(e)
	}
	client := &indexedHTTPFixture{selectionFixture: &selectionFixture{managedFolderFixture: &managedFolderFixture{fakeIMAPClient: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}, {Name: "Sent", Flags: []string{`\Sent`}}}}}, matches: map[string][]uint32{"INBOX": {1}}}, stamps: map[string]webmail.ConversationStamp{"INBOX": {Validity: 9, Count: 3, Next: 4, Modseq: 5}, "Sent": {Validity: 19, Count: 1, Next: 2, Modseq: 3}}}
	vault := webmail.NewMemoryVault()
	if e = vault.PutSession(owner, "fixture"); e != nil {
		t.Fatal(e)
	}
	native := &MailboxNativeHandler{Enabled: true, ConversationPool: app, ConversationFilters: &ConversationFilters{}, Auth: fakeMailboxAuth{}, Sessions: &fakeMailboxSessions{}, Vault: vault, Dialer: &fakeDialer{wantAddress: owner.Address, client: client}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, owner)
		c.Set(middleware.ContextMailboxTokenHash, owner.TokenHash)
	})
	router.GET("/folders/:name/messages", native.ListMessages)
	router.GET("/folders/:name/messages/:uid/thread", native.ThreadMembers)
	RegisterMailboxSelectionRoutes(router.Group(""), native, false)
	request := func(path string, body any, status int, dest any) {
		t.Helper()
		method := http.MethodGet
		var raw []byte
		if body != nil {
			method = http.MethodPost
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if dest != nil {
			if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
				t.Fatal(err)
			}
		}
	}
	type page struct {
		Mode     string `json:"conversation_mode"`
		Next     string `json:"next_page_token"`
		Revision int64  `json:"conversation_revision"`
		Reset    bool   `json:"cursor_reset"`
		Total    int
		Physical int              `json:"total_messages"`
		Rows     []indexedMessage `json:"messages"`
	}
	base := "/folders/INBOX/messages?conversations=1&thread=1&sort=date&limit=1"
	var first page
	request(base, nil, 200, &first)
	if first.Mode != "indexed" || len(first.Rows) != 1 || first.Rows[0].UID != 3 || first.Rows[0].Count != 2 || first.Rows[0].Unread != 2 || first.Total != 2 || first.Physical != 3 || first.Next == "" || len(client.queries) != 0 || len(client.fetched) != 1 || len(client.fetched[0]) != 1 {
		t.Fatalf("first=%+v searches=%v hydration=%v", first, client.queries, client.fetched)
	}
	group := first.Rows[0].ConversationID
	client.summaryError = webmail.ErrConversationChanged
	request(base+"&page_token="+first.Next, nil, 409, nil)
	client.summaryError = nil
	var second page
	request(base+"&page_token="+first.Next, nil, 200, &second)
	if second.Reset || len(second.Rows) != 1 || second.Rows[0].UID != 2 || second.Next != "" {
		t.Fatalf("second=%+v", second)
	}
	var filtered page
	request(base+"&q=is:unseen", nil, 200, &filtered)
	if filtered.Total != 1 || filtered.Physical != 1 || filtered.Rows[0].UID != 1 || filtered.Rows[0].Count != 1 {
		t.Fatalf("filtered=%+v", filtered)
	}
	req := selectionScope{Folder: "INBOX", Query: "is:unseen", ConversationIDs: []string{group}, Validity: 9, Revision: first.Revision, Probe: &selectionRef{Folder: "INBOX", UID: 3, Validity: 9}}
	var preview struct {
		Count    int
		Contains bool `json:"contains_probe"`
		Scope    bool `json:"conversation_scope"`
	}
	request("/selections", req, 200, &preview)
	if !preview.Scope || preview.Count != 1 || preview.Contains || len(client.queries) != 1 {
		t.Fatalf("preview=%+v searches=%v", preview, client.queries)
	}
	req.Revision++
	request("/selections", req, 409, nil)
	req.Revision--
	req.Validity++
	request("/selections", req, 409, nil)
	var members struct {
		Total  int
		Unread int                      `json:"unread_count"`
		Rows   []webmail.MessageSummary `json:"messages"`
		Newest string
	}
	thread := fmt.Sprintf("/folders/INBOX/messages/1/thread?limit=1&conversation_id=%s&uid_validity=9", group)
	request(thread, nil, 200, &members)
	if members.Total != 3 || members.Unread != 2 || len(members.Rows) != 1 || members.Rows[0].UID != 1 || members.Rows[0].Folder != "INBOX" {
		t.Fatalf("members=%+v", members)
	}
	request(thread+"&after="+members.Newest, nil, 200, &members)
	if members.Rows[0].Folder != "Sent" || members.Rows[0].UIDValidity != 19 {
		t.Fatalf("sent=%+v", members)
	}
	live := client.stamps["INBOX"]
	live.Modseq++
	client.stamps["INBOX"] = live
	request(base+"&page_token="+first.Next, nil, 409, nil)
	request(base, nil, 409, nil)
	live.Validity++
	client.stamps["INBOX"] = live
	var fallback page
	request(base, nil, 200, &fallback)
	if fallback.Mode != "individual" || !fallback.Reset || client.lastListOpts.Thread {
		t.Fatalf("fallback=%+v", fallback)
	}
}
