package handlers

import (
	"bytes"
	"context"
	"net/mail"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func fixtureNow() *time.Time {
	t := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	return &t
}

type nativeFixturePrincipal struct {
	TenantID  int64
	MailboxID int64
	Address   string
}

type nativeAIFixtureMail struct {
	*fakeIMAPClient
	mu       sync.Mutex
	messages map[string]map[uint32]*webmail.Message
	next     uint32
}

func (f *nativeAIFixtureMail) GetMessage(_ context.Context, folder string, uid uint32) (*webmail.Message, error) {
	if m := f.messages[folder][uid]; m != nil {
		cp := *m
		return &cp, nil
	}
	return nil, webmail.ErrMessageNotFound
}

func (f *nativeAIFixtureMail) SaveDraft(_ context.Context, _ string, msg webmail.Outgoing, _ uint32, _ uint32) (webmail.DraftSaveResult, error) {
	f.next++
	if f.messages == nil {
		f.messages = map[string]map[uint32]*webmail.Message{}
	}
	if f.messages["Drafts"] == nil {
		f.messages["Drafts"] = map[uint32]*webmail.Message{}
	}
	parsedFrom, _ := mail.ParseAddress(msg.From)
	var from []webmail.Address
	if parsedFrom != nil {
		from = []webmail.Address{{Name: parsedFrom.Name, Email: parsedFrom.Address}}
	}
	f.messages["Drafts"][f.next] = &webmail.Message{
		MessageSummary: webmail.MessageSummary{UID: f.next, Subject: msg.Subject, From: from, Date: fixtureNow()},
		UIDValidity:    9,
		Text:           msg.Text,
	}
	return webmail.DraftSaveResult{Folder: "Drafts", UID: f.next, UIDValidity: 9}, nil
}

type nativeAIHTTPFixture struct {
	pool      *db.Pool
	principal nativeFixturePrincipal
	password  string
	native    *MailboxNativeHandler
	router    *gin.Engine
	mail      *nativeAIFixtureMail
}

func newNativeAIHTTPFixture(t *testing.T) nativeAIHTTPFixture {
	t.Helper()
	p, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	var tenantID, domainID, mailboxID int64
	if err := p.QueryRow(ctx, `WITH b AS (INSERT INTO brands(slug,name) VALUES('native-http','Native') RETURNING id), t AS (INSERT INTO tenants(brand_id,name,slug,status) SELECT id,'Native','native-http','active' FROM b RETURNING id) SELECT id FROM t`).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'ai.example.test','active','proof',now()) RETURNING id`, tenantID).Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	addr := "alice@ai.example.test"
	password := "fixture-password"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,quota_bytes) VALUES($1,$2,'alice',$3,$4,1024) RETURNING id`, tenantID, domainID, addr, hash).Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}
	sessions := StoreMailboxNative{Q: store.New(p)}
	vault := webmail.NewMemoryVault()
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	mailClient := &nativeAIFixtureMail{
		fakeIMAPClient: &fakeIMAPClient{},
		messages: map[string]map[uint32]*webmail.Message{
			"INBOX":  {},
			"Drafts": {},
		},
	}
	principal := nativeFixturePrincipal{TenantID: tenantID, MailboxID: mailboxID, Address: addr}
	h := &MailboxNativeHandler{
		Enabled:   true,
		Auth:      fakeMailboxAuth{tenantID: tenantID, mailboxID: mailboxID, address: addr, hash: hash},
		Sessions:  sessions,
		Pool:      p,
		Secrets:   box,
		Vault:     vault,
		Dialer:    &fakeDialer{wantAddress: addr, client: mailClient},
		Submitter: &fakeSubmitter{},
	}
	r := newNativeTestRouter(t, h, sessions)
	return nativeAIHTTPFixture{
		pool:      p,
		principal: principal,
		password:  password,
		native:    h,
		router:    r,
		mail:      mailClient,
	}
}
