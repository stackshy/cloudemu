// Package vpcaccess provides an in-memory mock of the Google Serverless VPC
// Access control plane (vpcaccess.googleapis.com/v1). It models connectors and
// the long-running operations their mutating RPCs return. It is control-plane
// only: IAM verbs and any real data-plane traffic routing are out of scope.
package vpcaccess

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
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
}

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

// CreateConnector provisions a new connector with computed output fields carried
// verbatim (already seeded by the wire layer) and returns the completed LRO.
func (m *Mock) CreateConnector(_ context.Context, cfg *vpcdriver.Config) (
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

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)
	if m.connectors.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "connector %q already exists", cfg.ID)
	}

	if err := m.checkConnectorRange(cfg); err != nil {
		return nil, nil, err
	}

	now := m.opts.Clock.Now().UTC()
	res := vpcdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
		CreateTime: now,
		UpdateTime: now,
		Fields:     cfg.Fields,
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
// masked top-level body fields are written; a field outside the mask is left
// untouched. An empty mask replaces every field present in the request body.
func (m *Mock) PatchConnector(_ context.Context, cfg *vpcdriver.Config, mask []string) (
	*vpcdriver.Resource, *vpcdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)

	r, ok := m.connectors.Get(key)
	if !ok {
		return nil, nil, notFoundErr(cfg.Project, cfg.Location, cfg.ID)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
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

// applyMask folds the masked top-level body fields from desired into the stored
// connector. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *vpcdriver.Resource, desired map[string]json.RawMessage, mask []string) {
	if r.Fields == nil {
		r.Fields = map[string]json.RawMessage{}
	}

	if len(mask) == 0 {
		for k, v := range desired {
			r.Fields[k] = append(json.RawMessage(nil), v...)
		}

		return
	}

	for _, path := range mask {
		field := path
		if i := strings.IndexByte(path, '.'); i >= 0 {
			field = path[:i]
		}

		if v, ok := desired[field]; ok {
			r.Fields[field] = append(json.RawMessage(nil), v...)
			continue
		}

		delete(r.Fields, field)
	}
}
