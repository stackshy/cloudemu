package insights

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

type insightsSnapshot struct {
	Resources     json.RawMessage `json:"resources,omitempty"`
	Diagnostics   json.RawMessage `json:"diagnostics,omitempty"`
	Notifications json.RawMessage `json:"notifications,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every resource, diagnostic setting and test notification.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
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

	return snapshot.Encoded(snap)
}

// Restore replaces the state with a snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	var snap insightsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("insights: parse snapshot: %w", err)
	}

	if len(snap.Resources) > 0 {
		if err := m.resources.LoadSnapshot(snap.Resources); err != nil {
			return fmt.Errorf("insights: restore resources: %w", err)
		}

		// Older states hold only what the request named.
		for _, key := range m.resources.Keys() {
			m.resources.Update(key, func(res driver.Resource) driver.Resource {
				fillDefaults(&res)

				return res
			})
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
