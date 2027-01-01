// archguard:path internal/fixtureregistry
package fixtureregistry

import "sync"

// Registry holds entries behind a lock: a holder of the internal layer.
type Registry struct {
	mu      sync.Mutex        // want
	entries map[string]string // want
}

func NewRegistry() *Registry { return &Registry{entries: map[string]string{}} }

func (r *Registry) Put(k, v string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[k] = v
}

// Name returns a plain value: not a holder constructor.
func Name() string { return "registry" }
