// Package vpcaccess provides an in-memory mock of the Google Serverless VPC
// Access control plane (vpcaccess.googleapis.com/v1). It models connectors and
// the long-running operations their mutating RPCs return. It is control-plane
// only: IAM verbs and any real data-plane traffic routing are out of scope.
package vpcaccess

import (
	"context"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

var _ vpcdriver.VPCAccess = (*Mock)(nil)

const connectorsColl = "connectors"

// Mock is the in-memory Serverless VPC Access control-plane implementation. Each
// connector is keyed by its full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	connectors *memstore.Store[vpcdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation

	// subnets is where a connector's subnet is looked up. Nil when the mock
	// runs without a VPC, and then only the reference itself is checked.
	subnets SubnetSource

	// networks verifies that a network-based connector's network exists and
	// that its CIDR range does not overlap a subnetwork. Nil when the mock
	// runs without a VPC.
	networks NetworkChecker
}

// SubnetSource lists the subnetworks of the project stamped on the context.
type SubnetSource interface {
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
}

// NetworkChecker verifies that a connector's network exists in the project
// stamped on the context and that its CIDR range does not overlap a subnetwork.
type NetworkChecker interface {
	CheckConnectorRangeGCP(ctx context.Context, network, cidr string) error
}

// SetSubnetSource wires the VPC a connector's subnet must exist in.
func (m *Mock) SetSubnetSource(src SubnetSource) { m.subnets = src }

// SetNetworkChecker wires the VPC a network-based connector is checked against.
func (m *Mock) SetNetworkChecker(src NetworkChecker) { m.networks = src }

// New creates a new Serverless VPC Access mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:     writes,
		connectors: memstore.New[vpcdriver.Resource](counted),
		opts:       opts,
		ops:        ops,
	}
}

// resourceName builds the full connector resource name.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + connectorsColl + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *vpcdriver.Resource) (*vpcdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, vpcdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *vpcdriver.Operation {
	return &vpcdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type}
}

// CreateConnector provisions a new connector, filling in the output-only and
// defaulted fields, and returns the completed LRO.
func (m *Mock) CreateConnector(ctx context.Context, cfg *vpcdriver.Config) (
	*vpcdriver.Resource, *vpcdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(connectorsColl)
	}

	if cfg.Location == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	if !validConnectorID(cfg.ID) {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument,
			"connector id %q is invalid: it must match ^[a-z][-a-z0-9]{0,23}[a-z0-9]$", cfg.ID)
	}

	fields, err := normalizeFields(cfg.Fields)
	if err != nil {
		return nil, nil, err
	}

	if err := checkSettings(fields); err != nil {
		return nil, nil, err
	}

	if err := m.checkSubnet(ctx, cfg, fields); err != nil {
		return nil, nil, err
	}

	if err := m.checkNetwork(ctx, cfg, fields); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)
	if m.connectors.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "connector %q already exists", cfg.ID)
	}

	if err := m.checkPlacement(cfg, fields); err != nil {
		return nil, nil, err
	}

	setDefaults(fields)

	now := m.opts.Clock.Now().UTC()
	res := vpcdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
		CreateTime: now,
		UpdateTime: now,
		Fields:     fields,
	}
	m.connectors.Set(key, res.Clone())

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetConnector returns a connector by identity, cloned.
func (m *Mock) GetConnector(_ context.Context, project, location, id string) (*vpcdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.connectors.Get(resourceName(project, location, id))
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	out := r.Clone()

	return &out, nil
}

// ListConnectors returns every connector in a project+location, ordered by
// resource name.
func (m *Mock) ListConnectors(_ context.Context, project, location string) ([]vpcdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + connectorsColl + "/"
	all := m.connectors.SortedValues()
	out := make([]vpcdriver.Resource, 0, len(all))

	for i := range all {
		key := resourceName(all[i].Project, all[i].Location, all[i].ID)
		if strings.HasPrefix(key, prefix) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// PatchConnector applies a masked update and returns the completed LRO. Only the
// size and the machine type can change. A masked field absent from the body goes
// back to its default, and an empty mask covers the fields the body sets.
func (m *Mock) PatchConnector(_ context.Context, cfg *vpcdriver.Config, mask []string) (
	*vpcdriver.Resource, *vpcdriver.Operation, error,
) {
	desired, err := normalizeFields(cfg.Fields)
	if err != nil {
		return nil, nil, err
	}

	paths, err := maskPaths(mask, desired)
	if err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)

	r, ok := m.connectors.Get(key)
	if !ok {
		return nil, nil, notFoundErr(cfg.Project, cfg.Location, cfg.ID)
	}

	fields, err := patchFields(cfg.Project, r.Fields, desired, paths)
	if err != nil {
		return nil, nil, err
	}

	r = r.Clone()
	r.Fields = fields
	r.UpdateTime = m.opts.Clock.Now().UTC()
	m.connectors.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// DeleteConnector removes a connector and returns the completed LRO.
func (m *Mock) DeleteConnector(_ context.Context, project, location, id string) (*vpcdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(project, location, id)
	if !m.connectors.Has(key) {
		return nil, notFoundErr(project, location, id)
	}

	m.connectors.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*vpcdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, vpcdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Serverless VPC Access does for a Get/Patch/Delete of a missing connector.
func notFoundErr(project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "connector %q not found", resourceName(project, location, id))
}
