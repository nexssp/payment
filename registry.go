package payments

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/nexssp/kernel/xerr"
)

// Registry holds provider instances for applications that select gateways by
// configuration. It does not create providers or read secrets from the process.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

func NewRegistry(providers ...Provider) (*Registry, error) {
	registry := &Registry{providers: make(map[string]Provider, len(providers))}
	for _, provider := range providers {
		if err := registry.Register(provider); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

func (r *Registry) Register(provider Provider) error {
	if isNilProvider(provider) {
		return xerr.Validation("payments: provider is required")
	}
	name := provider.Name()
	if name == "" || strings.TrimSpace(name) != name || strings.ToLower(name) != name {
		return xerr.Validation("payments: provider name must be non-empty lowercase text")
	}
	if strings.ContainsAny(name, " \t\r\n\x00") {
		return xerr.Validation("payments: provider name contains unsupported characters")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = make(map[string]Provider)
	}
	if _, exists := r.providers[name]; exists {
		return xerr.Conflict(fmt.Sprintf("payments: provider %q is already registered", name), ErrProviderRegistered)
	}
	r.providers[name] = provider
	return nil
}

func isNilProvider(provider Provider) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func (r *Registry) Get(name string) (Provider, error) {
	if r == nil {
		return nil, xerr.NotFound(fmt.Sprintf("payments: provider %q was not found", name), ErrProviderNotFound)
	}
	r.mu.RLock()
	provider, ok := r.providers[name]
	r.mu.RUnlock()
	if !ok {
		return nil, xerr.NotFound(fmt.Sprintf("payments: provider %q was not found", name), ErrProviderNotFound)
	}
	return provider, nil
}

func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.providers))
	for name := range r.providers {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	return names
}
