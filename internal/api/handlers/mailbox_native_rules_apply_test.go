package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/sieve"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type ruleWriteFixture struct {
	*fakeIMAPClient
	failFlags, failMove uint32
	pinned              bool
	generation          uint32
}

func (f *ruleWriteFixture) FolderUIDValidity(context.Context, string) (uint32, error) {
	f.pinned = true
	return f.generation, nil
}
func (f *ruleWriteFixture) SetFlags(ctx context.Context, folder string, uids []uint32, add, remove []string) error {
	if !f.pinned || uids[0] == f.failFlags {
		return errors.New("lost STORE acknowledgement")
	}
	return f.fakeIMAPClient.SetFlags(ctx, folder, uids, add, remove)
}
func (f *ruleWriteFixture) MoveMessages(ctx context.Context, folder string, uids []uint32, to string) (webmail.MoveResult, error) {
	if !f.pinned || uids[0] == f.failMove {
		return webmail.MoveResult{}, errors.New("lost MOVE acknowledgement")
	}
	return f.fakeIMAPClient.MoveMessages(ctx, folder, uids, to)
}

func TestApplyExistingRulesPartialWriteAndGeneration(t *testing.T) {
	script, err := sieve.Compile(sieve.Rules{Rules: []sieve.Rule{{Header: "always", Action: "fileinto", Folder: "Archive", MarkRead: true}}})
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeRulesTakeoverStore{script: script, mode: "managed"}
	client := &ruleWriteFixture{fakeIMAPClient: &fakeIMAPClient{listed: webmail.ListResult{UIDValidity: 7, Messages: []webmail.MessageSummary{{UID: 1}, {UID: 2}, {UID: 3}}}}, generation: 7}
	vault := webmail.NewMemoryVault()
	owner := webmail.Session{TenantID: 7, MailboxID: 9, Address: "alice@example.test", TokenHash: "token", ExpiresAt: time.Now().Add(time.Hour)}
	if err := vault.PutSession(owner, "fixture"); err != nil {
		t.Fatal(err)
	}
	h := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{}, Sessions: &fakeMailboxSessions{}, Rules: store, Vault: vault, Dialer: &fakeDialer{client: client, wantAddress: "alice@example.test"}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, owner)
		c.Set(middleware.ContextMailboxTokenHash, "token")
	})
	router.POST("/rules", h.ApplyExistingRules)
	run := func(body string, status int) existingRuleResult {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/rules", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var result existingRuleResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	run(`{"expected_version":"obsolete"}`, 409)
	client.generation = 8
	run("", 409)
	if len(client.moved) > 0 || len(client.flagged) > 0 {
		t.Fatal("mutated a replacement mailbox or stale rules")
	}
	client.generation = 7
	client.failFlags = 2
	r := run("", 200)
	if r.Scanned != 2 || r.Matched != 2 || r.Moved != 1 || r.Flagged != 1 || r.Unconfirmed != 1 || r.Remaining != 1 || client.moved[0] != 1 {
		t.Fatalf("continued after lost STORE %+v", r)
	}
	client.failFlags = 0
	client.failMove = 2
	r = run("", 200)
	if r.Scanned != 2 || r.Moved != 1 || r.Flagged != 2 || r.Unconfirmed != 1 || r.Remaining != 1 {
		t.Fatalf("incorrect partial MOVE report: %+v", r)
	}
	client.failMove = 0
	store.script, err = sieve.Compile(sieve.Rules{Rules: []sieve.Rule{
		{Header: "always", Action: "fileinto", Folder: "Copies", Continue: true, Star: true},
		{Header: "always", Action: "keep"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r = run("", 200)
	if r.Moved != 0 || r.Flagged != 3 || r.Matched != 3 {
		t.Fatalf("continuing fileinto must preserve the source: %+v", r)
	}
	store.script, err = sieve.Compile(sieve.Rules{Rules: []sieve.Rule{
		{Header: "always", Action: "fileinto", Folder: "Archive", MarkRead: true},
		{Header: "always", Action: "discard"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r = run("", 200)
	if r.Moved != 0 || r.Flagged != 0 || r.Matched != 3 {
		t.Fatalf("discard match must leave historical message untouched: %+v", r)
	}
}
