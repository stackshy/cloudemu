// Package securesourcemanager provides an in-memory mock of the Google Secure
// Source Manager control plane (securesourcemanager.googleapis.com/v1). It
// models instances, repositories, branch rules and the long-running operations their
// mutating RPCs return. It is control-plane only: hooks and any
// real git hosting (the data plane) are out of scope. IAM policies are served
// by the wire layer's shared resource IAM store.
package securesourcemanager

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

var _ ssmdriver.SecureSourceManager = (*Mock)(nil)

const (
	instancesColl    = "instances"
	repositoriesColl = "repositories"

	instanceRefParts = 6 // projects/{p}/locations/{l}/instances/{id}
)

// Mock is the in-memory Secure Source Manager control-plane implementation. Each
// resource collection is keyed by its full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	instances    *memstore.Store[ssmdriver.Resource]
	repositories *memstore.Store[ssmdriver.Resource]
	branchRules  *memstore.Store[ssmdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Secure Source Manager mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		instances:    memstore.New[ssmdriver.Resource](counted),
		repositories: memstore.New[ssmdriver.Resource](counted),
		branchRules:  memstore.New[ssmdriver.Resource](counted),
		opts:         opts,
		ops:          ops,
	}
}

// resourceName builds the full resource name for a collection.
func resourceName(coll, project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + coll + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *ssmdriver.Resource) (*ssmdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, ssmdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *ssmdriver.Operation {
	return &ssmdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type}
}

// create provisions a new resource in the given collection with computed output
// fields derived deterministically, and returns the completed LRO.
func (m *Mock) create(store *memstore.Store[ssmdriver.Resource], coll string, cfg *ssmdriver.Config) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, coll+" id is required")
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

	if coll == repositoriesColl {
		if err := m.checkInstanceExists(cfg.Fields); err != nil {
			return nil, nil, err
		}
	}

	now := m.opts.Clock.Now().UTC()
	res := ssmdriver.Resource{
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
func (m *Mock) get(store *memstore.Store[ssmdriver.Resource], coll, project, location, id string) (
	*ssmdriver.Resource, error,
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
func (m *Mock) list(store *memstore.Store[ssmdriver.Resource], coll, project, location string) (
	[]ssmdriver.Resource, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + coll + "/"
	all := store.SortedValues()
	out := make([]ssmdriver.Resource, 0, len(all))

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
func (m *Mock) patch(store *memstore.Store[ssmdriver.Resource], coll string, cfg *ssmdriver.Config, mask []string) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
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
func (m *Mock) del(store *memstore.Store[ssmdriver.Resource], coll, project, location, id string) (
	*ssmdriver.Operation, error,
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

// CreateInstance provisions a new instance.
func (m *Mock) CreateInstance(_ context.Context, cfg *ssmdriver.Config) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	return m.create(m.instances, instancesColl, cfg)
}

// GetInstance returns an instance by identity.
func (m *Mock) GetInstance(_ context.Context, project, location, id string) (*ssmdriver.Resource, error) {
	return m.get(m.instances, instancesColl, project, location, id)
}

// ListInstances returns every instance in a project+location.
func (m *Mock) ListInstances(_ context.Context, project, location string) ([]ssmdriver.Resource, error) {
	return m.list(m.instances, instancesColl, project, location)
}

// DeleteInstance removes an instance. An instance that still hosts repositories
// fails with FAILED_PRECONDITION unless force is set, which also deletes them.
func (m *Mock) DeleteInstance(_ context.Context, project, location, id string, force bool) (*ssmdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(instancesColl, project, location, id)
	if !m.instances.Has(key) {
		return nil, notFoundErr(instancesColl, project, location, id)
	}

	hosted := m.hostedRepositories(project, location, id)
	if len(hosted) > 0 && !force {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"instance %q still hosts repositories; delete them first or set force", key)
	}

	for _, k := range hosted {
		m.repositories.Delete(k)
		m.deleteRulesUnder(k)
	}

	m.instances.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// CreateRepository provisions a new repository.
func (m *Mock) CreateRepository(_ context.Context, cfg *ssmdriver.Config) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	return m.create(m.repositories, repositoriesColl, cfg)
}

// GetRepository returns a repository by identity.
func (m *Mock) GetRepository(_ context.Context, project, location, id string) (*ssmdriver.Resource, error) {
	return m.get(m.repositories, repositoriesColl, project, location, id)
}

// ListRepositories returns every repository in a project+location.
func (m *Mock) ListRepositories(_ context.Context, project, location string) ([]ssmdriver.Resource, error) {
	return m.list(m.repositories, repositoriesColl, project, location)
}

// PatchRepository applies a masked update to a repository.
func (m *Mock) PatchRepository(_ context.Context, cfg *ssmdriver.Config, mask []string) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	return m.patch(m.repositories, repositoriesColl, cfg, mask)
}

// DeleteRepository removes a repository and its branch rules.
func (m *Mock) DeleteRepository(_ context.Context, project, location, id string) (*ssmdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(repositoriesColl, project, location, id)
	if !m.repositories.Has(key) {
		return nil, notFoundErr(repositoriesColl, project, location, id)
	}

	m.repositories.Delete(key)
	m.deleteRulesUnder(key)

	return m.newOp(project, location, "delete", key, nil)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*ssmdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, ssmdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Secure Source Manager does for a Get/Patch/Delete of a missing resource.
func notFoundErr(coll, project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", coll, resourceName(coll, project, location, id))
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *ssmdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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

// instanceRef is a parsed `instance` reference of a repository.
type instanceRef struct {
	project  string
	location string
	id       string
}

// parseInstanceRef parses "projects/{p}/locations/{l}/instances/{id}" out of a
// repository's `instance` field. ok is false for any other shape.
func parseInstanceRef(fields map[string]json.RawMessage) (instanceRef, bool) {
	var ref string
	if json.Unmarshal(fields["instance"], &ref) != nil {
		return instanceRef{}, false
	}

	parts := strings.Split(strings.Trim(ref, "/"), "/")
	if len(parts) != instanceRefParts || parts[0] != "projects" || parts[2] != "locations" || parts[4] != instancesColl {
		return instanceRef{}, false
	}

	return instanceRef{project: parts[1], location: parts[3], id: parts[5]}, true
}

// hosts reports whether the reference names the instance at project/location/id.
// Real clients may address the project by number while the store is keyed by
// project id, so a numeric project in the reference matches any project.
func (r instanceRef) hosts(project, location, id string) bool {
	if location != r.location || id != r.id {
		return false
	}

	return project == r.project || isDigits(r.project)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}

	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}

	return true
}

// checkInstanceExists fails with NOT_FOUND when a repository references an
// instance that does not exist, as the real API does. The caller holds the lock.
func (m *Mock) checkInstanceExists(fields map[string]json.RawMessage) error {
	ref, ok := parseInstanceRef(fields)
	if !ok {
		return cerrors.New(cerrors.InvalidArgument,
			"instance must be projects/{project}/locations/{location}/instances/{instance}")
	}

	all := m.instances.SortedValues()
	for i := range all {
		if ref.hosts(all[i].Project, all[i].Location, all[i].ID) {
			return nil
		}
	}

	return cerrors.Newf(cerrors.NotFound, "instance %q not found",
		resourceName(instancesColl, ref.project, ref.location, ref.id))
}

// hostedRepositories returns the store keys of the repositories hosted in the
// instance. The caller holds the lock.
func (m *Mock) hostedRepositories(project, location, id string) []string {
	var keys []string

	all := m.repositories.SortedValues()
	for i := range all {
		ref, ok := parseInstanceRef(all[i].Fields)
		if ok && ref.hosts(project, location, id) {
			keys = append(keys, resourceName(repositoriesColl, all[i].Project, all[i].Location, all[i].ID))
		}
	}

	return keys
}
