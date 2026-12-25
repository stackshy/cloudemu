package dns

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// dnsSnapshot is the full serialized state of the Azure DNS mock: every store
// keyed by its resource identity (zone ids, record keys, health check ids).
// Zone values carry their nested state (tags, SOA timing on apex records),
// so they round-trip with the zone. The driver-typed stores dump through the
// generic memstore helper, which preserves each key unchanged.
type dnsSnapshot struct {
	Zones        json.RawMessage `json:"zones,omitempty"`
	Records      json.RawMessage `json:"records,omitempty"`
	HealthChecks json.RawMessage `json:"healthChecks,omitempty"`
	// ETagSeq is the etag sequence, so a record set written after a restore
	// gets an etag it never had before and a stale If-Match still fails.
	ETagSeq uint64 `json:"etagSeq,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Azure DNS holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap dnsSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Zones, m.zones.Snapshot},
		{&snap.Records, m.records.Snapshot},
		{&snap.HealthChecks, m.healthChecks.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("azuredns: snapshot store: %w", err)
		}

		*d.dst = b
	}

	snap.ETagSeq = m.etagSeq.Load()

	return snapshot.Encoded(snap)
}

// Restore rebuilds the mock's state under the original identities: zone ids,
// record keys, health check ids, and their nested cross-references survive
// unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dnsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("azuredns: parse snapshot: %w", err)
	}

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Zones, m.zones.LoadSnapshot},
		{snap.Records, m.records.LoadSnapshot},
		{snap.HealthChecks, m.healthChecks.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("azuredns: restore store: %w", err)
		}
	}

	// Keep the higher value, so loading an earlier snapshot cannot move the
	// sequence back and hand out an etag a second time.
	for {
		cur := m.etagSeq.Load()
		if cur >= snap.ETagSeq || m.etagSeq.CompareAndSwap(cur, snap.ETagSeq) {
			break
		}
	}

	return nil
}
