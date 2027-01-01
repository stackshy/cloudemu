package certificatemanager

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// certificatemanagerSnapshot is the full serialized state of the Certificate
// Manager mock. Every store holds fully-exported cmdriver value types keyed
// by their full GCP resource name, so each round-trips through the generic
// memstore helper: no field promotion is needed. The operations are records
// of providers/operations. The wired deps (m.opts) and the RWMutex are
// intentionally not serialized.
type certificatemanagerSnapshot struct {
	Certificates json.RawMessage `json:"certificates,omitempty"`
	Maps         json.RawMessage `json:"maps,omitempty"`
	DNSAuths     json.RawMessage `json:"dnsAuths,omitempty"`
	Entries      json.RawMessage `json:"entries,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every certificate, certificate map and DNS authorization
// as JSON. IncludeBodies is unused: Certificate Manager admin is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var snap certificatemanagerSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Certificates, m.certificates.Snapshot},
		{&snap.Maps, m.maps.Snapshot},
		{&snap.DNSAuths, m.dnsAuths.Snapshot},
		{&snap.Entries, m.entries.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("certificatemanager: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every certificate, certificate map and DNS authorization
// under its original resource name.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap certificatemanagerSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("certificatemanager: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Certificates, m.certificates.LoadSnapshot},
		{snap.Maps, m.maps.LoadSnapshot},
		{snap.DNSAuths, m.dnsAuths.LoadSnapshot},
		{snap.Entries, m.entries.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("certificatemanager: restore store: %w", err)
		}
	}

	return nil
}
