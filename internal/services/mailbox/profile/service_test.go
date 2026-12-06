package profile

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

func adminPrincipal(tenantID int64) principal.Principal {
	return principal.Principal{
		TenantID: tenantID,
		UserID:   1,
		SubType:  principal.SubTypeAdmin,
		Role:     principal.RolePlatformAdmin,
	}
}

func mailboxPrincipal(tenantID, mailboxID, profileID int64) principal.Principal {
	return principal.Principal{
		TenantID:         tenantID,
		MailboxID:        mailboxID,
		AccountProfileID: profileID,
		SubType:          principal.SubTypeMailbox,
	}
}

func TestEnsureProfileForMailbox_OneToOneAndIdempotent(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(NewMemoryStore(), nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin := adminPrincipal(1)
	prof1, linked1, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    101,
		EmailAddress: "alice@example.com",
		DisplayName:  "Alice",
		PasswordHash: "$2a$10$hash",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox: %v", err)
	}
	if prof1.IsExternalOnly {
		t.Fatalf("expected IsExternalOnly=false for local mailbox")
	}
	if prof1.PrimaryMailboxID == nil || *prof1.PrimaryMailboxID != 101 {
		t.Fatalf("unexpected PrimaryMailboxID: %v", prof1.PrimaryMailboxID)
	}
	if linked1.Provider != provider.ProviderKindLocalDovecot {
		t.Fatalf("expected local_dovecot provider, got %q", linked1.Provider)
	}
	if linked1.LocalMailboxID == nil || *linked1.LocalMailboxID != 101 {
		t.Fatalf("unexpected LocalMailboxID: %v", linked1.LocalMailboxID)
	}

	// Idempotent repeat call returns the same profile and linked account.
	prof2, linked2, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    101,
		EmailAddress: "alice@example.com",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox repeat: %v", err)
	}
	if prof2.ID != prof1.ID || linked2.ID != linked1.ID {
		t.Fatalf("expected idempotent 1:1 mapping, got prof (%d vs %d) linked (%d vs %d)",
			prof1.ID, prof2.ID, linked1.ID, linked2.ID)
	}

	// User cannot unlink their primary local_dovecot account.
	user := mailboxPrincipal(1, 101, prof1.ID)
	err = svc.UnlinkAccount(ctx, user, prof1.ID, linked1.ID)
	if !errors.Is(err, ErrCannotUnlinkLocalAccount) {
		t.Fatalf("expected ErrCannotUnlinkLocalAccount, got %v", err)
	}
}

func TestInviteExternalOnlyUser_AdminOnlyAndPolicyEnforcement(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(NewMemoryStore(), nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin := adminPrincipal(1)
	nonAdmin := mailboxPrincipal(1, 101, 1)

	// Non-admin must be rejected.
	_, err = svc.InviteExternalOnlyUser(ctx, nonAdmin, InviteExternalOnlyUserInput{
		EmailIdentifier:    "ext@gmail.com",
		PasswordHash:       "$2a$10$hash",
		MFAEnabled:         true,
		MFASecretEncrypted: []byte("enc-mfa"),
	})
	if !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("expected ErrAdminRequired for non-admin, got %v", err)
	}

	// Password without MFA or SSO must be rejected.
	_, err = svc.InviteExternalOnlyUser(ctx, admin, InviteExternalOnlyUserInput{
		EmailIdentifier: "weak@gmail.com",
		PasswordHash:    "$2a$10$hash",
	})
	if !errors.Is(err, ErrWeakExternalOnlyAuth) {
		t.Fatalf("expected ErrWeakExternalOnlyAuth, got %v", err)
	}

	// Admin invitation with password + MFA succeeds.
	extProf, err := svc.InviteExternalOnlyUser(ctx, admin, InviteExternalOnlyUserInput{
		EmailIdentifier:    "ext@gmail.com",
		DisplayName:        "External User",
		PasswordHash:       "$2a$10$hash",
		MFAEnabled:         true,
		MFASecretEncrypted: []byte("enc-mfa"),
		InitialProvider:    provider.ProviderKindGmail,
	})
	if err != nil {
		t.Fatalf("InviteExternalOnlyUser (MFA): %v", err)
	}
	if !extProf.IsExternalOnly || extProf.PrimaryMailboxID != nil {
		t.Fatalf("expected external-only profile without primary_mailbox_id, got %+v", extProf)
	}

	// Admin invitation with SSO binding succeeds.
	ssoProf, err := svc.InviteExternalOnlyUser(ctx, admin, InviteExternalOnlyUserInput{
		EmailIdentifier: "sso@outlook.com",
		SSOBound:        true,
		InitialProvider: provider.ProviderKindMSGraph,
	})
	if err != nil {
		t.Fatalf("InviteExternalOnlyUser (SSO): %v", err)
	}
	if !ssoProf.IsExternalOnly || !ssoProf.SSOBound {
		t.Fatalf("expected SSO-bound external-only profile, got %+v", ssoProf)
	}

	// Policy blocks disabled domain and disabled invite toggle.
	pol := DefaultGovernancePolicy()
	pol.DisabledDomains = []string{"blocked.example"}
	if err := svc.SetGovernancePolicy(admin, pol); err != nil {
		t.Fatalf("SetGovernancePolicy: %v", err)
	}
	_, err = svc.InviteExternalOnlyUser(ctx, admin, InviteExternalOnlyUserInput{
		EmailIdentifier: "user@blocked.example",
		SSOBound:        true,
	})
	if !errors.Is(err, ErrDomainExternalLinkingDisabled) {
		t.Fatalf("expected ErrDomainExternalLinkingDisabled, got %v", err)
	}

	pol.AllowExternalOnlyInvite = false
	_ = svc.SetGovernancePolicy(admin, pol)
	_, err = svc.InviteExternalOnlyUser(ctx, admin, InviteExternalOnlyUserInput{
		EmailIdentifier: "another@gmail.com",
		SSOBound:        true,
	})
	if !errors.Is(err, ErrExternalOnlyInviteDisabled) {
		t.Fatalf("expected ErrExternalOnlyInviteDisabled, got %v", err)
	}
}

func TestCrossProfileIsolation(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(NewMemoryStore(), nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin := adminPrincipal(1)
	profA, _, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    1,
		EmailAddress: "a@example.com",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox A: %v", err)
	}
	profB, _, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    2,
		EmailAddress: "b@example.com",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox B: %v", err)
	}

	userA := mailboxPrincipal(1, 1, profA.ID)
	userB := mailboxPrincipal(1, 2, profB.ID)

	acctA, err := svc.LinkExternalAccount(ctx, userA, LinkExternalAccountInput{
		AccountProfileID:     profA.ID,
		Provider:             provider.ProviderKindGmail,
		EmailAddress:         "a.personal@gmail.com",
		CredentialsEncrypted: []byte("secret-oauth-token"),
	})
	if err != nil {
		t.Fatalf("LinkExternalAccount userA: %v", err)
	}

	// User B cannot link, list, unlink, set AI consent, or check AI on User A's profile.
	if _, err := svc.LinkExternalAccount(ctx, userB, LinkExternalAccountInput{
		AccountProfileID: profA.ID,
		Provider:         provider.ProviderKindGmail,
		EmailAddress:     "hijack@gmail.com",
	}); !errors.Is(err, ErrForbiddenCrossProfile) {
		t.Fatalf("expected ErrForbiddenCrossProfile on LinkExternalAccount, got %v", err)
	}

	if _, err := svc.ListLinkedAccountsForProfile(ctx, userB, profA.ID); !errors.Is(err, ErrForbiddenCrossProfile) {
		t.Fatalf("expected ErrForbiddenCrossProfile on ListLinkedAccountsForProfile, got %v", err)
	}

	if err := svc.UnlinkAccount(ctx, userB, profA.ID, acctA.ID); !errors.Is(err, ErrForbiddenCrossProfile) {
		t.Fatalf("expected ErrForbiddenCrossProfile on UnlinkAccount, got %v", err)
	}

	if err := svc.SetAIConsent(ctx, userB, profA.ID, acctA.ID, true); !errors.Is(err, ErrForbiddenCrossProfile) {
		t.Fatalf("expected ErrForbiddenCrossProfile on SetAIConsent, got %v", err)
	}

	if _, err := svc.CheckAIAllowed(ctx, userB, profA.ID, acctA.ID); !errors.Is(err, ErrForbiddenCrossProfile) {
		t.Fatalf("expected ErrForbiddenCrossProfile on CheckAIAllowed, got %v", err)
	}

	// User A can list and unlink their own external account.
	listA, err := svc.ListLinkedAccountsForProfile(ctx, userA, profA.ID)
	if err != nil {
		t.Fatalf("ListLinkedAccountsForProfile userA: %v", err)
	}
	if len(listA) != 2 {
		t.Fatalf("expected 2 linked accounts for userA (local + gmail), got %d", len(listA))
	}
	if err := svc.UnlinkAccount(ctx, userA, profA.ID, acctA.ID); err != nil {
		t.Fatalf("UnlinkAccount userA: %v", err)
	}
}

func TestAdminGovernance_MetadataOnlyDisableAndForceUnbind(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(NewMemoryStore(), nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin := adminPrincipal(1)
	prof, localAcct, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    10,
		EmailAddress: "alice@example.com",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox: %v", err)
	}
	user := mailboxPrincipal(1, 10, prof.ID)

	secretPayload := "super-secret-oauth-refresh-token"
	extAcct, err := svc.LinkExternalAccount(ctx, user, LinkExternalAccountInput{
		AccountProfileID:     prof.ID,
		Provider:             provider.ProviderKindGenericIMAPSMTP,
		EmailAddress:         "alice@external.org",
		IMAPHost:             "imap.external.org",
		IMAPPort:             993,
		SMTPHost:             "smtp.external.org",
		SMTPPort:             465,
		CredentialsEncrypted: []byte(secretPayload),
	})
	if err != nil {
		t.Fatalf("LinkExternalAccount: %v", err)
	}

	// Non-admin cannot call admin governance endpoints.
	if _, err := svc.AdminListLinkedAccounts(ctx, user, AdminListFilter{}); !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("expected ErrAdminRequired on AdminListLinkedAccounts, got %v", err)
	}
	if err := svc.AdminSetAccountDisabled(ctx, user, extAcct.ID, true); !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("expected ErrAdminRequired on AdminSetAccountDisabled, got %v", err)
	}
	if err := svc.AdminForceUnbind(ctx, user, extAcct.ID); !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("expected ErrAdminRequired on AdminForceUnbind, got %v", err)
	}

	// AdminListLinkedAccounts returns metadata only, strictly no credentials or content.
	summaries, err := svc.AdminListLinkedAccounts(ctx, admin, AdminListFilter{})
	if err != nil {
		t.Fatalf("AdminListLinkedAccounts: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(summaries))
	}

	summaryType := reflect.TypeOf(AdminLinkedAccountSummary{})
	for i := 0; i < summaryType.NumField(); i++ {
		name := strings.ToLower(summaryType.Field(i).Name)
		if strings.Contains(name, "credential") || strings.Contains(name, "password") ||
			strings.Contains(name, "secret") || strings.Contains(name, "body") || strings.Contains(name, "content") {
			t.Fatalf("AdminLinkedAccountSummary must not expose sensitive field %q", summaryType.Field(i).Name)
		}
	}
	rawJSON, err := json.Marshal(summaries)
	if err != nil {
		t.Fatalf("json.Marshal summaries: %v", err)
	}
	if strings.Contains(string(rawJSON), secretPayload) {
		t.Fatalf("AdminListLinkedAccounts leaked credential payload")
	}

	// Admin can disable external account.
	if err := svc.AdminSetAccountDisabled(ctx, admin, extAcct.ID, true); err != nil {
		t.Fatalf("AdminSetAccountDisabled: %v", err)
	}
	summaries, err = svc.AdminListLinkedAccounts(ctx, admin, AdminListFilter{Provider: provider.ProviderKindGenericIMAPSMTP})
	if err != nil {
		t.Fatalf("AdminListLinkedAccounts filtered: %v", err)
	}
	if len(summaries) != 1 || !summaries[0].AdminDisabled || summaries[0].Status != StatusDisabled {
		t.Fatalf("expected disabled status in summary, got %+v", summaries)
	}

	// Admin cannot force-unbind local_dovecot account.
	if err := svc.AdminForceUnbind(ctx, admin, localAcct.ID); !errors.Is(err, ErrCannotUnlinkLocalAccount) {
		t.Fatalf("expected ErrCannotUnlinkLocalAccount on local_dovecot, got %v", err)
	}

	// Admin can force-unbind external account.
	if err := svc.AdminForceUnbind(ctx, admin, extAcct.ID); err != nil {
		t.Fatalf("AdminForceUnbind: %v", err)
	}
	remaining, err := svc.ListLinkedAccountsForProfile(ctx, user, prof.ID)
	if err != nil {
		t.Fatalf("ListLinkedAccountsForProfile: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != localAcct.ID {
		t.Fatalf("expected only local_dovecot remaining after force unbind, got %+v", remaining)
	}
}

func TestAIDualConsentSwitch(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(NewMemoryStore(), nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin := adminPrincipal(1)
	prof, _, err := svc.EnsureProfileForMailbox(ctx, admin, EnsureMailboxProfileInput{
		MailboxID:    20,
		EmailAddress: "bob@example.com",
	})
	if err != nil {
		t.Fatalf("EnsureProfileForMailbox: %v", err)
	}
	user := mailboxPrincipal(1, 20, prof.ID)

	extAcct, err := svc.LinkExternalAccount(ctx, user, LinkExternalAccountInput{
		AccountProfileID: prof.ID,
		Provider:         provider.ProviderKindGmail,
		EmailAddress:     "bob@gmail.com",
	})
	if err != nil {
		t.Fatalf("LinkExternalAccount: %v", err)
	}

	// 1. User consent=false, Admin CloudAIEnabled=true -> false.
	allowed, err := svc.CheckAIAllowed(ctx, user, prof.ID, extAcct.ID)
	if err != nil || allowed {
		t.Fatalf("expected AI disallowed before user consent, got allowed=%v err=%v", allowed, err)
	}

	// 2. User consent=true, Admin CloudAIEnabled=true -> true.
	if err := svc.SetAIConsent(ctx, user, prof.ID, extAcct.ID, true); err != nil {
		t.Fatalf("SetAIConsent(true): %v", err)
	}
	allowed, err = svc.CheckAIAllowed(ctx, user, prof.ID, extAcct.ID)
	if err != nil || !allowed {
		t.Fatalf("expected AI allowed when both switches are true, got allowed=%v err=%v", allowed, err)
	}

	// 3. User consent=true, Admin CloudAIEnabled=false -> false.
	pol := svc.GetGovernancePolicy()
	pol.CloudAIEnabled = false
	if err := svc.SetGovernancePolicy(admin, pol); err != nil {
		t.Fatalf("SetGovernancePolicy: %v", err)
	}
	allowed, err = svc.CheckAIAllowed(ctx, user, prof.ID, extAcct.ID)
	if err != nil || allowed {
		t.Fatalf("expected AI disallowed when admin cloud AI switch is off, got allowed=%v err=%v", allowed, err)
	}

	// 4. Re-enable admin CloudAIEnabled=true, but admin disables the account -> false.
	pol.CloudAIEnabled = true
	_ = svc.SetGovernancePolicy(admin, pol)
	if err := svc.AdminSetAccountDisabled(ctx, admin, extAcct.ID, true); err != nil {
		t.Fatalf("AdminSetAccountDisabled(true): %v", err)
	}
	allowed, err = svc.CheckAIAllowed(ctx, user, prof.ID, extAcct.ID)
	if err != nil || allowed {
		t.Fatalf("expected AI disallowed when account is admin-disabled, got allowed=%v err=%v", allowed, err)
	}

	// 5. Re-enable account and revoke user consent -> false.
	if err := svc.AdminSetAccountDisabled(ctx, admin, extAcct.ID, false); err != nil {
		t.Fatalf("AdminSetAccountDisabled(false): %v", err)
	}
	if err := svc.SetAIConsent(ctx, user, prof.ID, extAcct.ID, false); err != nil {
		t.Fatalf("SetAIConsent(false): %v", err)
	}
	allowed, err = svc.CheckAIAllowed(ctx, user, prof.ID, extAcct.ID)
	if err != nil || allowed {
		t.Fatalf("expected AI disallowed when user revokes consent, got allowed=%v err=%v", allowed, err)
	}
}
