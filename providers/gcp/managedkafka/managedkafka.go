// Package managedkafka provides an in-memory mock of the Google Cloud Managed
// Service for Apache Kafka control plane (managedkafka.googleapis.com/v1). It
// models clusters, the topics nested under them, and the long-running
// operations cluster mutations return. It is control-plane only: there are no
// brokers and no produce/consume data plane.
package managedkafka

import (
	"context"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ mkdriver.ManagedKafka = (*Mock)(nil)

const (
	clustersColl = "clusters"
	topicsColl   = "topics"

	// stateActive is the steady state a cluster reports. stateCreating is the
	// transient state a new cluster reports for a settle window under
	// config.Options.AsyncSettle (real Managed Kafka passes through CREATING);
	// with AsyncSettle off (the default) a new cluster is ACTIVE at once.
	stateActive   = "ACTIVE"
	stateCreating = "CREATING"

	// defaultKafkaVersion is the version the real API assigns when a create
	// leaves kafkaVersion unset.
	defaultKafkaVersion = "3.7.x"

	// apiVersion is the OperationMetadata.apiVersion every operation reports.
	apiVersion = "v1"

	opCreate = "create"
	opUpdate = "update"
	opDelete = "delete"
)

// Mock is the in-memory Managed Kafka control-plane implementation. Clusters and
// topics are keyed by their full GCP resource names.
type Mock struct {
	mu sync.RWMutex

	clusters *memstore.Store[mkdriver.Cluster]
	topics   *memstore.Store[mkdriver.Topic]

	// creating overlays a transient CREATING window (keyed by cluster name) on
	// the stored ACTIVE state; inert unless config.Options.AsyncSettle is set.
	creating *settle.Set

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Managed Kafka mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		clusters: memstore.New[mkdriver.Cluster](counted),
		topics:   memstore.New[mkdriver.Topic](counted),
		creating: settle.NewSet(),
		opts:     opts,
		ops:      ops,
	}
}

// clusterName builds the full cluster resource name.
func clusterName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + clustersColl + "/" + id
}

// topicName builds the full topic resource name.
func topicName(project, location, clusterID, id string) string {
	return clusterName(project, location, clusterID) + "/" + topicsColl + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *mkdriver.Cluster) (*mkdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, mkdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *mkdriver.Operation {
	return &mkdriver.Operation{
		Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type,
		APIVersion: apiVersion, CreateTime: rec.Created, EndTime: rec.Ended,
	}
}

// observe returns a clone of stored with its settle window overlaid on State.
func (m *Mock) observe(key string, stored *mkdriver.Cluster) mkdriver.Cluster {
	out := stored.Clone()
	out.State = m.creating.State(key, m.opts.Clock.Now(), out.State)

	return out
}

// CreateCluster validates and stores a new cluster (defaulting kafkaVersion and
// rebalanceConfig.mode as the real API does) and returns the completed LRO. The
// cluster reports ACTIVE, or CREATING for a settle window under AsyncSettle.
func (m *Mock) CreateCluster(_ context.Context, c *mkdriver.Cluster) (*mkdriver.Cluster, *mkdriver.Operation, error) {
	if err := validateClusterID(c.ID); err != nil {
		return nil, nil, err
	}

	if err := validateKmsKey(c.KmsKey, c.Location); err != nil {
		return nil, nil, err
	}

	stored := c.Clone()
	applyClusterDefaults(&stored)

	if err := validateCluster(&stored); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterName(c.Project, c.Location, c.ID)
	if m.clusters.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "cluster %q already exists", key)
	}

	now := m.opts.Clock.Now().UTC()
	stored.State = stateActive
	stored.BrokerCount = brokersFor(stored.VcpuCount)
	stored.CreateTime = now
	stored.UpdateTime = now
	m.clusters.Set(key, stored)
	m.creating.Begin(key, stateCreating, now, m.opts.SettleDuration(settle.DefaultClusterSettle))

	out := m.observe(key, &stored)

	op, err := m.newOp(c.Project, c.Location, opCreate, key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetCluster returns a cluster by identity, cloned.
func (m *Mock) GetCluster(_ context.Context, project, location, id string) (*mkdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := clusterName(project, location, id)

	c, ok := m.clusters.Get(key)
	if !ok {
		return nil, clusterNotFound(project, location, id)
	}

	out := m.observe(key, &c)

	return &out, nil
}

// ListClusters returns every cluster in a project+location, ordered by name.
func (m *Mock) ListClusters(_ context.Context, project, location string) ([]mkdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + clustersColl + "/"
	all := m.clusters.SortedValues()
	out := make([]mkdriver.Cluster, 0, len(all))

	for i := range all {
		if key := clusterName(all[i].Project, all[i].Location, all[i].ID); strings.HasPrefix(key, prefix) {
			out = append(out, m.observe(key, &all[i]))
		}
	}

	return out, nil
}

// UpdateCluster applies the masked fields of c to the stored cluster,
// re-validates the result, and returns the completed LRO. Unknown, immutable and
// output-only mask paths are rejected with INVALID_ARGUMENT before anything
// changes.
func (m *Mock) UpdateCluster(_ context.Context, c *mkdriver.Cluster, mask []string) (
	*mkdriver.Cluster, *mkdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterName(c.Project, c.Location, c.ID)

	stored, ok := m.clusters.Get(key)
	if !ok {
		return nil, nil, clusterNotFound(c.Project, c.Location, c.ID)
	}

	next := stored.Clone()
	if err := applyClusterMask(&next, c, mask); err != nil {
		return nil, nil, err
	}

	applyClusterDefaults(&next)

	if err := validateCluster(&next); err != nil {
		return nil, nil, err
	}

	oldBrokers := brokerCount(&stored)
	newBrokers := brokerCount(&next)

	if err := validateDownscale(next.VcpuCount, oldBrokers); err != nil {
		return nil, nil, err
	}

	if err := validateUpscaleBrokerDrop(&stored, &next, oldBrokers, newBrokers); err != nil {
		return nil, nil, err
	}

	next.BrokerCount = newBrokers
	next.UpdateTime = m.opts.Clock.Now().UTC()
	m.clusters.Set(key, next)

	out := m.observe(key, &next)

	op, err := m.newOp(c.Project, c.Location, opUpdate, key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// DeleteCluster removes a cluster together with every topic under it and returns
// the completed LRO.
func (m *Mock) DeleteCluster(_ context.Context, project, location, id string) (*mkdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterName(project, location, id)
	if !m.clusters.Has(key) {
		return nil, clusterNotFound(project, location, id)
	}

	m.clusters.Delete(key)
	m.creating.Clear(key)

	prefix := key + "/" + topicsColl + "/"
	for _, k := range m.topics.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.topics.Delete(k)
		}
	}

	return m.newOp(project, location, opDelete, key, nil)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*mkdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, mkdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// clusterNotFound builds the NOT_FOUND error carrying the full resource name.
func clusterNotFound(project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "cluster %q not found", clusterName(project, location, id))
}
