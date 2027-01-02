// Package networkconnectivity provides an in-memory mock of the Google Network
// Connectivity Center control plane (networkconnectivity.googleapis.com/v1). It
// models hubs (global) and spokes (regional) and the long-running operations
// their mutating RPCs return. It is control-plane only: groups, route tables,
// routes, policy-based routes, IAM verbs, and any real data-plane connectivity
// are out of scope.
package networkconnectivity

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	nccdriver "github.com/stackshy/cloudemu/v2/services/networkconnectivity/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ nccdriver.NetworkConnectivity = (*Mock)(nil)

const (
	hubsColl   = "hubs"
	spokesColl = "spokes"

	// mockProjectNumber is the projectNumber every implicit project reports.
	mockProjectNumber = "123456789012"

	// activeState is the lifecycle state a hub and a linked spoke are minted
	// with. Real Network Connectivity Center auto-activates a hub and a VPC spoke,
	// so a stable ACTIVE lets a Terraform refresh reconcile clean.
	activeState = "ACTIVE"
)

// Mock is the in-memory Network Connectivity Center control-plane
// implementation. Both resource collections are keyed by their full GCP resource
// name.
type Mock struct {
	mu sync.RWMutex

	hubs   *memstore.Store[nccdriver.Resource]
	spokes *memstore.Store[nccdriver.Resource]

	// projectByNumber maps a project number to its project ID. It is nil until
	// SetProjectNumberResolver wires it to the Resource Manager mock.
	projectByNumber func(number string) (string, bool)

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// SetProjectNumberResolver lets a spoke's hub reference name its project by the
// project's real number (as Resource Manager reports it), not only by ID.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.projectByNumber = fn
}

// New creates a new Network Connectivity Center mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		hubs:   memstore.New[nccdriver.Resource](counted),
		spokes: memstore.New[nccdriver.Resource](counted),
		opts:   opts,
		ops:    ops,
	}
}

// resourceName builds the full resource name for a collection.
func resourceName(coll, project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + coll + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *nccdriver.Resource) (*nccdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, nccdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *nccdriver.Operation {
	return &nccdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created}
}

// create provisions a new resource in the given collection with computed output
// fields (uniqueId, state, createTime, updateTime) minted deterministically, and
// returns the completed LRO. validate, if set, checks the body. If check is non-nil it runs under the same write
// lock as the insert, so a precondition it tests (for example that a referenced
// hub exists) cannot change between the check and the store.
func (m *Mock) create(store *memstore.Store[nccdriver.Resource], coll string, cfg *nccdriver.Config,
	validate func(map[string]json.RawMessage) error, check func() error,
) (*nccdriver.Resource, *nccdriver.Operation, error) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(coll)
	}

	if cfg.Location == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	if validate != nil {
		if err := validate(cfg.Fields); err != nil {
			return nil, nil, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if check != nil {
		if err := check(); err != nil {
			return nil, nil, err
		}
	}

	key := resourceName(coll, cfg.Project, cfg.Location, cfg.ID)
	if store.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "%s %q already exists", coll, cfg.ID)
	}

	now := m.opts.Clock.Now().UTC()
	res := nccdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
		UniqueID:   idgen.UUID(),
		State:      activeState,
		CreateTime: now,
		UpdateTime: now,
		Fields:     cfg.Fields,
	}
	store.Set(key, res.Clone())

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// get returns a resource by its identity, cloned.
func (m *Mock) get(store *memstore.Store[nccdriver.Resource], coll, project, location, id string) (
	*nccdriver.Resource, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := store.Get(resourceName(coll, project, location, id))
	if !ok {
		return nil, notFoundErr(coll, project, location, id)
	}

	out := r.Clone()

	return &out, nil
}

// list returns every resource in a project+location, ordered by resource name.
func (m *Mock) list(store *memstore.Store[nccdriver.Resource], coll, project, location string) (
	[]nccdriver.Resource, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + coll + "/"
	all := store.SortedValues()
	out := make([]nccdriver.Resource, 0, len(all))

	for i := range all {
		key := resourceName(coll, all[i].Project, all[i].Location, all[i].ID)
		if strings.HasPrefix(key, prefix) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// patch applies a masked update and returns the completed LRO. Only the masked
// top-level body fields are written; a field outside the mask is left untouched.
// An empty mask replaces every field present in the request body. The computed
// output fields (uniqueId, state, createTime) are never mutated; updateTime is
// bumped.
func (m *Mock) patch(store *memstore.Store[nccdriver.Resource], coll string, cfg *nccdriver.Config, mask []string) (
	*nccdriver.Resource, *nccdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(coll, cfg.Project, cfg.Location, cfg.ID)

	r, ok := store.Get(key)
	if !ok {
		return nil, nil, notFoundErr(coll, cfg.Project, cfg.Location, cfg.ID)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
	r.UpdateTime = m.opts.Clock.Now().UTC()
	store.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// del removes a resource and returns the completed LRO.
func (m *Mock) del(store *memstore.Store[nccdriver.Resource], coll, project, location, id string) (
	*nccdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(coll, project, location, id)
	if !store.Has(key) {
		return nil, notFoundErr(coll, project, location, id)
	}

	store.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// CreateHub provisions a new hub.
func (m *Mock) CreateHub(_ context.Context, cfg *nccdriver.Config) (*nccdriver.Resource, *nccdriver.Operation, error) {
	return m.create(m.hubs, hubsColl, cfg, nil, nil)
}

// GetHub returns a hub by identity.
func (m *Mock) GetHub(_ context.Context, project, location, id string) (*nccdriver.Resource, error) {
	return m.get(m.hubs, hubsColl, project, location, id)
}

// ListHubs returns every hub in a project+location.
func (m *Mock) ListHubs(_ context.Context, project, location string) ([]nccdriver.Resource, error) {
	return m.list(m.hubs, hubsColl, project, location)
}

// PatchHub applies a masked update to a hub.
func (m *Mock) PatchHub(_ context.Context, cfg *nccdriver.Config, mask []string) (
	*nccdriver.Resource, *nccdriver.Operation, error,
) {
	return m.patch(m.hubs, hubsColl, cfg, mask)
}

// DeleteHub removes a hub.
func (m *Mock) DeleteHub(_ context.Context, project, location, id string) (*nccdriver.Operation, error) {
	return m.del(m.hubs, hubsColl, project, location, id)
}

// CreateSpoke provisions a new spoke.
func (m *Mock) CreateSpoke(_ context.Context, cfg *nccdriver.Config) (*nccdriver.Resource, *nccdriver.Operation, error) {
	return m.create(m.spokes, spokesColl, cfg, validateSpokeLink, func() error { return m.checkSpokeHub(cfg) })
}

// checkSpokeHub rejects a spoke whose "hub" field names a hub that does not
// exist. The field may be a full resource name (projects/{p}/locations/{l}/hubs/{h})
// or a bare hub id in the spoke's project. A spoke without a hub field is not
// checked here. The caller holds the write lock.
func (m *Mock) checkSpokeHub(cfg *nccdriver.Config) error {
	raw, ok := cfg.Fields["hub"]
	if !ok {
		return nil
	}

	var hub string
	if err := json.Unmarshal(raw, &hub); err != nil || hub == "" {
		return nil
	}

	project, location, id := m.hubRef(hub, cfg.Project)
	if !m.hubs.Has(resourceName(hubsColl, project, location, id)) {
		return notFoundErr(hubsColl, project, location, id)
	}

	return nil
}

// hubRef resolves a spoke's hub field to the project, location and hub id it
// names. A bare id lives in the spoke's project at global. A full name may use
// the project ID or the project number; every implicit project reports the same
// number (mockProjectNumber), so that number resolves to the spoke's project, and
// any other number resolves through the Resource Manager mock. A malformed full
// name resolves to an id no hub can have, so it reports NOT_FOUND. The caller
// holds the write lock.
func (m *Mock) hubRef(hub, specProject string) (project, location, id string) {
	if !strings.HasPrefix(hub, "projects/") {
		return specProject, "global", hub
	}

	parts := strings.Split(hub, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "locations" || parts[4] != hubsColl {
		return specProject, "global", hub
	}

	project = parts[1]
	switch {
	case project == mockProjectNumber:
		project = specProject
	case m.projectByNumber != nil:
		if idOf, ok := m.projectByNumber(project); ok {
			project = idOf
		}
	}

	return project, parts[3], parts[5]
}

// GetSpoke returns a spoke by identity.
func (m *Mock) GetSpoke(_ context.Context, project, location, id string) (*nccdriver.Resource, error) {
	return m.get(m.spokes, spokesColl, project, location, id)
}

// ListSpokes returns every spoke in a project+location.
func (m *Mock) ListSpokes(_ context.Context, project, location string) ([]nccdriver.Resource, error) {
	return m.list(m.spokes, spokesColl, project, location)
}

// PatchSpoke applies a masked update to a spoke.
func (m *Mock) PatchSpoke(_ context.Context, cfg *nccdriver.Config, mask []string) (
	*nccdriver.Resource, *nccdriver.Operation, error,
) {
	return m.patch(m.spokes, spokesColl, cfg, mask)
}

// DeleteSpoke removes a spoke.
func (m *Mock) DeleteSpoke(_ context.Context, project, location, id string) (*nccdriver.Operation, error) {
	return m.del(m.spokes, spokesColl, project, location, id)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*nccdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, nccdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Network Connectivity Center does for a Get/Patch/Delete of a missing
// resource.
func notFoundErr(coll, project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", coll, resourceName(coll, project, location, id))
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *nccdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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
