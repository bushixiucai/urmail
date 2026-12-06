package webmail

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

func TestMasterUserDialerSuccessAndAudit(t *testing.T) {
	var (
		mu          sync.Mutex
		loginLines  []string
		auditEvents []string
		dialOrder   []string
	)

	dialCtx := func(ctx context.Context, network, address string) (net.Conn, error) {
		mu.Lock()
		dialOrder = append(dialOrder, "dial")
		mu.Unlock()

		clientConn, serverConn := net.Pipe()
		go func() {
			defer serverConn.Close()
			_, _ = fmt.Fprint(serverConn, "* OK [CAPABILITY IMAP4rev1 AUTH=PLAIN] Dovecot ready.\r\n")
			sc := bufio.NewScanner(serverConn)
			for sc.Scan() {
				line := sc.Text()
				parts := strings.SplitN(line, " ", 3)
				if len(parts) < 2 {
					continue
				}
				tag := parts[0]
				cmd := strings.ToUpper(parts[1])
				switch cmd {
				case "LOGIN":
					mu.Lock()
					loginLines = append(loginLines, line)
					mu.Unlock()
					_, _ = fmt.Fprintf(serverConn, "%s OK [CAPABILITY IMAP4rev1] Logged in\r\n", tag)
				case "LOGOUT":
					_, _ = fmt.Fprintf(serverConn, "* BYE Logging out\r\n%s OK Logout completed\r\n", tag)
					return
				default:
					_, _ = fmt.Fprintf(serverConn, "%s OK\r\n", tag)
				}
			}
		}()
		return clientConn, nil
	}

	p := principal.Principal{
		TenantID:  1,
		MailboxID: 7,
		AuthType:  principal.AuthTypeSession,
	}

	dialer := MasterUserDialer{
		Addr:         "127.0.0.1:143",
		MasterUser:   "urmail-master",
		MasterSecret: "super-secret-value",
		Timeout:      2 * time.Second,
		DialContext:  dialCtx,
		AllowedAddressCheck: func(_ context.Context, gotP principal.Principal, target string) bool {
			return gotP.MailboxID == 7 && target == "user@example.com"
		},
		AuditFunc: func(_ context.Context, gotP principal.Principal, target string) {
			mu.Lock()
			defer mu.Unlock()
			dialOrder = append(dialOrder, "audit")
			auditEvents = append(auditEvents, fmt.Sprintf("tenant=%d mailbox=%d target=%s", gotP.TenantID, gotP.MailboxID, target))
		},
	}

	client, err := dialer.DialForPrincipal(context.Background(), p, "user@example.com")
	if err != nil {
		t.Fatalf("DialForPrincipal failed: %v", err)
	}
	defer client.Close()

	mu.Lock()
	defer mu.Unlock()

	if len(loginLines) != 1 {
		t.Fatalf("expected 1 LOGIN command, got %d (%v)", len(loginLines), loginLines)
	}
	wantLogin := `LOGIN "user@example.com*urmail-master" "super-secret-value"`
	if !strings.Contains(loginLines[0], wantLogin) {
		t.Fatalf("unexpected LOGIN command: got %q, want substring %q", loginLines[0], wantLogin)
	}

	if len(auditEvents) != 1 || auditEvents[0] != "tenant=1 mailbox=7 target=user@example.com" {
		t.Fatalf("unexpected audit events: %v", auditEvents)
	}
	if len(dialOrder) != 2 || dialOrder[0] != "audit" || dialOrder[1] != "dial" {
		t.Fatalf("audit must execute before dial, got order %v", dialOrder)
	}
}

func TestMasterUserDialerRejectsCrossMailboxAccess(t *testing.T) {
	dialed := false
	audited := false

	p := principal.Principal{
		TenantID:  1,
		MailboxID: 7,
		AuthType:  principal.AuthTypeSession,
	}

	base := MasterUserDialer{
		Addr:         "127.0.0.1:143",
		MasterUser:   "urmail-master",
		MasterSecret: "secret",
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			dialed = true
			return nil, errors.New("should not dial")
		},
		AuditFunc: func(context.Context, principal.Principal, string) {
			audited = true
		},
	}

	// Default deny when AllowedAddressCheck is nil.
	if _, err := base.DialForPrincipal(context.Background(), p, "other@example.com"); !errors.Is(err, ErrMasterDialDenied) {
		t.Fatalf("expected ErrMasterDialDenied when AllowedAddressCheck is nil, got %v", err)
	}

	// Explicit deny when AllowedAddressCheck returns false.
	base.AllowedAddressCheck = func(_ context.Context, gotP principal.Principal, target string) bool {
		return gotP.MailboxID == 7 && target == "alice@example.com"
	}
	if _, err := base.DialForPrincipal(context.Background(), p, "bob@example.com"); !errors.Is(err, ErrMasterDialDenied) {
		t.Fatalf("expected ErrMasterDialDenied for cross-mailbox access, got %v", err)
	}

	// Separator injection attempt in targetAddress.
	if _, err := base.DialForPrincipal(context.Background(), p, "alice@example.com*evil"); !errors.Is(err, ErrMasterDialDenied) {
		t.Fatalf("expected ErrMasterDialDenied for separator injection, got %v", err)
	}

	if dialed || audited {
		t.Fatalf("expected no dial and no audit on rejection (dialed=%v, audited=%v)", dialed, audited)
	}
}

func TestMasterUserDialerRejectsNonMailboxPrincipals(t *testing.T) {
	dialed := false
	audited := false

	dialer := MasterUserDialer{
		Addr:         "127.0.0.1:143",
		MasterUser:   "urmail-master",
		MasterSecret: "secret",
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			dialed = true
			return nil, errors.New("should not dial")
		},
		AllowedAddressCheck: func(context.Context, principal.Principal, string) bool {
			return true
		},
		AuditFunc: func(context.Context, principal.Principal, string) {
			audited = true
		},
	}

	cases := []struct {
		name string
		p    principal.Principal
	}{
		{name: "empty_principal", p: principal.Principal{}},
		{name: "admin_with_user_id", p: principal.Principal{TenantID: 1, UserID: 42, AuthType: principal.AuthTypeSession}},
		{name: "platform_admin_role", p: principal.Principal{TenantID: 1, UserID: 42, MailboxID: 7, Role: principal.RolePlatformAdmin}},
		{name: "missing_tenant", p: principal.Principal{MailboxID: 7}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dialer.DialForPrincipal(context.Background(), tc.p, "user@example.com")
			if !errors.Is(err, ErrMasterDialDenied) {
				t.Fatalf("expected ErrMasterDialDenied, got %v", err)
			}
		})
	}

	if dialed || audited {
		t.Fatalf("expected no dial and no audit on principal rejection (dialed=%v, audited=%v)", dialed, audited)
	}
}

func TestMasterUserDialerRejectsNonLoopbackAddresses(t *testing.T) {
	dialed := false
	audited := false

	p := principal.Principal{
		TenantID:  1,
		MailboxID: 7,
		AuthType:  principal.AuthTypeSession,
	}

	for _, addr := range []string{
		"mail.example.com:993",
		"93.184.216.34:143",
		"not-a-host-port",
		"",
	} {
		dialer := MasterUserDialer{
			Addr:         addr,
			MasterUser:   "urmail-master",
			MasterSecret: "secret",
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				dialed = true
				return nil, errors.New("should not dial")
			},
			AllowedAddressCheck: func(context.Context, principal.Principal, string) bool {
				return true
			},
			AuditFunc: func(context.Context, principal.Principal, string) {
				audited = true
			},
		}

		if _, err := dialer.DialForPrincipal(context.Background(), p, "user@example.com"); !errors.Is(err, ErrMasterDialDenied) {
			t.Fatalf("addr %q: expected ErrMasterDialDenied, got %v", addr, err)
		}
	}

	if dialed || audited {
		t.Fatalf("expected no dial and no audit on address rejection (dialed=%v, audited=%v)", dialed, audited)
	}
}
