package armdeployments

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// Snapshot captures every deployment record. includeAssets is unused.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	data, err := m.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("armdeployments: snapshot store: %w", err)
	}

	return data, nil
}

// Restore rebuilds every deployment record.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	if len(data) == 0 {
		return nil
	}

	if err := m.store.LoadSnapshot(data); err != nil {
		return fmt.Errorf("armdeployments: restore store: %w", err)
	}

	return nil
}
