package aps

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// apsSnapshot is the full serialized state of the APS mock. The stores hold
// exported driver types, so they serialize directly, keyed by workspace and
// scraper id. The wired opts and the short-lived client tokens are not
// serialized.
type apsSnapshot struct {
	Workspaces map[string]driver.Workspace `json:"workspaces,omitempty"`
	Scrapers   map[string]driver.Scraper   `json:"scrapers,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused. APS is control-plane
// only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	snap := apsSnapshot{}

	if m.workspaces.Len() > 0 {
		snap.Workspaces = m.workspaces.All()
	}

	if m.scrapers.Len() > 0 {
		snap.Scrapers = m.scrapers.All()
	}

	b, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("aps: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every
// workspace and scraper id (and the arn, prometheusEndpoint and computed fields
// derived from it) is preserved, so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap apsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("aps: parse snapshot: %w", err)
	}

	for id := range snap.Workspaces {
		w := snap.Workspaces[id]
		countRules(&w)
		m.workspaces.Set(id, w)
	}

	for id := range snap.Scrapers {
		m.scrapers.Set(id, snap.Scrapers[id])
	}

	return nil
}

// countRules fills in the rule counts of a workspace from a snapshot taken
// before they were recorded, so the restored rules count toward the quota. Rules
// files were not validated then either; one that does not parse counts as empty.
func countRules(w *driver.Workspace) {
	for name := range w.RuleGroups {
		ns := w.RuleGroups[name]
		if ns.RuleCount != 0 {
			continue
		}

		if n, err := checkRulesFile(name, ns.Data); err == nil {
			ns.RuleCount = n
			w.RuleGroups[name] = ns
		}
	}
}
