package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func newStore(t *testing.T) (*ConfirmStore, *ConfirmStore) {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	if _, err := platform.Pool.Exec(context.Background(), `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities,publisher)
		VALUES('crm','1.0.0','sha256:' || repeat('a',64),'{}'::jsonb,true,'running','all',ARRAY['mcp.tool:expose'],true,ARRAY[]::text[],$1)`, plugin.OfficialPublisher); err != nil {
		t.Fatal(err)
	}
	// 以受 RLS 约束的应用角色运行，确保策略与授权真实可用。
	return NewConfirmStore(app.Pool), NewConfirmStore(platform.Pool)
}

func newConfirmation(t *testing.T, s *ConfirmStore, mailbox int64, args string, now time.Time) Confirmation {
	t.Helper()
	canon, sha, err := CanonicalArgs(json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(context.Background(), Confirmation{MailboxID: mailbox, PluginID: "crm", ToolID: "purge", Risk: "destructive",
		ArgsSHA256: sha, Args: canon, Summary: "crm.purge " + string(canon), AuthType: "oauth"}, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return c
}

func TestConfirmStoreLifecyclePG(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	c := newConfirmation(t, s, 1, `{"id":"42"}`, now)
	_, sha, _ := CanonicalArgs(json.RawMessage(`{"id":"42"}`))

	// pending 不可消耗。
	if err := s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha, now); !errors.Is(err, ErrConfirmNotUsable) {
		t.Fatalf("consume pending: %v", err)
	}
	// 其他邮箱既看不到也不能决定。
	if _, err := s.Get(ctx, 2, c.ConfirmID, now); !errors.Is(err, ErrConfirmNotFound) {
		t.Fatalf("foreign get: %v", err)
	}
	if _, err := s.Decide(ctx, 2, c.ConfirmID, true, now); !errors.Is(err, ErrConfirmNotFound) {
		t.Fatalf("foreign decide: %v", err)
	}
	if open, _ := s.ListOpen(ctx, 2, now); len(open) != 0 {
		t.Fatalf("foreign list: %v", open)
	}
	if open, _ := s.ListOpen(ctx, 1, now); len(open) != 1 || open[0].ConfirmID != c.ConfirmID || open[0].AuthType != "oauth" {
		t.Fatalf("list: %+v", open)
	}
	got, err := s.Decide(ctx, 1, c.ConfirmID, true, now)
	if err != nil || got.Status != ConfirmApproved {
		t.Fatalf("approve: %+v %v", got, err)
	}
	// 重复决定被拒绝（不可由批准翻转成拒绝）。
	if _, err := s.Decide(ctx, 1, c.ConfirmID, false, now); !errors.Is(err, ErrConfirmState) {
		t.Fatalf("re-decide: %v", err)
	}
	// 任何一项不匹配都不会消耗记录。
	for name, call := range map[string]func() error{
		"mailbox": func() error { return s.Consume(ctx, 2, c.ConfirmID, "crm", "purge", sha, now) },
		"plugin":  func() error { return s.Consume(ctx, 1, c.ConfirmID, "other", "purge", sha, now) },
		"tool":    func() error { return s.Consume(ctx, 1, c.ConfirmID, "crm", "find", sha, now) },
		"args":    func() error { return s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha[:63]+"0", now) },
		"expired": func() error { return s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha, now.Add(ConfirmTTL)) },
	} {
		if err := call(); !errors.Is(err, ErrConfirmNotUsable) {
			t.Errorf("%s mismatch consumed or errored differently: %v", name, err)
		}
	}
	if err := s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha, now); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if err := s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha, now); !errors.Is(err, ErrConfirmNotUsable) {
		t.Fatalf("second consume: %v", err)
	}
	after, _ := s.Get(ctx, 1, c.ConfirmID, now)
	if after.Status != ConfirmExecuted || string(after.Args) != "{}" {
		t.Fatalf("executed record keeps plaintext args or wrong status: %+v", after)
	}
}

func TestConfirmStoreConsumeIsSingleUseUnderRacePG(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	c := newConfirmation(t, s, 1, `{"id":"1"}`, now)
	_, sha, _ := CanonicalArgs(json.RawMessage(`{"id":"1"}`))
	if _, err := s.Decide(ctx, 1, c.ConfirmID, true, now); err != nil {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.Consume(ctx, 1, c.ConfirmID, "crm", "purge", sha, now) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("a destructive confirmation executed %d times", wins.Load())
	}
}

func TestConfirmStoreLimitsDenyExpiryAndPurgePG(t *testing.T) {
	s, platformStore := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < MaxPendingPerMailbox; i++ {
		newConfirmation(t, s, 1, `{"i":`+string(rune('0'+i))+`}`, now)
	}
	_, sha, _ := CanonicalArgs(json.RawMessage(`{}`))
	if _, err := s.Create(ctx, Confirmation{MailboxID: 1, PluginID: "crm", ToolID: "purge", Risk: "destructive", ArgsSHA256: sha}, now); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("pending cap: %v", err)
	}
	// 其他邮箱不受影响。
	newConfirmation(t, s, 2, `{"x":1}`, now)
	// 过期的 pending 不计入上限。
	later := now.Add(ConfirmTTL + time.Second)
	newConfirmation(t, s, 1, `{"later":1}`, later)

	open, _ := s.ListOpen(ctx, 2, now)
	d, err := s.Decide(ctx, 2, open[0].ConfirmID, false, now)
	if err != nil || d.Status != ConfirmDenied {
		t.Fatalf("deny: %+v %v", d, err)
	}
	if err := s.Consume(ctx, 2, d.ConfirmID, "crm", "purge", d.ArgsSHA256, now); !errors.Is(err, ErrConfirmNotUsable) {
		t.Fatalf("consume denied: %v", err)
	}
	// 过期后不能批准。
	old, _ := s.ListOpen(ctx, 1, now)
	if _, err := s.Decide(ctx, 1, old[len(old)-1].ConfirmID, true, later); !errors.Is(err, ErrConfirmState) {
		t.Fatalf("approve expired: %v", err)
	}
	if g, _ := s.Get(ctx, 1, old[len(old)-1].ConfirmID, later); g.Status != ConfirmExpired {
		t.Fatalf("expired status = %s", g.Status)
	}
	// 清理只删除过期超过一天的记录。
	if n, err := platformStore.Purge(ctx, later); err != nil || n != 0 {
		t.Fatalf("purge early: %d %v", n, err)
	}
	if n, err := platformStore.Purge(ctx, now.Add(26*time.Hour)); err != nil || n < int64(MaxPendingPerMailbox) {
		t.Fatalf("purge: %d %v", n, err)
	}
}

func TestConfirmStoreRejectsMalformedRowsPG(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, Confirmation{MailboxID: 1, PluginID: "crm", ToolID: "Bad.Tool", Risk: "destructive", ArgsSHA256: "00"}, time.Now()); err == nil {
		t.Fatal("database constraints must reject malformed rows")
	}
	if _, err := s.Create(ctx, Confirmation{MailboxID: 1, PluginID: "ghost", ToolID: "purge", Risk: "destructive",
		ArgsSHA256: "0000000000000000000000000000000000000000000000000000000000000000"}, time.Now()); err == nil {
		t.Fatal("unknown plugin must violate the foreign key")
	}
}
