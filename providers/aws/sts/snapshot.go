package sts

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

type stsSnapshot struct {
	Sessions json.RawMessage `json:"sessions,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the issued sessions, with their secrets.
// IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	sessions, err := m.sessions.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("sts: snapshot sessions: %w", err)
	}

	return snapshot.Encoded(stsSnapshot{Sessions: sessions})
}

// Restore replaces the sessions with a snapshot. They keep their expiry.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap stsSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("sts: restore: %w", err)
		}
	}

	m.sessions.Clear()

	if len(snap.Sessions) > 0 {
		if err := m.sessions.LoadSnapshot(snap.Sessions); err != nil {
			return fmt.Errorf("sts: restore sessions: %w", err)
		}
	}

	return nil
}
