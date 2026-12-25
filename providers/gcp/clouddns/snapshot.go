package clouddns

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// dnsSnapshot is the full serialized state of the Cloud DNS mock: every store
// keyed by its resource identity (managed zone ids, record keys, health check
// ids). Zone values carry their nested state (DNSSEC config, visibility
// networks), so they round-trip with the zone. The driver-typed stores dump
// through the generic memstore helper, which preserves each key unchanged.
type dnsSnapshot struct {
	Zones        json.RawMessage `json:"zones,omitempty"`
	Records      json.RawMessage `json:"records,omitempty"`
	HealthChecks json.RawMessage `json:"healthChecks,omitempty"`

	Policies         json.RawMessage `json:"policies,omitempty"`
	ResponsePolicies json.RawMessage `json:"responsePolicies,omitempty"`
	Rules            json.RawMessage `json:"responsePolicyRules,omitempty"`
	ZoneOps          json.RawMessage `json:"zoneOperations,omitempty"`
	Changes          json.RawMessage `json:"changes,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused:
// Cloud DNS holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.recMu.RLock()
	defer m.recMu.RUnlock()

	var snap dnsSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Zones, m.zones.Snapshot},
		{&snap.Records, m.records.Snapshot},
		{&snap.HealthChecks, m.healthChecks.Snapshot},
		{&snap.Policies, m.policies.Snapshot},
		{&snap.ResponsePolicies, m.responsePolicies.Snapshot},
		{&snap.Rules, m.rules.Snapshot},
		{&snap.ZoneOps, m.zoneOps.Snapshot},
		{&snap.Changes, m.changes.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("clouddns: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return json.Marshal(snap)
}

// Restore rebuilds the mock's state under the original identities: managed zone
// ids, record keys, health check ids, and their nested cross-references
// (DNSSEC config, visibility networks) survive unchanged.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap dnsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("clouddns: parse snapshot: %w", err)
	}

	m.recMu.Lock()
	defer m.recMu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Zones, m.zones.LoadSnapshot},
		{snap.Records, m.records.LoadSnapshot},
		{snap.HealthChecks, m.healthChecks.LoadSnapshot},
		{snap.Policies, m.policies.LoadSnapshot},
		{snap.ResponsePolicies, m.responsePolicies.LoadSnapshot},
		{snap.Rules, m.rules.LoadSnapshot},
		{snap.ZoneOps, m.zoneOps.LoadSnapshot},
		{snap.Changes, m.changes.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("clouddns: restore store: %w", err)
		}
	}

	m.backfillDNSNames()

	return nil
}

// backfillDNSNames sets DNSName on zones restored from a snapshot that only
// kept it as a tag.
func (m *Mock) backfillDNSNames() {
	for id := range m.zones.All() {
		m.zones.Update(id, func(z driver.ZoneInfo) driver.ZoneInfo {
			if z.DNSName == "" {
				z.DNSName = z.Tags[driver.GCPDNSNameTag]
			}

			return z
		})
	}
}
