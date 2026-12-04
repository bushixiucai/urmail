package providers

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

func dummyFactory(tag string) Factory {
	return func(_ context.Context, _ []byte) (any, error) {
		return tag, nil
	}
}

func TestRegistryAllFiveCategories(t *testing.T) {
	reg := NewRegistry()

	cases := []struct {
		category Category
		name     string
	}{
		{CategoryDNS, "cloudflare"},
		{CategoryAI, "openai"},
		{CategoryStorage, "s3"},
		{CategoryNotify, "webhook"},
		{CategorySMS, "twilio"},
	}

	if got := ValidCategories(); len(got) != 5 {
		t.Fatalf("ValidCategories() len = %d, want 5", len(got))
	}

	for _, tc := range cases {
		if err := reg.Register(tc.category, tc.name, dummyFactory(tc.name)); err != nil {
			t.Fatalf("Register(%q, %q) unexpected error: %v", tc.category, tc.name, err)
		}

		factory, err := reg.Get(tc.category, tc.name)
		if err != nil {
			t.Fatalf("Get(%q, %q) unexpected error: %v", tc.category, tc.name, err)
		}
		instance, err := factory(context.Background(), nil)
		if err != nil {
			t.Fatalf("factory(%q, %q) unexpected error: %v", tc.category, tc.name, err)
		}
		if instance != tc.name {
			t.Fatalf("factory(%q, %q) = %v, want %q", tc.category, tc.name, instance, tc.name)
		}

		listed, err := reg.List(tc.category)
		if err != nil {
			t.Fatalf("List(%q) unexpected error: %v", tc.category, err)
		}
		if !reflect.DeepEqual(listed, []string{tc.name}) {
			t.Fatalf("List(%q) = %v, want [%q]", tc.category, listed, tc.name)
		}
	}
}

func TestRegistryDuplicateRejection(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Register(CategoryDNS, "cloudflare", dummyFactory("cf1")); err != nil {
		t.Fatalf("initial Register failed: %v", err)
	}

	// Exact duplicate and normalized duplicate must both be rejected.
	for _, dupName := range []string{"cloudflare", "Cloudflare", "  CLOUDFLARE  "} {
		err := reg.Register(CategoryDNS, dupName, dummyFactory("cf2"))
		if !errors.Is(err, ErrDuplicateProvider) {
			t.Fatalf("Register duplicate %q error = %v, want ErrDuplicateProvider", dupName, err)
		}
	}

	// Same name in a different category is allowed.
	if err := reg.Register(CategoryAI, "cloudflare", dummyFactory("cf-ai")); err != nil {
		t.Fatalf("Register same name in different category failed: %v", err)
	}
}

func TestRegistryUnknownCategoryRejection(t *testing.T) {
	reg := NewRegistry()
	unknown := Category("billing")

	if err := reg.Register(unknown, "stripe", dummyFactory("stripe")); !errors.Is(err, ErrInvalidCategory) {
		t.Fatalf("Register unknown category error = %v, want ErrInvalidCategory", err)
	}
	if _, err := reg.Get(unknown, "stripe"); !errors.Is(err, ErrInvalidCategory) {
		t.Fatalf("Get unknown category error = %v, want ErrInvalidCategory", err)
	}
	if _, err := reg.List(unknown); !errors.Is(err, ErrInvalidCategory) {
		t.Fatalf("List unknown category error = %v, want ErrInvalidCategory", err)
	}
}

func TestRegistryValidationAndNotFound(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Register(CategoryDNS, "   ", dummyFactory("x")); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("Register empty name error = %v, want ErrEmptyName", err)
	}
	if err := reg.Register(CategoryDNS, "aliyun", nil); !errors.Is(err, ErrNilFactory) {
		t.Fatalf("Register nil factory error = %v, want ErrNilFactory", err)
	}
	if _, err := reg.Get(CategoryDNS, ""); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("Get empty name error = %v, want ErrEmptyName", err)
	}
	if _, err := reg.Get(CategoryDNS, "missing"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("Get missing provider error = %v, want ErrProviderNotFound", err)
	}
}

func TestRegistryListSortedAndEmpty(t *testing.T) {
	reg := NewRegistry()

	empty, err := reg.List(CategoryStorage)
	if err != nil {
		t.Fatalf("List empty category error: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("List empty category = %v, want empty", empty)
	}

	for _, name := range []string{"dnspod", "aliyun", "cloudflare"} {
		if err := reg.Register(CategoryDNS, name, dummyFactory(name)); err != nil {
			t.Fatalf("Register(%q) failed: %v", name, err)
		}
	}

	got, err := reg.List(CategoryDNS)
	if err != nil {
		t.Fatalf("List(dns) error: %v", err)
	}
	want := []string{"aliyun", "cloudflare", "dnspod"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("List(dns) = %v, want %v", got, want)
	}
}

func TestMustRegisterPanicsOnError(t *testing.T) {
	reg := NewRegistry()
	reg.MustRegister(CategoryNotify, "telegram", dummyFactory("tg"))

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected MustRegister to panic on duplicate registration")
		}
	}()
	reg.MustRegister(CategoryNotify, "telegram", dummyFactory("tg2"))
}

func TestDefaultRegistryAndConcurrency(t *testing.T) {
	// Reset DefaultRegistry after test to avoid polluting other tests.
	orig := DefaultRegistry
	DefaultRegistry = NewRegistry()
	defer func() { DefaultRegistry = orig }()

	if err := Register(CategorySMS, "aliyun-sms", dummyFactory("sms")); err != nil {
		t.Fatalf("package Register failed: %v", err)
	}
	if _, err := Get(CategorySMS, "aliyun-sms"); err != nil {
		t.Fatalf("package Get failed: %v", err)
	}
	listed, err := List(CategorySMS)
	if err != nil || !reflect.DeepEqual(listed, []string{"aliyun-sms"}) {
		t.Fatalf("package List = %v, %v; want [aliyun-sms], nil", listed, err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, _ = List(CategorySMS)
			_, _ = Get(CategorySMS, "aliyun-sms")
			_ = Register(CategoryAI, string(rune('a'+id)), dummyFactory("ai"))
		}(i)
	}
	wg.Wait()
}
