package handlers

import (
	"context"
	"testing"

	"github.com/bushixiucai/urmail/internal/testdb"
)

// The Dovecot auth-policy anti-lockout depends on this checker resolving real
// super-admin mailboxes; a false negative would let a plugin lock the operator out.
func TestPGSuperAdminMailboxChecker(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)

	scalar := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := platform.QueryRow(ctx, query, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return id
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := platform.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	brand := scalar(`INSERT INTO brands(slug,name) VALUES('sa-check','SA') RETURNING id`)
	tenant := scalar(`INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'SA','sa-check','active') RETURNING id`, brand)
	domain := scalar(`INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'sa.example.test','active','x',now()) RETURNING id`, tenant)
	mk := func(local string) (user, mailbox int64) {
		user = scalar(`INSERT INTO users(email,password_hash) VALUES($1,'x') RETURNING id`, local+"@sa.example.test")
		mailbox = scalar(`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id`,
			tenant, domain, local, local+"@sa.example.test")
		return user, mailbox
	}
	rootUser, rootMailbox := mk("root")
	exec(`INSERT INTO identity.admin_profiles(user_id, role_preset, is_super_admin, mailbox_id) VALUES($1,'super_admin',true,$2)`, rootUser, rootMailbox)
	opsUser, opsMailbox := mk("ops")
	exec(`INSERT INTO identity.admin_profiles(user_id, role_preset, is_super_admin, mailbox_id) VALUES($1,'ops_admin',false,$2)`, opsUser, opsMailbox)
	mk("plain")

	c := &PGSuperAdminMailboxChecker{Pool: platform}
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{"root@sa.example.test", true},
		{"  ROOT@SA.example.test ", true}, // case and whitespace insensitive
		{"ops@sa.example.test", false},    // admin, but not super admin
		{"plain@sa.example.test", false},
		{"ghost@sa.example.test", false},
		{"", false},
	} {
		if got := c.IsSuperAdminMailbox(ctx, tc.addr); got != tc.want {
			t.Errorf("IsSuperAdminMailbox(%q) = %v, want %v", tc.addr, got, tc.want)
		}
	}

	// A disabled super-admin user must not be exempt.
	exec(`UPDATE users SET status = 'disabled' WHERE id = $1`, rootUser)
	if c.IsSuperAdminMailbox(ctx, "root@sa.example.test") {
		t.Error("a non-active super admin must not be exempt from plugin policy")
	}
	if (*PGSuperAdminMailboxChecker)(nil).IsSuperAdminMailbox(ctx, "root@sa.example.test") {
		t.Error("nil checker must fail closed to false")
	}
}
