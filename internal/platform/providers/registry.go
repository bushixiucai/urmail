// Package providers implements the compile-time Go interface registry for
// the five infrastructure provider categories: dns, ai, storage, notify, and sms.
package providers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Category identifies one of the five supported compile-time provider categories.
type Category string

const (
	CategoryDNS     Category = "dns"
	CategoryAI      Category = "ai"
	CategoryStorage Category = "storage"
	CategoryNotify  Category = "notify"
	CategorySMS     Category = "sms"
)

var (
	// ErrInvalidCategory is returned when a provider category is not one of the 5 supported categories.
	ErrInvalidCategory = errors.New("providers: invalid provider category")
	// ErrEmptyName is returned when a provider name is empty or whitespace-only.
	ErrEmptyName = errors.New("providers: provider name must not be empty")
	// ErrNilFactory is returned when a nil factory is passed to Register.
	ErrNilFactory = errors.New("providers: provider factory must not be nil")
	// ErrDuplicateProvider is returned when registering a name that already exists in a category.
	ErrDuplicateProvider = errors.New("providers: provider already registered")
	// ErrProviderNotFound is returned when looking up an unregistered provider.
	ErrProviderNotFound = errors.New("providers: provider not found")
)

// Factory constructs a concrete provider instance from raw configuration bytes (e.g. JSON).
type Factory func(ctx context.Context, rawConfig []byte) (any, error)

// ValidCategories returns all five supported provider categories in canonical order.
func ValidCategories() []Category {
	return []Category{
		CategoryDNS,
		CategoryAI,
		CategoryStorage,
		CategoryNotify,
		CategorySMS,
	}
}

// IsValidCategory reports whether category is one of the five supported provider categories.
func IsValidCategory(category Category) bool {
	switch category {
	case CategoryDNS, CategoryAI, CategoryStorage, CategoryNotify, CategorySMS:
		return true
	default:
		return false
	}
}

// Registry stores compile-time provider factories grouped by category.
type Registry struct {
	mu        sync.RWMutex
	providers map[Category]map[string]Factory
}

// NewRegistry creates an initialized Registry for the five provider categories.
func NewRegistry() *Registry {
	m := make(map[Category]map[string]Factory, 5)
	for _, cat := range ValidCategories() {
		m[cat] = make(map[string]Factory)
	}
	return &Registry{providers: m}
}

// DefaultRegistry is the process-wide compile-time provider registry.
var DefaultRegistry = NewRegistry()

// Register registers a provider factory under category and name in DefaultRegistry.
func Register(category Category, name string, factory Factory) error {
	return DefaultRegistry.Register(category, name, factory)
}

// MustRegister registers a provider factory in DefaultRegistry and panics on error.
func MustRegister(category Category, name string, factory Factory) {
	DefaultRegistry.MustRegister(category, name, factory)
}

// Get retrieves a registered provider factory from DefaultRegistry.
func Get(category Category, name string) (Factory, error) {
	return DefaultRegistry.Get(category, name)
}

// List returns the sorted list of registered provider names for category in DefaultRegistry.
func List(category Category) ([]string, error) {
	return DefaultRegistry.List(category)
}

// Register adds a provider factory under category and name.
// It rejects unknown categories, empty names, nil factories, and duplicate registrations.
func (r *Registry) Register(category Category, name string, factory Factory) error {
	if !IsValidCategory(category) {
		return fmt.Errorf("%w: %q", ErrInvalidCategory, category)
	}
	normalized := normalizeName(name)
	if normalized == "" {
		return ErrEmptyName
	}
	if factory == nil {
		return ErrNilFactory
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	bucket := r.providers[category]
	if _, exists := bucket[normalized]; exists {
		return fmt.Errorf("%w: %s/%s", ErrDuplicateProvider, category, normalized)
	}
	bucket[normalized] = factory
	return nil
}

// MustRegister adds a provider factory and panics if registration fails.
func (r *Registry) MustRegister(category Category, name string, factory Factory) {
	if err := r.Register(category, name, factory); err != nil {
		panic(err)
	}
}

// Get looks up a registered provider factory by category and name.
func (r *Registry) Get(category Category, name string) (Factory, error) {
	if !IsValidCategory(category) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidCategory, category)
	}
	normalized := normalizeName(name)
	if normalized == "" {
		return nil, ErrEmptyName
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	factory, ok := r.providers[category][normalized]
	if !ok {
		return nil, fmt.Errorf("%w: %s/%s", ErrProviderNotFound, category, normalized)
	}
	return factory, nil
}

// List returns the sorted names of all providers registered in category.
func (r *Registry) List(category Category) ([]string, error) {
	if !IsValidCategory(category) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidCategory, category)
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	bucket := r.providers[category]
	names := make([]string, 0, len(bucket))
	for name := range bucket {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
