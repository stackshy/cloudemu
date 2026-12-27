package healthcareapis

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// snapshotState is the on-disk shape: the workspace, FHIR and DICOM stores keyed
// by their (lowercased) resource ids. The estate tenant id is deterministic
// (minted from a fixed seed in New), so it needs no persistence.
type snapshotState struct {
	Workspaces json.RawMessage `json:"workspaces,omitempty"`
	Fhir       json.RawMessage `json:"fhir,omitempty"`
	Dicom      json.RawMessage `json:"dicom,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every healthcareapis workspace, FHIR service and DICOM
// service. IncludeBodies is unused: these resources hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	workspaces, err := m.workspaces.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("healthcareapis: snapshot workspaces: %w", err)
	}

	fhir, err := m.fhir.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("healthcareapis: snapshot fhir: %w", err)
	}

	dicom, err := m.dicom.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("healthcareapis: snapshot dicom: %w", err)
	}

	data, err := snapshot.Encoded(snapshotState{Workspaces: workspaces, Fhir: fhir, Dicom: dicom})
	if err != nil {
		return nil, fmt.Errorf("healthcareapis: marshal snapshot: %w", err)
	}

	return data, nil
}

// Restore rebuilds every healthcareapis workspace, FHIR service and DICOM service
// under its original id.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(seg.State) == 0 {
		return nil
	}

	var state snapshotState
	if err := json.Unmarshal(seg.State, &state); err != nil {
		return fmt.Errorf("healthcareapis: unmarshal snapshot: %w", err)
	}

	if len(state.Workspaces) > 0 {
		if err := m.workspaces.LoadSnapshot(state.Workspaces); err != nil {
			return fmt.Errorf("healthcareapis: restore workspaces: %w", err)
		}
	}

	if len(state.Fhir) > 0 {
		if err := m.fhir.LoadSnapshot(state.Fhir); err != nil {
			return fmt.Errorf("healthcareapis: restore fhir: %w", err)
		}
	}

	if len(state.Dicom) > 0 {
		if err := m.dicom.LoadSnapshot(state.Dicom); err != nil {
			return fmt.Errorf("healthcareapis: restore dicom: %w", err)
		}
	}

	return nil
}
