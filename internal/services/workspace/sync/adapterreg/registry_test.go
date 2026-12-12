package adapterreg_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/adapterreg"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

type marker struct {
	synctypes.SpokeAdapter
	name string
}

type fac struct {
	name string
	err  error
	got  *synctypes.LinkRef
}

func (f *fac) Open(_ context.Context, l synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	f.got = &l
	if f.err != nil {
		return nil, f.err
	}
	return marker{name: f.name}, nil
}

func TestSyncRegistryDispatchesByScheme(t *testing.T) {
	r := adapterreg.New()
	prov, dav := &fac{name: "provider"}, &fac{name: "dav"}
	if err := r.Register("provider", prov); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("HTTPS", dav); err != nil {
		t.Fatal(err)
	}
	for ep, want := range map[string]string{
		"provider://agenda/src":         "provider",
		"PROVIDER://agenda/src":         "provider",
		"https://dav.example.com/cal":   "dav",
		"  https://dav.example.com/cal": "dav",
	} {
		ad, err := r.Open(context.Background(), synctypes.LinkRef{Endpoint: ep})
		if err != nil || ad.(marker).name != want {
			t.Fatalf("%q → %v %v", ep, ad, err)
		}
	}
}

func TestSyncRegistryUnknownSchemeIsNoAdapter(t *testing.T) {
	r := adapterreg.New()
	r.MustRegister("provider", &fac{name: "p"})
	for _, ep := range []string{"", "https://x/y", "ftp://x", "provider", "://x", "javascript:alert(1)", "file:///etc/passwd"} {
		if _, err := r.Open(context.Background(), synctypes.LinkRef{Endpoint: ep}); !errors.Is(err, engine.ErrNoAdapter) {
			t.Fatalf("%q: %v", ep, err)
		}
	}
}

func TestSyncRegistryRejectsDuplicateAndBadRegistrations(t *testing.T) {
	r := adapterreg.New()
	if err := r.Register("provider", &fac{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("provider", &fac{}); err == nil {
		t.Fatal("silently replacing another task's factory must be an error")
	}
	for _, s := range []string{"", " ", "a:b", "a/b"} {
		if err := r.Register(s, &fac{}); err == nil {
			t.Fatalf("scheme %q accepted", s)
		}
	}
	if err := r.Register("x", nil); err == nil {
		t.Fatal("nil factory accepted")
	}
}

func TestSyncRegistryPassesFactoryErrorsThrough(t *testing.T) {
	r := adapterreg.New()
	boom := &synctypes.AdapterError{Code: synctypes.ErrSourceForbidden}
	r.MustRegister("provider", &fac{err: boom})
	if _, err := r.Open(context.Background(), synctypes.LinkRef{Endpoint: "provider://a/b"}); !errors.Is(err, boom) {
		t.Fatalf("%v", err)
	}
}
