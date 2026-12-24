// Package datastream provides an in-memory mock of the Google Datastream
// control plane (datastream.googleapis.com/v1). It models connection profiles
// and streams and the long-running operations their mutating RPCs return. It is
// control-plane only: privateConnections, routes, IAM verbs, object discovery,
// and any real CDC replication (the data plane) are out of scope.
package datastream

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ dsdriver.Datastream = (*Mock)(nil)

const (
	profilesColl = "connectionProfiles"
	streamsColl  = "streams"
)

// idPattern is the GCP resource-id rule: a lowercase letter, then up to 61
// lowercase letters, digits or hyphens, ending in a letter or digit.
var idPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// Mock is the in-memory Datastream control-plane implementation. Both resource
// collections are keyed by their full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	profiles *memstore.Store[dsdriver.Resource]
	streams  *memstore.Store[dsdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Datastream mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		profiles: memstore.New[dsdriver.Resource](counted),
		streams:  memstore.New[dsdriver.Resource](counted),
		opts:     opts,
		ops:      ops,
	}
}

// resourceName builds the full resource name for a collection.
func resourceName(coll, project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + coll + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(
	project, location, opType, target string, res *dsdriver.Resource,
) (*dsdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, dsdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *dsdriver.Operation {
	return &dsdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type}
}

// create provisions a new resource in the given collection with computed output
// fields derived deterministically, and returns the completed LRO.
func (m *Mock) create(store *memstore.Store[dsdriver.Resource], coll string, cfg *dsdriver.Config) (
	*dsdriver.Resource, *dsdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(coll)
	}

	if !idPattern.MatchString(cfg.ID) {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "invalid %s id %q", coll, cfg.ID)
	}

	if cfg.Location == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(coll, cfg.Project, cfg.Location, cfg.ID)
	if store.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "%s %q already exists", coll, cfg.ID)
	}

	now := m.opts.Clock.Now().UTC()
	res := dsdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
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
func (m *Mock) get(store *memstore.Store[dsdriver.Resource], coll, project, location, id string) (
	*dsdriver.Resource, error,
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
func (m *Mock) list(store *memstore.Store[dsdriver.Resource], coll, project, location string) (
	[]dsdriver.Resource, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + coll + "/"
	all := store.SortedValues()
	out := make([]dsdriver.Resource, 0, len(all))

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
// An empty mask replaces every field present in the request body.
func (m *Mock) patch(store *memstore.Store[dsdriver.Resource], coll string, cfg *dsdriver.Config, mask []string) (
	*dsdriver.Resource, *dsdriver.Operation, error,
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
func (m *Mock) del(store *memstore.Store[dsdriver.Resource], coll, project, location, id string) (
	*dsdriver.Operation, error,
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

// CreateConnectionProfile provisions a new connection profile.
func (m *Mock) CreateConnectionProfile(_ context.Context, cfg *dsdriver.Config) (
	*dsdriver.Resource, *dsdriver.Operation, error,
) {
	return m.create(m.profiles, profilesColl, cfg)
}

// GetConnectionProfile returns a connection profile by identity.
func (m *Mock) GetConnectionProfile(_ context.Context, project, location, id string) (*dsdriver.Resource, error) {
	return m.get(m.profiles, profilesColl, project, location, id)
}

// ListConnectionProfiles returns every connection profile in a project+location.
func (m *Mock) ListConnectionProfiles(_ context.Context, project, location string) ([]dsdriver.Resource, error) {
	return m.list(m.profiles, profilesColl, project, location)
}

// PatchConnectionProfile applies a masked update to a connection profile.
func (m *Mock) PatchConnectionProfile(_ context.Context, cfg *dsdriver.Config, mask []string) (
	*dsdriver.Resource, *dsdriver.Operation, error,
) {
	return m.patch(m.profiles, profilesColl, cfg, mask)
}

// DeleteConnectionProfile removes a connection profile.
func (m *Mock) DeleteConnectionProfile(_ context.Context, project, location, id string) (*dsdriver.Operation, error) {
	return m.del(m.profiles, profilesColl, project, location, id)
}

// CreateStream provisions a new stream.
func (m *Mock) CreateStream(_ context.Context, cfg *dsdriver.Config) (*dsdriver.Resource, *dsdriver.Operation, error) {
	return m.create(m.streams, streamsColl, cfg)
}

// GetStream returns a stream by identity.
func (m *Mock) GetStream(_ context.Context, project, location, id string) (*dsdriver.Resource, error) {
	return m.get(m.streams, streamsColl, project, location, id)
}

// ListStreams returns every stream in a project+location.
func (m *Mock) ListStreams(_ context.Context, project, location string) ([]dsdriver.Resource, error) {
	return m.list(m.streams, streamsColl, project, location)
}

// PatchStream applies a masked update to a stream.
func (m *Mock) PatchStream(_ context.Context, cfg *dsdriver.Config, mask []string) (
	*dsdriver.Resource, *dsdriver.Operation, error,
) {
	return m.patch(m.streams, streamsColl, cfg, mask)
}

// DeleteStream removes a stream.
func (m *Mock) DeleteStream(_ context.Context, project, location, id string) (*dsdriver.Operation, error) {
	return m.del(m.streams, streamsColl, project, location, id)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*dsdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, dsdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Datastream does for a Get/Patch/Delete of a missing resource.
func notFoundErr(coll, project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", coll, resourceName(coll, project, location, id))
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *dsdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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
