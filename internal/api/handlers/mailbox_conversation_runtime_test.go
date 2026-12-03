package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	ci "github.com/bushixiucai/urmail/internal/conversationindex"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/store/conversationpg"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// TestConversationMailboxRuntime requires the isolated fixture's real Dovecot,
// collector and synthetic 37,923-message INBOX. All requests use a real
// password/session and loopback HTTP; the observer is another mailbox.
func TestConversationMailboxRuntime(t *testing.T) {
	if os.Getenv("URMAIL_CONVERSATION_RUNTIME") != "1" {
		t.Skip("requires isolated conversation-scale runtime")
	}
	ctx := t.Context()
	platform, app := testdb.OpenMigrated(t)
	password := "isolated-fixture-password"
	hash, e := domainMail.HashPassword(password)
	if e != nil {
		t.Fatal(e)
	}
	_, e = platform.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('runtime','runtime');INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'runtime','runtime','active');INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'example.test','active','x',now())`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = platform.Exec(ctx, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'scale','scale@example.test',$1),(1,1,'observer','observer@example.test',$1)`, hash)
	if e != nil {
		t.Fatal(e)
	}
	principal := StoreMailboxNative{Q: store.New(platform.Pool)}
	h := &MailboxNativeHandler{Enabled: true, Auth: principal, Sessions: principal, Vault: webmail.NewMemoryVault(), Pool: platform, ConversationPool: app, ConversationFilters: &ConversationFilters{}, Dialer: webmail.NetDialer{DateIndex: &webmail.DateIndex{}, Addr: "127.0.0.1:993", Timeout: 30 * time.Second}}
	router := newNativeTestRouter(t, h, principal)
	group := router.Group("/api/v1/mailbox")
	group.Use(middleware.RequireMailboxAuth(principal))
	group.GET("/folders/:name/messages/:uid/thread", h.ThreadMembers)
	RegisterMailboxSelectionRoutes(group, h, false)
	server := httptest.NewServer(router)
	defer server.Close()
	token := ""
	request := func(method, path string, body any, status int, out any) time.Duration {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req, e := http.NewRequestWithContext(ctx, method, server.URL+"/api/v1/mailbox"+path, bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		start := time.Now()
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer func() { _ = resp.Body.Close() }()
		data, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		elapsed := time.Since(start)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: status=%d want=%d body=%.500s", method, path, resp.StatusCode, status, data)
		}
		if out != nil {
			if e = json.Unmarshal(data, out); e != nil {
				t.Fatal(e)
			}
		}
		return elapsed
	}
	login := func(user string) string {
		var v struct{ Token string }
		request("POST", "/session", map[string]string{"email": user + "@example.test", "password": password}, 200, &v)
		if v.Token == "" {
			t.Fatal("missing bearer")
		}
		return v.Token
	}
	base := "/folders/b64.SU5CT1g/messages?conversations=1&sort=date&order=desc&limit=50&thread=1"
	request("GET", base, nil, 401, nil)
	token = login("scale")
	owner := ci.Owner{TenantID: 1, MailboxID: sessionMailboxID(ctx, t, principal, token)}
	type page struct {
		Rows     []indexedMessage `json:"messages"`
		Mode     string           `json:"conversation_mode"`
		NextUID  uint32           `json:"next_cursor"`
		Next     string           `json:"next_page_token"`
		Validity uint32           `json:"uid_validity"`
		Revision int64            `json:"conversation_revision"`
		Physical int              `json:"total_messages"`
		Total    int
		Reset    bool `json:"cursor_reset"`
	}
	var raw page
	elapsed := request("GET", base, nil, 200, &raw)
	if raw.Mode != "individual" || len(raw.Rows) != 50 || raw.Total != 37923 {
		t.Fatalf("baseline mode=%s total=%d rows=%d", raw.Mode, raw.Total, len(raw.Rows))
	}
	t.Logf("baseline_individual_first=%s", elapsed)
	timings := map[string][]time.Duration{}
	measure := func(name, path string) {
		for range 20 {
			timings[name] = append(timings[name], request("GET", path, nil, 200, nil))
		}
	}
	measure("individual_head", base)
	if raw.NextUID == 0 {
		t.Fatal("missing individual continuation")
	}
	measure("individual_second", fmt.Sprintf("%s&cursor=%d", base, raw.NextUID))
	collect := func() {
		t.Helper()
		cmd := exec.CommandContext(ctx, "python3", "/tmp/conversation-fixture.py", "collect")
		// This is the owned database created by testdb, on this container's loopback.
		cmd.Env = append(os.Environ(), "URMAIL_DATABASE_URL_PLATFORM="+platform.Config().ConnConfig.ConnString())
		started := time.Now()
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("collector: %v %s", err, output)
		}
		t.Logf("collector=%s output=%s", time.Since(started), output)
	}
	collect()
	if e = ci.Enable(ctx, platform, owner, "INBOX", true); e != nil {
		t.Fatal(e)
	}
	var first, second page
	t.Logf("indexed_first=%s", request("GET", base, nil, 200, &first))
	if first.Mode != "indexed" || len(first.Rows) != 50 || first.Physical != 37923 || first.Total != 20001 || first.Next == "" {
		t.Fatalf("indexed first mode=%s rows=%d visible=%d groups=%d", first.Mode, len(first.Rows), first.Physical, first.Total)
	}
	next := base + "&page_token=" + first.Next
	t.Logf("indexed_second=%s", request("GET", next, nil, 200, &second))
	if second.Mode != "indexed" || len(second.Rows) != 50 || second.Reset {
		t.Fatalf("second page mode=%s", second.Mode)
	}
	seen := map[string]bool{}
	for _, p := range []page{first, second} {
		for _, r := range p.Rows {
			if seen[r.ConversationID] || !conversationpg.ValidID(r.ConversationID) || r.Preview == "" {
				t.Fatal("duplicated row or missing preview")
			}
			seen[r.ConversationID] = true
		}
	}
	chosen := first.Rows[0]
	if chosen.Count != 5923 || chosen.Unread != 5923 {
		t.Fatalf("expected giant group first, got %d/%d", chosen.Count, chosen.Unread)
	}
	thread := fmt.Sprintf("/folders/b64.SU5CT1g/messages/%d/thread?conversation_id=%s&uid_validity=%d&limit=20", chosen.UID, chosen.ConversationID, first.Validity)
	var members struct {
		Rows   []webmail.MessageSummary `json:"messages"`
		Total  int
		Oldest string
		Older  bool `json:"has_more_older"`
	}
	t.Logf("members_first=%s", request("GET", thread, nil, 200, &members))
	if !members.Older || members.Total != 5924 || len(members.Rows) != 20 {
		t.Fatalf("giant members %d/%d", members.Total, len(members.Rows))
	}
	t.Logf("members_older=%s", request("GET", thread+"&before="+members.Oldest, nil, 200, &members))
	for range 20 {
		for _, path := range []struct{ name, path string }{{"list", base}, {"second", next}, {"members", thread}} {
			timings[path.name] = append(timings[path.name], request("GET", path.path, nil, 200, nil))
		}
	}
	// Choose the actual predecessor's ID for two deep-page HTTP samples. Full
	// 401-page traversal is separately asserted by the PostgreSQL scale test.
	states, e := ci.GetPlan(ctx, platform, owner)
	if e != nil {
		t.Fatal(e)
	}
	scope := states.Folders[0]
	if scope.Folder != "INBOX" {
		t.Fatal("missing indexed INBOX")
	}
	scope.Revision = 0
	scopeID := conversationScopeID([]conversationpg.Scope{scope}, "list", "", "date", "true")
	for _, pageNo := range []int{100, 300} {
		var id string
		e = platform.QueryRow(ctx, "SELECT conversation_id FROM mailbox_conversation_rows WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3 AND uid_validity=$4 ORDER BY date_key_desc DESC,conversation_id DESC OFFSET $5 LIMIT 1", owner.TenantID, owner.MailboxID, "INBOX", first.Validity, (pageNo-1)*50-1).Scan(&id)
		if e != nil {
			t.Fatal(e)
		}
		deep := h.signCursor(conversationCursor{Scope: scopeID, Revision: first.Revision, ID: id, Rows: int64(first.Total), Messages: int64(first.Physical), Expires: time.Now().Add(time.Minute).Unix()})
		measure(fmt.Sprintf("indexed_page_%d", pageNo), base+"&page_token="+deep)
	}
	for name, values := range timings {
		slices.Sort(values)
		t.Logf("%s n=%d p50=%s p95=%s observed_max=%s", name, len(values), values[9], values[18], values[19])
	}
	// The timing run can outlive a two-minute cursor on a heavily loaded CI
	// host. Start the mutation check with its own freshly issued snapshot.
	request("GET", base, nil, 200, &first)
	next = base + "&page_token=" + first.Next
	request("GET", next, nil, 200, &second)
	selected := selectionScope{Folder: "b64.SU5CT1g", Validity: first.Validity, Revision: first.Revision, ConversationIDs: []string{chosen.ConversationID}}
	var receipt struct {
		Count int
		Scope bool `json:"conversation_scope"`
	}
	request("POST", "/selections", selected, 200, &receipt)
	if !receipt.Scope || receipt.Count != 5923 {
		t.Fatalf("folder-scope preview %+v", receipt)
	}
	detail := fmt.Sprintf("/folders/b64.SU5CT1g/messages/%d?uid_validity=%d", chosen.UID, first.Validity)
	request("GET", detail, nil, 200, nil)
	var peek page
	request("GET", base, nil, 200, &peek)
	if peek.Mode != "indexed" || peek.Rows[0].Unread != 5923 {
		t.Fatal("opening details modified unread")
	}
	request("POST", "/folders/b64.SU5CT1g/messages/flags", map[string]any{"uids": []uint32{chosen.UID}, "uid_validity": first.Validity, "add": []string{`\Seen`}}, 200, nil)
	request("GET", next, nil, 409, nil)
	collect()
	var refresh page
	request("GET", base, nil, 200, &refresh)
	if refresh.Mode != "indexed" || refresh.Rows[0].Unread != 5922 || !slices.Contains(refresh.Rows[0].Flags, `\Seen`) {
		t.Fatalf("flag did not catch up mode=%s first=%+v", refresh.Mode, refresh.Rows[0])
	}
	request("GET", next, nil, 200, &refresh)
	if refresh.Reset || len(refresh.Rows) != len(second.Rows) {
		t.Fatal("flag reset the snapshot")
	}
	for i, r := range refresh.Rows {
		if r.ConversationID != second.Rows[i].ConversationID {
			t.Fatal("unstable order")
		}
	}
	// A reply to a group on page two must change the next fresh list, while
	// the signed scroll snapshot retains its old relative position exactly once.
	target := second.Rows[5]
	if target.MessageID == "" {
		t.Fatal("fixture representative lacks Message-ID")
	}
	messageID := "<" + strings.Trim(target.MessageID, "<>") + ">"
	save := exec.CommandContext(ctx, "doveadm", "-c", "/tmp/native-mail-runtime/dovecot.conf", "save", "-u", "scale@example.test", "-m", "INBOX")
	save.Stdin = strings.NewReader("From: Example <reply@case.test>\r\nTo: scale@example.test\r\nSubject: New reply\r\nDate: Tue, 1 Jan 2030 01:00:00 +0000\r\nMessage-ID: <late-new-reply@case.test>\r\nIn-Reply-To: " + messageID + "\r\n\r\nA new arrival.\r\n")
	if output, e := save.CombinedOutput(); e != nil {
		t.Fatalf("fixture delivery %v %s", e, output)
	}
	request("GET", next, nil, 409, nil)
	collect()
	var arrived page
	request("GET", base, nil, 200, &arrived)
	if arrived.Rows[0].ConversationID != target.ConversationID || arrived.Rows[0].Count != target.Count+1 || arrived.Total != 20001 || arrived.Physical != 37924 {
		t.Fatalf("new arrival representative/count: %+v", arrived.Rows[0])
	}
	request("GET", next, nil, 200, &arrived)
	if arrived.Reset || len(arrived.Rows) != 50 {
		t.Fatal("new reply reset the snapshot")
	}
	for i, r := range arrived.Rows {
		if r.ConversationID != second.Rows[i].ConversationID {
			t.Fatal("reply reordered the active snapshot")
		}
	}
	token = login("observer")
	var bob page
	request("GET", base, nil, 200, &bob)
	if bob.Total != 0 || bob.Mode != "individual" {
		t.Fatalf("other principal received rows %d mode=%s", bob.Total, bob.Mode)
	}
	request("POST", "/selections", selected, 409, nil)
	t.Log("PASS login, isolation, original rows, body preview, 50+50 groups, giant cross-folder members, frozen bulk count, actual FLAGS and continuation after catch-up")
}
