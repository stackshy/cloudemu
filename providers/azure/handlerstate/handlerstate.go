// Package handlerstate persists the state that Azure wire handlers keep for
// resource types with no portable driver behind them (Kusto clusters, Event
// Grid system topics and domains). A handler
// registers a Persister under a stable name; the store exports it into a
// snapshot and hands the saved blob back on restore, whichever of the restore
// and the registration comes first.
package handlerstate

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// Persister is implemented by a handler that owns state worth keeping across a
// restart. ExportState leaves file bytes out when includeAssets is false
// (--persist-metadata-only), as S3 leaves object bodies out. ImportState
// replaces the handler's state with the exported blob.
type Persister interface {
	ExportState(includeAssets bool) (json.RawMessage, error)
	ImportState(json.RawMessage) error
}

// Mock stores one exported blob per registered handler.
//
//cloudemu:nointercept carries handler state into snapshots; no operation reaches it
type Mock struct {
	mu         sync.Mutex
	blobs      *memstore.Store[json.RawMessage]
	persisters map[string]Persister
}

// New returns an empty store.
func New() *Mock {
	return &Mock{blobs: memstore.New[json.RawMessage](), persisters: map[string]Persister{}}
}

// Register attaches p under name. A blob restored before the handler existed is
// applied now.
func (m *Mock) Register(name string, p Persister) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.persisters[name] = p

	if blob, ok := m.blobs.Get(name); ok {
		if err := p.ImportState(blob); err != nil {
			return fmt.Errorf("handlerstate: restore %s: %w", name, err)
		}
	}

	return nil
}

// Snapshot exports every registered handler and returns all blobs.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for name, p := range m.persisters {
		blob, err := p.ExportState(o.IncludeBodies)
		if err != nil {
			return nil, fmt.Errorf("handlerstate: export %s: %w", name, err)
		}

		m.blobs.Set(name, blob)
	}

	data, err := m.blobs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("handlerstate: snapshot store: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore loads the blobs and applies each to its registered handler.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.blobs.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("handlerstate: restore store: %w", err)
	}

	for name, p := range m.persisters {
		if blob, ok := m.blobs.Get(name); ok {
			if err := p.ImportState(blob); err != nil {
				return fmt.Errorf("handlerstate: restore %s: %w", name, err)
			}
		}
	}

	return nil
}
