package aps

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// apsSnapshot is the full serialized state of the APS mock. The stores hold
// exported driver types, so they serialize directly, keyed by workspace and
// scraper id. The wired opts and the short-lived client tokens are not
// serialized.
type apsSnapshot struct {
	Workspaces map[string]driver.Workspace `json:"workspaces,omitempty"`
	Scrapers   map[string]driver.Scraper   `json:"scrapers,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. APS is control-plane
// only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := apsSnapshot{}

	if m.workspaces.Len() > 0 {
		snap.Workspaces = m.workspaces.All()
	}

	if m.scrapers.Len() > 0 {
		snap.Scrapers = m.scrapers.All()
	}

	b, err := snapshot.Encoded(snap)
	if err != nil {
		return nil, fmt.Errorf("aps: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every
// workspace and scraper id (and the arn, prometheusEndpoint and computed fields
// derived from it) is preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap apsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("aps: parse snapshot: %w", err)
	}

	for id := range snap.Workspaces {
		m.workspaces.Set(id, snap.Workspaces[id])
	}

	for id := range snap.Scrapers {
		m.scrapers.Set(id, snap.Scrapers[id])
	}

	return nil
}
