package insights

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type insightsSnapshot struct {
	Resources     json.RawMessage `json:"resources,omitempty"`
	Diagnostics   json.RawMessage `json:"diagnostics,omitempty"`
	Notifications json.RawMessage `json:"notifications,omitempty"`
}

// Snapshot captures every resource, diagnostic setting and test notification.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	var (
		snap insightsSnapshot
		err  error
	)

	if snap.Resources, err = m.resources.Snapshot(); err != nil {
		return nil, fmt.Errorf("insights: snapshot resources: %w", err)
	}

	if snap.Diagnostics, err = m.diagnostics.Snapshot(); err != nil {
		return nil, fmt.Errorf("insights: snapshot diagnostic settings: %w", err)
	}

	if snap.Notifications, err = m.notifications.Snapshot(); err != nil {
		return nil, fmt.Errorf("insights: snapshot notifications: %w", err)
	}

	return json.Marshal(snap)
}

// Restore replaces the state with a snapshot's.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	if len(data) == 0 {
		return nil
	}

	var snap insightsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("insights: parse snapshot: %w", err)
	}

	if len(snap.Resources) > 0 {
		if err := m.resources.LoadSnapshot(snap.Resources); err != nil {
			return fmt.Errorf("insights: restore resources: %w", err)
		}
	}

	if len(snap.Diagnostics) > 0 {
		if err := m.diagnostics.LoadSnapshot(snap.Diagnostics); err != nil {
			return fmt.Errorf("insights: restore diagnostic settings: %w", err)
		}
	}

	if len(snap.Notifications) > 0 {
		if err := m.notifications.LoadSnapshot(snap.Notifications); err != nil {
			return fmt.Errorf("insights: restore notifications: %w", err)
		}
	}

	return nil
}

// Import adds resources and diagnostic settings recovered from an older
// snapshot format without replacing what is stored.
func (m *Mock) Import(resources []*Resource, settings []*DiagnosticSetting) {
	for _, r := range resources {
		m.resources.Set(resourceKey(r.Subscription, r.ResourceGroup, r.Type, r.Name), r)
	}

	for _, ds := range settings {
		ds.ResourceURI = NormalizeURI(ds.ResourceURI)
		m.diagnostics.Set(diagKey(ds.ResourceURI, ds.Name), ds)
	}
}
