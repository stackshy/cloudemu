package appflow

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// appflowSnapshot is the full serialized state of the AppFlow mock, keyed by flow
// name, connector-profile name and connector label. The wired opts and
// cross-service seams are not serialized.
type appflowSnapshot struct {
	Flows    map[string]driver.Flow             `json:"flows,omitempty"`
	Profiles map[string]driver.ConnectorProfile `json:"connectorProfiles,omitempty"`
	// Executions is keyed by flow name; absent in older snapshots.
	Executions map[string][]executionRecord `json:"executions,omitempty"`
	// Connectors is keyed by connector label; absent in older snapshots.
	Connectors map[string]connectorRecord `json:"connectors,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused. AppFlow is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	snap := appflowSnapshot{}

	if m.flows.Len() > 0 {
		snap.Flows = m.flows.All()
	}

	if m.profiles.Len() > 0 {
		snap.Profiles = m.profiles.All()
	}

	if m.executions.Len() > 0 {
		snap.Executions = m.executions.All()
	}

	if m.connectors.Len() > 0 {
		snap.Connectors = m.connectors.All()
	}

	b, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("appflow: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every flow
// name and connector-profile name (and the ARNs derived from them) is preserved,
// so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap appflowSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("appflow: parse snapshot: %w", err)
	}

	for name := range snap.Flows {
		f := snap.Flows[name]
		// Snapshots taken before schema versions were tracked carry none.
		f.SchemaVersion = max(f.SchemaVersion, initialSchemaVersion)
		m.flows.Set(name, f)
	}

	for name := range snap.Profiles {
		m.profiles.Set(name, snap.Profiles[name])
	}

	for name := range snap.Executions {
		m.executions.Set(name, snap.Executions[name])
	}

	for label := range snap.Connectors {
		m.connectors.Set(label, snap.Connectors[label])
	}

	return nil
}
