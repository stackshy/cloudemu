package sts

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type stsSnapshot struct {
	Sessions   json.RawMessage `json:"sessions,omitempty"`
	Identities json.RawMessage `json:"identities,omitempty"`
}

// Snapshot captures the issued sessions, with their secrets, and the
// identities of unauthenticated ones. IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	sessions, err := m.sessions.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("sts: snapshot sessions: %w", err)
	}

	identities, err := m.identities.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("sts: snapshot identities: %w", err)
	}

	return snapshot.Encoded(stsSnapshot{Sessions: sessions, Identities: identities})
}

// Restore replaces the sessions and identities with a snapshot. Sessions keep
// their expiry.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap stsSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("sts: restore: %w", err)
		}
	}

	m.sessions.Clear()
	m.identities.Clear()

	if len(snap.Sessions) > 0 {
		if err := m.sessions.LoadSnapshot(snap.Sessions); err != nil {
			return fmt.Errorf("sts: restore sessions: %w", err)
		}
	}

	if len(snap.Identities) > 0 {
		if err := m.identities.LoadSnapshot(snap.Identities); err != nil {
			return fmt.Errorf("sts: restore identities: %w", err)
		}
	}

	return nil
}
