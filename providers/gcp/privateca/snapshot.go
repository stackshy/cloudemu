package privateca

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// privatecaSnapshot is the full serialized state of the Certificate Authority
// Service mock. Every store holds fully-exported pcadriver value types keyed
// by their full GCP resource name, so each round-trips through the generic
// memstore helper: no field promotion is needed. The operations are records of
// providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type privatecaSnapshot struct {
	Pools        json.RawMessage `json:"pools,omitempty"`
	Authorities  json.RawMessage `json:"authorities,omitempty"`
	Templates    json.RawMessage `json:"templates,omitempty"`
	Certificates json.RawMessage `json:"certificates,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every CA pool, certificate authority, certificate template
// and certificate as JSON. IncludeBodies is unused: CA Service admin is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap privatecaSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Pools, m.pools.Snapshot},
		{&snap.Authorities, m.authorities.Snapshot},
		{&snap.Templates, m.templates.Snapshot},
		{&snap.Certificates, m.certificates.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("privateca: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every CA pool, certificate authority, certificate template
// and certificate under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap privatecaSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("privateca: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Pools, m.pools.LoadSnapshot},
		{snap.Authorities, m.authorities.LoadSnapshot},
		{snap.Templates, m.templates.LoadSnapshot},
		{snap.Certificates, m.certificates.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("privateca: restore store: %w", err)
		}
	}

	return nil
}
