package privatedns

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Compile-time check that Mock is persistable.
var _ snapshot.Versioned = (*Mock)(nil)

// pdnsSnapshot is the full serialized state of the Private DNS mock. The
// stores hold fully-exported driver value types (generic-JSON maps and
// pointer scalars included) and round-trip through the generic memstore
// helper; the link revision stores round-trip the same way, so a rollback
// match after a restore compares against the same revisions. The mutex and
// *config.Options are intentionally not captured.
type pdnsSnapshot struct {
	Zones              json.RawMessage `json:"zones,omitempty"`
	Links              json.RawMessage `json:"links,omitempty"`
	Records            json.RawMessage `json:"records,omitempty"`
	LinkRevisions      json.RawMessage `json:"linkRevisions,omitempty"`
	SweptLinks         json.RawMessage `json:"sweptLinks,omitempty"`
	PendingLinks       json.RawMessage `json:"pendingLinks,omitempty"`
	DeferredLinkPurges json.RawMessage `json:"deferredLinkPurges,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the Private DNS mock holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	zones, err := m.zones.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot zones: %w", err)
	}

	links, err := m.links.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot links: %w", err)
	}

	records, err := m.records.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot records: %w", err)
	}

	linkRevisions, err := m.linkRevisions.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot link revisions: %w", err)
	}

	sweptLinks, err := m.sweptLinks.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot swept links: %w", err)
	}

	pendingLinks, err := m.pendingLinks.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot pending links: %w", err)
	}

	deferredLinkPurges, err := m.deferredLinkPurges.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("private dns: snapshot deferred link purges: %w", err)
	}

	return snapshot.Encoded(pdnsSnapshot{
		Zones:              zones,
		Links:              links,
		Records:            records,
		LinkRevisions:      linkRevisions,
		SweptLinks:         sweptLinks,
		PendingLinks:       pendingLinks,
		DeferredLinkPurges: deferredLinkPurges,
	})
}

// Restore rebuilds the mock's state under the original identities: every zone,
// link and record key round-trips unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap pdnsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("private dns: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	// A restored link without a revision entry cannot be matched by any
	// rollback: give it a fresh one.
	m.linksMu.Lock()

	for _, l := range m.links.SortedValues() {
		key := linkKey(l.ResourceGroup, l.ZoneName, l.Name)
		if _, ok := m.linkRevisions.Get(key); !ok {
			m.nextLinkRevisionLocked(key)
		}
	}

	m.linksMu.Unlock()

	return nil
}

// restoreStores loads each store section of the snapshot. The revision
// stores are cleared when their section is absent, so no revision from
// the state being replaced survives the restore.
func (m *Mock) restoreStores(snap *pdnsSnapshot) error {
	loads := []struct {
		name  string
		data  json.RawMessage
		load  func(json.RawMessage) error
		clear func()
	}{
		{"zones", snap.Zones, storeLoader(m.zones), nil},
		{"links", snap.Links, storeLoader(m.links), nil},
		{"records", snap.Records, storeLoader(m.records), nil},
		{"link revisions", snap.LinkRevisions, storeLoader(m.linkRevisions), m.linkRevisions.Clear},
		{"swept links", snap.SweptLinks, storeLoader(m.sweptLinks), m.sweptLinks.Clear},
		{"pending links", snap.PendingLinks, storeLoader(m.pendingLinks), m.pendingLinks.Clear},
		{"deferred link purges", snap.DeferredLinkPurges, storeLoader(m.deferredLinkPurges), m.deferredLinkPurges.Clear},
	}

	for _, l := range loads {
		if len(l.data) == 0 {
			if l.clear != nil {
				l.clear()
			}

			continue
		}

		if err := l.load(l.data); err != nil {
			return fmt.Errorf("private dns: restore %s: %w", l.name, err)
		}
	}

	return nil
}

func storeLoader[V any](s *memstore.Store[V]) func(json.RawMessage) error {
	return func(data json.RawMessage) error {
		return s.LoadSnapshot(data)
	}
}
