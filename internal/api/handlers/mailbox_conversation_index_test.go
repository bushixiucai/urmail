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
	flags        map[string]map[uint32][]string
	fetched      [][]uint32
	summaryError error
}

func (f *indexedHTTPFixture) ConversationStamp(_ context.Context, folder string) (webmail.ConversationStamp, error) {
	return f.stamps[folder], nil
}
func (f *indexedHTTPFixture) ConversationUIDFlags(_ context.Context, folder string, uids []uint32) (map[uint32][]string, error) {
	out := make(map[uint32][]string, len(uids))
	folderFlags := f.flags[folder]
	for _, uid := range uids {
		cur := folderFlags[uid]
		copied := make([]string, len(cur))
		copy(copied, cur)
		out[uid] = copied
	}
	return out, nil
}
func (f *indexedHTTPFixture) SetFlags(_ context.Context, folder string, uids []uint32, add, remove []string) error {
	if f.flags == nil {
		f.flags = make(map[string]map[uint32][]string)
	}
	folderFlags := f.flags[folder]
	if folderFlags == nil {
		folderFlags = make(map[uint32][]string)
		f.flags[folder] = folderFlags
	}
	removeSet := make(map[string]struct{}, len(remove))
	for _, flag := range remove {
		removeSet[flag] = struct{}{}
	}
	for _, uid := range uids {
		kept := make([]string, 0, len(folderFlags[uid])+len(add))
		seen := make(map[string]struct{})
		for _, flag := range folderFlags[uid] {
			if _, drop := removeSet[flag]; drop {
				continue
			}
			if _, dup := seen[flag]; dup {
				continue
			}
			seen[flag] = struct{}{}
			kept = append(kept, flag)
		}
		for _, flag := range add {
			if _, dup := seen[flag]; dup {
				continue
			}
			seen[flag] = struct{}{}
			kept = append(kept, flag)
		}
		folderFlags[uid] = kept
	}
	st := f.stamps[folder]
	st.Modseq++
	f.stamps[folder] = st
	return nil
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

func TestFlagMessagesInlineConversationSync(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	_, e := platform.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('flag-sync','flag-sync');INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'flag-sync','flag-sync','active');INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'example.test','active','x',now());INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'alice','alice@example.test','x')`)
	if e != nil {
		t.Fatal(e)
	}
	owner := webmail.Session{TokenHash: "conversation-flag-sync-fixture", TenantID: 1, MailboxID: 1, Address: "alice@example.test", ExpiresAt: time.Now().Add(time.Hour)}
	stamp := ci.Stamp{GUID: strings.Repeat("c", 32), Validity: 9, Next: 4, Count: 2, Modseq: 5}
	inbox := ci.Folder{
		Name:   "INBOX",
		Before: &stamp,
		After:  &stamp,
		Flags:  []ci.FlagRow{{UID: 1, Flags: []string{}}, {UID: 2, Flags: []string{}}},
		Headers: []ci.Header{
			{UID: 1, MessageID: "<m1@example.test>", Date: "Tue, 1 Dec 2026 09:00:00 +0000"},
			{UID: 2, References: "<m1@example.test>", Date: "Tue, 1 Dec 2026 10:00:00 +0000"},
		},
	}
	o := ci.Owner{TenantID: 1, MailboxID: 1}
	if e = ci.Sync(ctx, platform, ci.Snapshot{Owner: o, Address: owner.Address, Folders: []ci.Folder{inbox}}); e != nil {
		t.Fatal(e)
	}
	if e = ci.Enable(ctx, platform, o, "INBOX", true); e != nil {
		t.Fatal(e)
	}
	client := &indexedHTTPFixture{
		selectionFixture: &selectionFixture{
			managedFolderFixture: &managedFolderFixture{fakeIMAPClient: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}}},
			matches:              map[string][]uint32{"INBOX": {1, 2}},
		},
		stamps: map[string]webmail.ConversationStamp{"INBOX": {Validity: 9, Count: 2, Next: 4, Modseq: 5}},
		flags:  map[string]map[uint32][]string{"INBOX": {1: {}, 2: {}}},
	}
	vault := webmail.NewMemoryVault()
	if e = vault.PutSession(owner, "fixture"); e != nil {
		t.Fatal(e)
	}
	native := &MailboxNativeHandler{
		Enabled:             true,
		Pool:                platform,
		ConversationPool:    app,
		ConversationFilters: &ConversationFilters{},
		Auth:                fakeMailboxAuth{},
		Sessions:            &fakeMailboxSessions{},
		Vault:               vault,
		Dialer:              &fakeDialer{wantAddress: owner.Address, client: client},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, owner)
		c.Set(middleware.ContextMailboxTokenHash, owner.TokenHash)
	})
	router.POST("/folders/:name/messages/flags", native.FlagMessages)
	router.GET("/folders/:name/messages", native.ListMessages)
	router.GET("/folders/:name/messages/:uid/thread", native.ThreadMembers)

	call := func(method, path string, body any, want int, dest any) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, w.Code, want, w.Body.String())
		}
		if dest != nil {
			if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
				t.Fatal(err)
			}
		}
	}

	call(http.MethodPost, "/folders/INBOX/messages/flags", map[string]any{
		"uids":         []uint32{2},
		"uid_validity": 9,
		"add":          []string{`\Seen`},
		"remove":       []string{},
	}, http.StatusOK, nil)

	var listed struct {
		Mode string `json:"conversation_mode"`
		Rows []struct {
			UID            uint32 `json:"uid"`
			Unread         int    `json:"conversation_unread"`
			ConversationID string `json:"conversation_id"`
		} `json:"messages"`
	}
	call(http.MethodGet, "/folders/INBOX/messages?conversations=1&thread=1&sort=date&limit=10", nil, http.StatusOK, &listed)
	if listed.Mode != "indexed" || len(listed.Rows) != 1 || listed.Rows[0].Unread != 1 || listed.Rows[0].ConversationID == "" {
		t.Fatalf("after inline flag sync list=%+v", listed)
	}

	var thread struct {
		Scope  string `json:"scope"`
		Unread int    `json:"unread_count"`
	}
	call(http.MethodGet, fmt.Sprintf("/folders/INBOX/messages/2/thread?conversation_id=%s&uid_validity=9", listed.Rows[0].ConversationID), nil, http.StatusOK, &thread)
	if thread.Scope != "indexed" || thread.Unread != 1 {
		t.Fatalf("after inline flag sync thread=%+v want indexed unread=1", thread)
	}
}

func TestSelectionApplyInlineConversationSync(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	_, e := platform.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('sel-sync','sel-sync');INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'sel-sync','sel-sync','active');INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'example.test','active','x',now());INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'alice','alice@example.test','x')`)
	if e != nil {
		t.Fatal(e)
	}
	owner := webmail.Session{TokenHash: "conversation-sel-sync-fixture", TenantID: 1, MailboxID: 1, Address: "alice@example.test", ExpiresAt: time.Now().Add(time.Hour)}
	stamp := ci.Stamp{GUID: strings.Repeat("d", 32), Validity: 9, Next: 4, Count: 2, Modseq: 5}
	inbox := ci.Folder{
		Name:   "INBOX",
		Before: &stamp,
		After:  &stamp,
		Flags:  []ci.FlagRow{{UID: 1, Flags: []string{}}, {UID: 2, Flags: []string{}}},
		Headers: []ci.Header{
			{UID: 1, MessageID: "<m1@example.test>", Date: "Tue, 1 Dec 2026 09:00:00 +0000"},
			{UID: 2, References: "<m1@example.test>", Date: "Tue, 1 Dec 2026 10:00:00 +0000"},
		},
	}
	o := ci.Owner{TenantID: 1, MailboxID: 1}
	if e = ci.Sync(ctx, platform, ci.Snapshot{Owner: o, Address: owner.Address, Folders: []ci.Folder{inbox}}); e != nil {
		t.Fatal(e)
	}
	if e = ci.Enable(ctx, platform, o, "INBOX", true); e != nil {
		t.Fatal(e)
	}
	client := &indexedHTTPFixture{
		selectionFixture: &selectionFixture{
			managedFolderFixture: &managedFolderFixture{fakeIMAPClient: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}}},
			matches:              map[string][]uint32{"INBOX": {1, 2}},
		},
		stamps: map[string]webmail.ConversationStamp{"INBOX": {Validity: 9, Count: 2, Next: 4, Modseq: 5}},
		flags:  map[string]map[uint32][]string{"INBOX": {1: {}, 2: {}}},
	}
	vault := webmail.NewMemoryVault()
	if e = vault.PutSession(owner, "fixture"); e != nil {
		t.Fatal(e)
	}
	native := &MailboxNativeHandler{
		Enabled:             true,
		Pool:                platform,
		ConversationPool:    app,
		ConversationFilters: &ConversationFilters{},
		Auth:                fakeMailboxAuth{},
		Sessions:            &fakeMailboxSessions{},
		Vault:               vault,
		Dialer:              &fakeDialer{wantAddress: owner.Address, client: client},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, owner)
		c.Set(middleware.ContextMailboxTokenHash, owner.TokenHash)
	})
	router.GET("/folders/:name/messages", native.ListMessages)
	RegisterMailboxSelectionRoutes(router.Group(""), native, false)

	call := func(method, path string, body any, want int, dest any) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, w.Code, want, w.Body.String())
		}
		if dest != nil {
			if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
				t.Fatal(err)
			}
		}
	}

	var prepared struct{ Token string }
	call(http.MethodPost, "/selections", map[string]any{
		"refs": []map[string]any{{"folder_enc": "INBOX", "uid_validity": 9, "uid": 2}},
	}, http.StatusOK, &prepared)
	call(http.MethodPost, "/selections/"+prepared.Token+"/apply", map[string]any{"action": "read"}, http.StatusOK, nil)

	var listed struct {
		Mode string `json:"conversation_mode"`
		Rows []struct {
			UID    uint32 `json:"uid"`
			Unread int    `json:"conversation_unread"`
		} `json:"messages"`
	}
	call(http.MethodGet, "/folders/INBOX/messages?conversations=1&thread=1&sort=date&limit=10", nil, http.StatusOK, &listed)
	if listed.Mode != "indexed" || len(listed.Rows) != 1 || listed.Rows[0].Unread != 1 {
		t.Fatalf("after selection read apply list=%+v", listed)
	}

	prepared.Token = ""
	call(http.MethodPost, "/selections", map[string]any{
		"refs": []map[string]any{{"folder_enc": "INBOX", "uid_validity": 9, "uid": 2}},
	}, http.StatusOK, &prepared)
	call(http.MethodPost, "/selections/"+prepared.Token+"/apply", map[string]any{"action": "unread"}, http.StatusOK, nil)

	call(http.MethodGet, "/folders/INBOX/messages?conversations=1&thread=1&sort=date&limit=10", nil, http.StatusOK, &listed)
	if listed.Mode != "indexed" || len(listed.Rows) != 1 || listed.Rows[0].Unread != 2 {
		t.Fatalf("after selection unread apply list=%+v", listed)
	}
}
