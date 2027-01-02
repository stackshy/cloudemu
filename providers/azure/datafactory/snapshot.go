package datafactory

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Compile-time check that Mock is persistable.
var _ snapshot.Versioned = (*Mock)(nil)

// dfSnapshot is the full serialized state of the Data Factory mock. The store
// holds fully-exported driver value types (identity, generic-JSON maps included)
// and round-trips through the generic memstore helper; the *config.Options is
// intentionally not captured.
type dfSnapshot struct {
	Factories            json.RawMessage `json:"factories,omitempty"`
	ETagSeq              uint64          `json:"etagSeq,omitempty"`
	LinkedServices       json.RawMessage `json:"linkedServices,omitempty"`
	LinkedServiceETagSeq uint64          `json:"linkedServiceETagSeq,omitempty"`
	Datasets             json.RawMessage `json:"datasets,omitempty"`
	DatasetETagSeq       uint64          `json:"datasetETagSeq,omitempty"`
	Pipelines            json.RawMessage `json:"pipelines,omitempty"`
	PipelineETagSeq      uint64          `json:"pipelineETagSeq,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the factory mock holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	seq := m.etagSeq.Load()
	lsSeq := m.linkedServiceETagSeq.Load()
	dsSeq := m.datasetETagSeq.Load()
	plSeq := m.pipelineETagSeq.Load()

	f, err := m.factories.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot factories: %w", err)
	}

	ls, err := m.linkedServices.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot linked services: %w", err)
	}

	ds, err := m.datasets.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot datasets: %w", err)
	}

	pl, err := m.pipelines.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("azure data factory: snapshot pipelines: %w", err)
	}

	return snapshot.Encoded(dfSnapshot{
		Factories:            f,
		ETagSeq:              seq,
		LinkedServices:       ls,
		LinkedServiceETagSeq: lsSeq,
		Datasets:             ds,
		DatasetETagSeq:       dsSeq,
		Pipelines:            pl,
		PipelineETagSeq:      plSeq,
	})
}

// Restore rebuilds the mock's state under the original identities: every
// resource-group/name key round-trips unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dfSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("azure data factory: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(snap.Factories) > 0 {
		if err := m.factories.LoadSnapshot(snap.Factories); err != nil {
			return fmt.Errorf("azure data factory: restore factories: %w", err)
		}
	}

	_ = m.etagSeq.Mutate(func(v *uint64) error {
		*v = snap.ETagSeq

		return nil
	})

	if len(snap.LinkedServices) > 0 {
		if err := m.linkedServices.LoadSnapshot(snap.LinkedServices); err != nil {
			return fmt.Errorf("azure data factory: restore linked services: %w", err)
		}
	}

	_ = m.linkedServiceETagSeq.Mutate(func(v *uint64) error {
		*v = snap.LinkedServiceETagSeq

		return nil
	})

	if len(snap.Datasets) > 0 {
		if err := m.datasets.LoadSnapshot(snap.Datasets); err != nil {
			return fmt.Errorf("azure data factory: restore datasets: %w", err)
		}
	}

	_ = m.datasetETagSeq.Mutate(func(v *uint64) error {
		*v = snap.DatasetETagSeq

		return nil
	})

	if len(snap.Pipelines) > 0 {
		if err := m.pipelines.LoadSnapshot(snap.Pipelines); err != nil {
			return fmt.Errorf("azure data factory: restore pipelines: %w", err)
		}
	}

	_ = m.pipelineETagSeq.Mutate(func(v *uint64) error {
		*v = snap.PipelineETagSeq

		return nil
	})

	return nil
}
