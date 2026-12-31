// Package datafusion provides an in-memory mock of the Google Cloud Data Fusion
// control plane (datafusion.googleapis.com/v1). It models instances and the
// long-running operations their mutating RPCs return, plus the :restart custom
// verb and the instance lifecycle state machine. It is control-plane only: the
// CDAP pipeline/data plane, DNS peerings, and IAM policy verbs are out of scope.
package datafusion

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
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafusion/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ dfdriver.DataFusion = (*Mock)(nil)

const instancesColl = "instances"

// Mock is the in-memory Data Fusion control-plane implementation. Instances are
// keyed by their full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	instances *memstore.Store[dfdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Data Fusion mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		instances: memstore.New[dfdriver.Resource](counted),
		opts:      opts,
		ops:       ops,
	}
}

// instanceName builds the full resource name of an instance.
func instanceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + instancesColl + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(
	project, location, opType, target string, res *dfdriver.Resource,
) (*dfdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, dfdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *dfdriver.Operation {
	return &dfdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created}
}

// CreateInstance provisions a new instance. It settles synchronously to ACTIVE
// (a real create takes ~20min and lands ACTIVE; the emulator must land ACTIVE or
// a Terraform apply hangs / drifts).
func (m *Mock) CreateInstance(_ context.Context, cfg *dfdriver.Config) (
	*dfdriver.Resource, *dfdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(instancesColl)
	}

	if cfg.Location == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceName(cfg.Project, cfg.Location, cfg.ID)
	if m.instances.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "instance %q already exists", cfg.ID)
	}

	now := m.opts.Clock.Now().UTC()
	res := dfdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
		State:      dfdriver.StateActive,
		CreateTime: now,
		UpdateTime: now,
		Fields:     cfg.Fields,
	}
	m.instances.Set(key, res.Clone())

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetInstance returns an instance by identity, cloned.
func (m *Mock) GetInstance(_ context.Context, project, location, id string) (*dfdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.instances.Get(instanceName(project, location, id))
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	out := r.Clone()

	return &out, nil
}

// ListInstances returns every instance in a project+location, ordered by name.
func (m *Mock) ListInstances(_ context.Context, project, location string) ([]dfdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + instancesColl + "/"
	all := m.instances.SortedValues()
	out := make([]dfdriver.Resource, 0, len(all))

	for i := range all {
		key := instanceName(all[i].Project, all[i].Location, all[i].ID)
		if strings.HasPrefix(key, prefix) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// PatchInstance applies a masked update and returns the completed LRO. Only the
// masked top-level body fields are written; a field outside the mask is left
// untouched. An empty mask replaces every field present in the request body.
func (m *Mock) PatchInstance(_ context.Context, cfg *dfdriver.Config, mask []string) (
	*dfdriver.Resource, *dfdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceName(cfg.Project, cfg.Location, cfg.ID)

	r, ok := m.instances.Get(key)
	if !ok {
		return nil, nil, notFoundErr(cfg.Project, cfg.Location, cfg.ID)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
	r.UpdateTime = m.opts.Clock.Now().UTC()
	m.instances.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// DeleteInstance removes an instance and returns the completed LRO.
func (m *Mock) DeleteInstance(_ context.Context, project, location, id string) (*dfdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceName(project, location, id)
	if !m.instances.Has(key) {
		return nil, notFoundErr(project, location, id)
	}

	m.instances.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// RestartInstance runs an ACTIVE instance through RESTARTING back to ACTIVE. A
// restart of a non-ACTIVE instance is rejected with FAILED_PRECONDITION; of a
// missing instance, NOT_FOUND, matching the real API's state machine.
func (m *Mock) RestartInstance(_ context.Context, project, location, id string) (
	*dfdriver.Resource, *dfdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceName(project, location, id)

	r, ok := m.instances.Get(key)
	if !ok {
		return nil, nil, notFoundErr(project, location, id)
	}

	if err := restartAllowed(r.State); err != nil {
		return nil, nil, err
	}

	// The instance passes through RESTARTING and settles back to ACTIVE. The
	// emulator completes synchronously, so the stored, observable state is the
	// settled ACTIVE; only UpdateTime advances.
	r.State = dfdriver.StateActive
	r.UpdateTime = m.opts.Clock.Now().UTC()
	m.instances.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(project, location, "restart", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// restartAllowed reports whether an instance in the given state may be
// restarted. Only an ACTIVE instance may; a CREATING/DELETING/RESTARTING/FAILED
// instance is rejected with FAILED_PRECONDITION, as the real API does.
func restartAllowed(state string) error {
	if state == dfdriver.StateActive {
		return nil
	}

	return cerrors.Newf(cerrors.FailedPrecondition,
		"instance is in state %s and cannot be restarted (must be ACTIVE)", state)
}

// Owns reports whether this store holds the named instance.
//
//cloudemu:nointercept route probe
func (m *Mock) Owns(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.instances.Has(instanceName(project, location, id))
}

// OwnsAnyIn reports whether this store holds any instance in the scope.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsAnyIn(project, location string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + instancesColl + "/"
	for _, r := range m.instances.SortedValues() {
		if strings.HasPrefix(instanceName(r.Project, r.Location, r.ID), prefix) {
			return true
		}
	}

	return false
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*dfdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, dfdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Data Fusion does for a verb on a missing instance.
func notFoundErr(project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceName(project, location, id))
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *dfdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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
