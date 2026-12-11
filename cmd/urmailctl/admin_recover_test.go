package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/api/handlers"
)

type stubInitOps struct {
	domain    string
	email     string
	password  string
	brandName string
	calls     int
}

func (s *stubInitOps) Bootstrap(_ context.Context, domain, email, password, brandName string) (handlers.SetupBootstrapResult, error) {
	s.calls++
	s.domain = domain
	s.email = email
	s.password = password
	s.brandName = brandName
	return handlers.SetupBootstrapResult{TenantID: 1, DomainID: 10, MailboxID: 20, UserID: 30}, nil
}

type stubAdminOps struct {
	recoverEmail    string
	resetMFA        bool
	grantSuperAdmin bool
	recoverCalls    int

	bindUser    string
	bindMailbox string
	bindCalls   int

	resetEmail    string
	resetPassword string
}

func (s *stubAdminOps) Recover(_ context.Context, email string, resetMFA, grantSuperAdmin bool) error {
	s.recoverCalls++
	s.recoverEmail = email
	s.resetMFA = resetMFA
	s.grantSuperAdmin = grantSuperAdmin
	return nil
}

func (s *stubAdminOps) BindMailbox(_ context.Context, userEmail, mailboxEmail string) error {
	s.bindCalls++
	s.bindUser = userEmail
	s.bindMailbox = mailboxEmail
	return nil
}

func (s *stubAdminOps) ResetPassword(_ context.Context, email, password string) error {
	s.resetEmail = email
	s.resetPassword = password
	return nil
}

func TestInitAndAdminCLICommands(t *testing.T) {
	t.Run("urmailctl init parses flags and generates password when omitted", func(t *testing.T) {
		ops := &stubInitOps{}
		var out bytes.Buffer
		err := runInitWith(t.Context(), []string{
			"--domain", "Example.COM",
			"--email", "Admin@Example.COM",
			"--brand-name", "Acme",
		}, &out, ops)
		if err != nil {
			t.Fatalf("runInitWith: %v", err)
		}
		if ops.calls != 1 || ops.domain != "example.com" || ops.email != "admin@example.com" || ops.brandName != "Acme" {
			t.Fatalf("unexpected init args: %+v", ops)
		}
		if ops.password == "" || !strings.Contains(out.String(), "generated initial password") {
			t.Fatalf("expected generated password in output, got %q", out.String())
		}
	})

	t.Run("urmailctl init validates domain and email", func(t *testing.T) {
		var out bytes.Buffer
		if err := runInitWith(t.Context(), []string{"--domain", "invalid", "--email", "admin@example.com"}, &out, &stubInitOps{}); err == nil {
			t.Fatal("expected error for invalid domain")
		}
		if err := runInitWith(t.Context(), []string{"--domain", "example.com", "--email", "not-an-email"}, &out, &stubInitOps{}); err == nil {
			t.Fatal("expected error for invalid email")
		}
	})

	t.Run("urmailctl admin recover requires flags and invokes Recover", func(t *testing.T) {
		ops := &stubAdminOps{}
		var out bytes.Buffer
		if err := runAdminWith(t.Context(), []string{"recover", "--email", "admin@example.com"}, &out, ops); err == nil {
			t.Fatal("expected error when neither --reset-mfa nor --grant-super-admin is set")
		}
		err := runAdminWith(t.Context(), []string{
			"recover",
			"--email", "Admin@Example.com",
			"--reset-mfa",
			"--grant-super-admin",
		}, &out, ops)
		if err != nil {
			t.Fatalf("runAdminWith recover: %v", err)
		}
		if ops.recoverCalls != 1 || ops.recoverEmail != "admin@example.com" || !ops.resetMFA || !ops.grantSuperAdmin {
			t.Fatalf("unexpected recover args: %+v", ops)
		}
	})

	t.Run("urmailctl admin bind-mailbox invokes BindMailbox", func(t *testing.T) {
		ops := &stubAdminOps{}
		var out bytes.Buffer
		err := runAdminWith(t.Context(), []string{
			"bind-mailbox",
			"--user-email", "Legacy@Example.com",
			"--mailbox", "Admin@Example.com",
		}, &out, ops)
		if err != nil {
			t.Fatalf("runAdminWith bind-mailbox: %v", err)
		}
		if ops.bindCalls != 1 || ops.bindUser != "legacy@example.com" || ops.bindMailbox != "admin@example.com" {
			t.Fatalf("unexpected bind args: %+v", ops)
		}
	})

	t.Run("urmailctl admin reset-password validates and invokes ResetPassword", func(t *testing.T) {
		ops := &stubAdminOps{}
		var out bytes.Buffer
		if err := runAdminWith(t.Context(), []string{"reset-password", "--email", "admin@example.com", "--password", "short"}, &out, ops); err == nil {
			t.Fatal("expected a too-short password to be rejected")
		}
		if err := runAdminWith(t.Context(), []string{"reset-password", "--email", "admin@example.com"}, &out, ops); err == nil {
			t.Fatal("expected a missing password to be rejected")
		}
		err := runAdminWith(t.Context(), []string{"reset-password", "--email", "Admin@Example.com", "--password", "a-long-enough-new-password-1"}, &out, ops)
		if err != nil {
			t.Fatalf("runAdminWith reset-password: %v", err)
		}
		if ops.resetEmail != "admin@example.com" || ops.resetPassword != "a-long-enough-new-password-1" {
			t.Fatalf("unexpected reset args: %+v", ops)
		}
		if strings.Contains(out.String(), "a-long-enough-new-password-1") {
			t.Fatal("the new password must never be echoed")
		}
	})
}
