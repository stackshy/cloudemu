// Package kusto is the in-memory Azure Data Explorer (Microsoft.Kusto):
// clusters, their databases, and the tables clients create through the query
// endpoint.
package kusto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

var (
	_ driver.Kusto       = (*Mock)(nil)
	_ snapshot.Versioned = (*Mock)(nil)
)

// Mock is the Azure Data Explorer of one subscription set.
type Mock struct {
	containers.Reporter

	clock config.Clock

	// mu keeps clusters, databases and tables in step. Control commands hold it
	// for reading. Making a cluster, a delete with its tables, and a snapshot
	// hold it for writing.
	mu       sync.RWMutex
	clusters *memstore.Store[clusterData] // by clusterKey
	tables   *memstore.Store[tableData]   // by tableKey

	writes *memstore.Counter // of the whole state, for Generation
}

// clusterData is a cluster with its databases by lower-cased name.
type clusterData struct {
	Cluster   driver.Cluster             `json:"cluster"`
	Databases map[string]driver.Database `json:"databases,omitempty"`
}

// New returns a Mock with no clusters.
func New(o *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, clock: o.Clock, clusters: memstore.New[clusterData](counted), tables: memstore.New[tableData](counted)}
}

func (m *Mock) now() time.Time { return m.clock.Now().UTC() }

// clusterKey is the store key of a cluster. ARM compares all three parts
// case-insensitively.
func clusterKey(ref driver.ClusterRef) string {
	return strings.ToLower(ref.Subscription + "/" + ref.ResourceGroup + "/" + ref.Name)
}

// kustoSnapshot is the saved state: every cluster with its databases, and
// every table.
type kustoSnapshot struct {
	Clusters json.RawMessage `json:"clusters"`
	Tables   json.RawMessage `json:"tables"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot saves the clusters, databases and tables.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	clusters, err := m.clusters.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("kusto: snapshot clusters: %w", err)
	}

	tables, err := m.tables.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("kusto: snapshot tables: %w", err)
	}

	return snapshot.Encoded(kustoSnapshot{Clusters: clusters, Tables: tables})
}

// Restore loads the saved clusters, databases and tables under their keys.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	var in kustoSnapshot
	if err := seg.Decode(&in); err != nil {
		return fmt.Errorf("kusto: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.clusters.LoadSnapshot(in.Clusters); err != nil {
		return fmt.Errorf("kusto: restore clusters: %w", err)
	}

	if err := m.tables.LoadSnapshot(in.Tables); err != nil {
		return fmt.Errorf("kusto: restore tables: %w", err)
	}

	return nil
}
