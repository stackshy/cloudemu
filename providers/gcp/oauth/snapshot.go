package oauth

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

type oauthSnapshot struct {
	Tokens json.RawMessage `json:"tokens,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the issued tokens, which are secrets. IncludeBodies is
// unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	tokens, err := m.tokens.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("oauth: snapshot tokens: %w", err)
	}

	return snapshot.Encoded(oauthSnapshot{Tokens: tokens})
}

// Restore replaces the tokens with a snapshot. They keep their expiry.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap oauthSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("oauth: restore: %w", err)
		}
	}

	m.tokens.Clear()

	if len(snap.Tokens) == 0 {
		return nil
	}

	if err := m.tokens.LoadSnapshot(snap.Tokens); err != nil {
		return fmt.Errorf("oauth: restore tokens: %w", err)
	}

	return nil
}
