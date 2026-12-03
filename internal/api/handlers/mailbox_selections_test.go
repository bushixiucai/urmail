package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type selectionFixture struct {
	*managedFolderFixture
	matches map[string][]uint32
	queries []string
	writes  int
}

func (f *selectionFixture) MatchingUIDs(_ context.Context, folder, query string, includeDeleted bool) (uint32, []uint32, error) {
	f.queries = append(f.queries, folder+":"+query)
	uids := slices.Clone(f.matches[folder])
	if includeDeleted {
		uids = append(uids, 777)
	}
	return 9, uids, nil
}
func (f *selectionFixture) ExistingUIDs(_ context.Context, folder string, uids []uint32) ([]uint32, error) {
	var matched []uint32
	for _, uid := range uids {
		if slices.Contains(f.matches[folder], uid) || uid == 777 && folder == "Waste" {
			matched = append(matched, uid)
		}
	}
	return matched, nil
}
func (f *selectionFixture) SetFlags(ctx context.Context, folder string, uids []uint32, add, remove []string) error {
	f.writes++
	return f.fakeIMAPClient.SetFlags(ctx, folder, uids, add, remove)
}

func TestMailboxSelectionsScopeAndContinuation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := &selectionFixture{managedFolderFixture: &managedFolderFixture{fakeIMAPClient: &fakeIMAPClient{folders: []webmail.Folder{
		{Name: "INBOX", Delimiter: "/"}, {Name: "Receipts", Delimiter: "/"}, {Name: "Waste", Flags: []string{`\Trash`}, Delimiter: "/"}, {Name: "INBOX/child", Delimiter: "/"}, {Name: "Drafts", Flags: []string{`\Drafts`}, Delimiter: "/"},
	}}}, matches: map[string][]uint32{"Receipts": {1}, "Waste": {1, 2}, "Drafts": {7}}}
	for uid := uint32(1); uid <= 103; uid++ {
		client.matches["INBOX"] = append(client.matches["INBOX"], uid)
	}
	vault := webmail.NewMemoryVault()
	owner := webmail.Session{TenantID: 7, MailboxID: 9, Address: "alice@example.test", TokenHash: "test-token", ExpiresAt: time.Now().Add(time.Hour)}
	if err := vault.PutSession(owner, "fixture"); err != nil {
		t.Fatal(err)
	}
	native := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{}, Sessions: &fakeMailboxSessions{}, Vault: vault, Dialer: &fakeDialer{wantAddress: owner.Address, client: client}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, owner)
		c.Set(middleware.ContextMailboxTokenHash, "test-token")
	})
	RegisterMailboxSelectionRoutes(router.Group(""), native, false)
	request := func(path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("POST %s: %s, want %d", path, w.Body, status)
		}
		return w.Body.Bytes()
	}
	prepare := func(body string) string {
		t.Helper()
		var r struct{ Token string }
		if err := json.Unmarshal(request("/selections", body, 200), &r); err != nil || r.Token == "" {
			t.Fatalf("prepare token: %v", err)
		}
		return "/selections/" + r.Token + "/apply"
	}
	request("/selections", `{"refs":[{"folder_enc":"INBOX","uid_validity":9,"uid":1},{"folder_enc":"inbox","uid_validity":9,"uid":1}]}`, 400)
	var preview struct {
		Token    string
		Count    int
		Contains bool `json:"contains_probe"`
	}
	if err := json.Unmarshal(request("/selections", `{"folder":"INBOX","q":"is:unseen","probe":{"folder_enc":"INBOX","uid":1,"uid_validity":9}}`, 200), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Count != 103 || !preview.Contains || !slices.Equal(client.queries, []string{"INBOX:is:unseen"}) {
		t.Fatalf("bad scope %+v %v", preview, client.queries)
	}
	client.matches["INBOX"] = append(client.matches["INBOX"], 104)
	path := "/selections/" + preview.Token + "/apply"
	body := `{"action":"read"}`
	owner.MailboxID++
	request(path, body, 410)
	owner.MailboxID--
	request(path, `{"action":"read","folder":"Waste"}`, 400)
	first := request(path, body, 200)
	var page selectionPage
	if err := json.Unmarshal(first, &page); err != nil {
		t.Fatal(err)
	}
	if page.Applied != 100 || page.Remaining != 3 || len(client.flagged) != 100 {
		t.Fatalf("first page %+v", page)
	}
	if replay := request(path, body, 200); string(replay) != string(first) || client.writes != 1 {
		t.Fatalf("non-idempotent replay")
	}
	path = "/selections/" + page.Token + "/apply"
	request(path, `{"action":"unread"}`, 409)
	if err := json.Unmarshal(request(path, body, 200), &page); err != nil {
		t.Fatal(err)
	}
	if page.Remaining != 0 || !slices.Equal(client.flagged, []uint32{101, 102, 103}) {
		t.Fatalf("late arrival or duplicate: %+v", client.flagged)
	}
	path = prepare(`{"folder":"INBOX","q":"is:unseen"}`)
	var folderResult selectionPage
	if err := json.Unmarshal(request(path, `{"action":"read","folder":"INBOX"}`, 200), &folderResult); err != nil {
		t.Fatal(err)
	}
	if folderResult.Applied != 104 || len(folderResult.Results) != 0 || folderResult.Remaining != 0 {
		t.Fatalf("unexpected folder receipt %+v", folderResult)
	}
	mixed := prepare(`{"q":"is:flagged"}`)
	request(mixed, `{"action":"expunge"}`, 400)
	request(mixed, `{"action":"trash"}`, 400)
	// Same numeric UID in two folders has two identities; a missing copy and
	// mismatched validity must not touch the other folder.
	path = prepare(`{"refs":[{"folder_enc":"Receipts","uid_validity":9,"uid":1},{"folder_enc":"Receipts","uid_validity":9,"uid":2},{"folder_enc":"INBOX","uid_validity":9,"uid":1}]}`)
	if err := json.Unmarshal(request(path, `{"action":"read"}`, 200), &page); err != nil {
		t.Fatal(err)
	}
	if page.Applied != 1 || page.Failed != 1 || page.Remaining != 2 || page.Results[1].UID != 2 || page.Results[0].Folder != webmail.EncodeFolderName("Receipts") {
		t.Fatalf("partial batch: %+v", page)
	}
	path = prepare(`{"refs":[{"folder_enc":"INBOX","uid_validity":8,"uid":1}]}`)
	request(path, `{"action":"read"}`, 409)
	path = prepare(`{"folder":"Waste","empty_trash":true}`)
	request(path, `{"action":"expunge","folder":"Waste"}`, 200)
	if !client.expunged || !slices.Equal(client.deleted, []uint32{1, 2, 777}) {
		t.Fatalf("expunge %v", client.deleted)
	}
	path = prepare(`{"folder":"Drafts"}`)
	request(path, `{"action":"trash"}`, 503)
	if client.mutations != 0 {
		t.Fatal("draft guard allowed unsafe transfer")
	}
	client.transferError = true
	path = prepare(`{"refs":[{"folder_enc":"INBOX","uid":1,"uid_validity":9}]}`)
	first = request(path, `{"action":"trash"}`, 200)
	if err := json.Unmarshal(first, &page); err != nil {
		t.Fatal(err)
	}
	if page.Uncertain != 1 || page.Remaining != 0 || client.mutations != 1 {
		t.Fatalf("lost ack: %+v", page)
	}
	request(path, `{"action":"trash"}`, 200)
	if client.mutations != 1 {
		t.Fatal("replayed unknown IMAP write")
	}
}
