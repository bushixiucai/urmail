package provideradapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

var bg = context.Background()

const (
	rigPlugin = "agenda-app"
	rigSource = "agenda"
	rigDecl   = "agenda_sync"
)

var rigSalt = []byte("rig-tenant-salt")

type recorded struct {
	Op      string
	Mailbox int64
	ID      string
	Payload json.RawMessage
}

// fakeGrants 是可控的 GrantChecker：记录 write 标志，可在指定调用序号上撤权。
type fakeGrants struct {
	mu        sync.Mutex
	binding   provideradapter.Binding
	resolveEr error
	checkEr   error
	checks    []bool
	// revokeAfter > 0：第 N 次 Check 起返回 ErrGrantRevoked（1 起）。
	revokeAfter int
}

func (g *fakeGrants) Resolve(context.Context, synctypes.Owner, synctypes.Kind, string, string) (provideradapter.Binding, error) {
	return g.binding, g.resolveEr
}

func (g *fakeGrants) Check(_ context.Context, _ synctypes.Owner, _ provideradapter.Binding, write bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.checks = append(g.checks, write)
	if g.checkEr != nil {
		return g.checkEr
	}
	if g.revokeAfter > 0 && len(g.checks) >= g.revokeAfter {
		return provideradapter.ErrGrantRevoked
	}
	return nil
}

func (g *fakeGrants) revoke() {
	g.mu.Lock()
	g.checkEr = provideradapter.ErrGrantRevoked
	g.mu.Unlock()
}

// rig 把适配器接到 plugingo.MemorySourceSync（经 HandleSourceSync + JSON 往返），并允许按操作注入原始响应 / 传输错误。
type rig struct {
	t      *testing.T
	kind   synctypes.Kind
	mem    *plugingo.MemorySourceSync
	grants *fakeGrants
	safe   atomic.Bool
	// override 返回非 nil 的响应或错误时取代内置提供方。
	override func(op string, payload json.RawMessage) (*plugingo.ProviderResponse, error)

	mu    sync.Mutex
	calls []recorded

	factory *provideradapter.Factory
	ad      synctypes.SpokeAdapter
}

type rigOpt func(*rigCfg)

type rigCfg struct {
	kind   synctypes.Kind
	decl   plugingo.SourceSyncDecl
	mem    plugingo.MemorySourceSyncConfig
	noSalt bool
}

func withKind(k synctypes.Kind) rigOpt { return func(c *rigCfg) { c.kind = k } }
func withDecl(f func(*plugingo.SourceSyncDecl)) rigOpt {
	return func(c *rigCfg) { f(&c.decl) }
}
func withMem(f func(*plugingo.MemorySourceSyncConfig)) rigOpt {
	return func(c *rigCfg) { f(&c.mem) }
}

func newRig(t *testing.T, opts ...rigOpt) *rig {
	t.Helper()
	cfg := rigCfg{kind: synctypes.KindCalendar, decl: plugingo.SourceSyncDecl{ID: rigDecl, SourceID: rigSource,
		Features: []string{"changes", "etag", "delete", "multiget"}, MaxBatch: 50, MaxOpsPerMinute: 120, ItemMaxBytes: 262144}}
	for _, o := range opts {
		o(&cfg)
	}
	r := &rig{t: t, kind: cfg.kind, mem: plugingo.NewMemorySourceSync(cfg.mem)}
	contract, _, _ := provideradapter.SyncContract(cfg.kind)
	r.grants = &fakeGrants{binding: provideradapter.Binding{PluginID: rigPlugin, SourceID: rigSource, Kind: cfg.kind, Contract: contract, Decl: cfg.decl}}
	deps := provideradapter.Deps{Caller: callerFn(r.call), Grants: r.grants,
		SafeMode: func(context.Context) (bool, error) { return r.safe.Load(), nil }}
	if !cfg.noSalt {
		deps.SaltFor = func(int64) []byte { return rigSalt }
	}
	r.factory = provideradapter.NewFactory(deps)
	ad, err := r.factory.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 7, MailboxID: 42}, Kind: cfg.kind,
		Endpoint: "provider://" + rigPlugin + "/" + rigSource, Direction: "both"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	r.ad = ad
	return r
}

type callerFn func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error)

func (f callerFn) Call(ctx context.Context, _ string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	return f(ctx, req)
}

func (r *rig) call(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	r.mu.Lock()
	r.calls = append(r.calls, recorded{Op: req.Operation, Mailbox: req.MailboxID, ID: req.ID, Payload: req.Payload})
	r.mu.Unlock()
	if r.override != nil {
		if resp, err := r.override(req.Operation, req.Payload); resp != nil || err != nil {
			if resp == nil {
				return plugingo.ProviderResponse{}, err
			}
			return *resp, err
		}
	}
	raw, _ := json.Marshal(req)
	var in plugingo.ProviderRequest
	_ = json.Unmarshal(raw, &in)
	out := plugingo.HandleSourceSync(in, r.mem)
	raw, _ = json.Marshal(out)
	var resp plugingo.ProviderResponse
	_ = json.Unmarshal(raw, &resp)
	return resp, nil
}

func (r *rig) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *rig) lastCall() recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		r.t.Fatal("no provider call recorded")
	}
	return r.calls[len(r.calls)-1]
}

func (r *rig) opsSeen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ops := make([]string, 0, len(r.calls))
	for _, c := range r.calls {
		ops = append(ops, c.Op)
	}
	return ops
}

func okData(v any) *plugingo.ProviderResponse {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return &plugingo.ProviderResponse{OK: true, Data: raw}
}

func errResp(code string) *plugingo.ProviderResponse { return &plugingo.ProviderResponse{Error: code} }

func adapterErr(t *testing.T, err error) *synctypes.AdapterError {
	t.Helper()
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) {
		t.Fatalf("want *AdapterError, got %T: %v", err, err)
	}
	return ae
}

func wantCode(t *testing.T, err error, code synctypes.ErrorCode) *synctypes.AdapterError {
	t.Helper()
	ae := adapterErr(t, err)
	if ae.Code != code {
		t.Fatalf("code = %s (cause %v), want %s", ae.Code, ae.Cause, code)
	}
	return ae
}

func ics(uid, summary string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTART:20260102T090000Z\r\nSUMMARY:" + summary + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func repeat(s string, n int) string { return strings.Repeat(s, n) }

func hash(salt []byte, addr string) [32]byte { return sched.HashAddress(salt, addr) }
