package plugin_test

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 0234 的命名空间护栏：local.* ⇔ publisher='local'，自建包无签名，local 不能成为可信发布者；
// 降级后约束消失，再次升级可重复。
func TestDeclarativeNamespaceMigrationRoundTripPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 232)
	testdb.MigrateTo(t, dsn, 234)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	insertPlugin := func(id, publisher string) error {
		_, err := pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,active_version,image_digest,manifest,publisher) VALUES ($1,'1.0.0','1.0.0','sha256:x','{}',$2)`, id, publisher)
		return err
	}
	insertPackage := func(id, publisher, signature string) error {
		_, err := pool.Exec(ctx, `INSERT INTO integration.plugin_packages(plugin_id,version,digest,package_bytes,signature,publisher,manifest) VALUES ($1,'1.0.0','sha256:x','\x7b7d',$3,$2,'{}')`, id, publisher, signature)
		return err
	}

	if err := insertPlugin("local.crm", "local"); err != nil {
		t.Fatalf("local app with publisher local must be accepted: %v", err)
	}
	if err := insertPlugin("crm", "acme"); err != nil {
		t.Fatalf("regular plugin must be accepted: %v", err)
	}
	if err := insertPlugin("local.fake", "acme"); err == nil {
		t.Fatal("local.* id with a foreign publisher must be rejected")
	}
	if err := insertPlugin("official", "local"); err == nil {
		t.Fatal("publisher local with a non-local id must be rejected")
	}
	if err := insertPackage("local.crm", "local", ""); err != nil {
		t.Fatalf("unsigned local package must be accepted: %v", err)
	}
	if err := insertPackage("local.other", "local", "sig"); err == nil {
		t.Fatal("a local package must not carry a signature")
	}
	if err := insertPackage("local.third", "acme", "sig"); err == nil {
		t.Fatal("local.* package with foreign publisher must be rejected")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO integration.plugin_trusted_publishers(publisher,public_key_b64) VALUES ('local','k')`); err == nil {
		t.Fatal("local must never become a trusted publisher")
	}

	// 降级：约束消失；清掉 local 数据后再次升级成功。
	testdb.MigrateTo(t, dsn, 232)
	if err := insertPlugin("local.fake", "acme"); err != nil {
		t.Fatalf("after down the guard must be gone: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM integration.plugins WHERE id = 'local.fake'`); err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 234)
	if err := insertPlugin("local.again", "acme"); err == nil {
		t.Fatal("guard must be back after the second up")
	}
}
