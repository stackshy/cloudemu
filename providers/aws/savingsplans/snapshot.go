package savingsplans

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

type spSnapshot struct {
	Plans   json.RawMessage   `json:"plans,omitempty"`
	ByToken map[string]string `json:"byToken,omitempty"`
}

// Snapshot captures the purchased plans and the client-token index. The
// offering catalog is static and rebuilt by New. includeAssets is unused.
func (s *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	plans, err := s.plans.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("savingsplans: snapshot plans: %w", err)
	}

	return json.Marshal(spSnapshot{Plans: plans, ByToken: s.byToken})
}

// Restore replaces the plans and the client-token index with a snapshot.
func (s *Mock) Restore(_ context.Context, raw json.RawMessage) error {
	var snap spSnapshot
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &snap); err != nil {
			return fmt.Errorf("savingsplans: restore: %w", err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.plans.Clear()

	if len(snap.Plans) > 0 {
		if err := s.plans.LoadSnapshot(snap.Plans); err != nil {
			return fmt.Errorf("savingsplans: restore plans: %w", err)
		}
	}

	s.byToken = map[string]string{}
	maps.Copy(s.byToken, snap.ByToken)

	return nil
}
