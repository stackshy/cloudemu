// Package gkebackup provides an in-memory mock of the Google Backup for GKE
// control plane (gkebackup.googleapis.com/v1). It models backup plans and
// restore plans and the long-running operations their mutating RPCs return. It
// is control-plane only: the Backups/Restores nested under a plan (a
// data-plane-ish sub-resource) and IAM policy verbs are out of scope.
package gkebackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gkbdriver "github.com/stackshy/cloudemu/v2/services/gkebackup/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ gkbdriver.GKEBackup = (*Mock)(nil)

const (
	backupPlansColl  = "backupPlans"
	restorePlansColl = "restorePlans"

	// stateReady is the state a plan is minted with; the mock has no cluster or
	// backup data plane, so a plan is operational the moment it is created.
	stateReady = "READY"
	// stateDeactivated is the state a backupPlan reports while its deactivated
	// flag is set, matching the real API.
	stateDeactivated = "DEACTIVATED"
)

// Mock is the in-memory Backup for GKE control-plane implementation. Each
// resource collection is keyed by its full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	backupPlans  *memstore.Store[gkbdriver.Resource]
	restorePlans *memstore.Store[gkbdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Backup for GKE mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		backupPlans:  memstore.New[gkbdriver.Resource](counted),
		restorePlans: memstore.New[gkbdriver.Resource](counted),
		opts:         opts,
		ops:          ops,
	}
}

// resourceName builds the full resource name for a collection.
func resourceName(coll, project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + coll + "/" + id
}

// backupPlanState reports the output-only state of a backupPlan: DEACTIVATED
// while its deactivated flag is set, READY otherwise.
func backupPlanState(fields map[string]json.RawMessage) string {
	var deactivated bool
	if raw, ok := fields["deactivated"]; ok {
		_ = json.Unmarshal(raw, &deactivated)
	}

	if deactivated {
		return stateDeactivated
	}

	return stateReady
}

// restorePlanState reports the output-only state of a restorePlan. A restorePlan
// has no deactivated flag, so it is always READY in the mock.
func restorePlanState(map[string]json.RawMessage) string { return stateReady }

// deterministicUID derives the stable output-only uid from a resource's full
// name, so it is identical on the create response and every later read (a
// Terraform refresh reads it back and would drift on a random value).
func deterministicUID(name string) string {
	sum := sha256.Sum256([]byte(name))
	h := hex.EncodeToString(sum[:])

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// computeEtag derives the etag from the resource's uid, state, and body content,
// so it is byte-stable across reads and changes whenever a mutation changes the
// content or state (real Backup for GKE recomputes etag on every write).
func computeEtag(uid, state string, fields map[string]json.RawMessage) string {
	h := sha256.New()
	h.Write([]byte(uid))
	h.Write([]byte{0})
	h.Write([]byte(state))

	for _, k := range sortedKeys(fields) {
		h.Write([]byte{0})
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(fields[k])
	}

	return hex.EncodeToString(h.Sum(nil))[:24]
}

// sortedKeys returns the keys of a raw body map in sorted order, so etag content
// hashing is deterministic regardless of map iteration order.
func sortedKeys(fields map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *gkbdriver.Resource) (*gkbdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, gkbdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *gkbdriver.Operation {
	return &gkbdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created}
}

// create provisions a new resource in the given collection with computed output
// fields (uid, etag, state, timestamps) derived deterministically, and returns
// the completed LRO.
func (m *Mock) create(
	store *memstore.Store[gkbdriver.Resource], coll string,
	cfg *gkbdriver.Config, stateFn func(map[string]json.RawMessage) string,
) (*gkbdriver.Resource, *gkbdriver.Operation, error) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(coll)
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
	fields := maps.Clone(cfg.Fields)
	state := stateFn(fields)
	uid := deterministicUID(key)
	res := gkbdriver.Resource{
		Project:    cfg.Project,
		Location:   cfg.Location,
		ID:         cfg.ID,
		UID:        uid,
		State:      state,
		Etag:       computeEtag(uid, state, fields),
		CreateTime: now,
		UpdateTime: now,
		Fields:     fields,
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
func (m *Mock) get(store *memstore.Store[gkbdriver.Resource], coll, project, location, id string) (
	*gkbdriver.Resource, error,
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
func (m *Mock) list(store *memstore.Store[gkbdriver.Resource], coll, project, location string) (
	[]gkbdriver.Resource, error,
) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + coll + "/"
	all := store.SortedValues()
	out := make([]gkbdriver.Resource, 0, len(all))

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
// An empty mask replaces every field present in the request body. State is
// re-derived from the resulting fields and etag is recomputed.
func (m *Mock) patch(
	store *memstore.Store[gkbdriver.Resource], coll string,
	cfg *gkbdriver.Config, mask []string, stateFn func(map[string]json.RawMessage) string,
) (*gkbdriver.Resource, *gkbdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(coll, cfg.Project, cfg.Location, cfg.ID)

	r, ok := store.Get(key)
	if !ok {
		return nil, nil, notFoundErr(coll, cfg.Project, cfg.Location, cfg.ID)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
	r.State = stateFn(r.Fields)
	r.Etag = computeEtag(r.UID, r.State, r.Fields)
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
func (m *Mock) del(store *memstore.Store[gkbdriver.Resource], coll, project, location, id string) (
	*gkbdriver.Operation, error,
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

// CreateBackupPlan provisions a new backup plan.
func (m *Mock) CreateBackupPlan(_ context.Context, cfg *gkbdriver.Config) (
	*gkbdriver.Resource, *gkbdriver.Operation, error,
) {
	return m.create(m.backupPlans, backupPlansColl, cfg, backupPlanState)
}

// GetBackupPlan returns a backup plan by identity.
func (m *Mock) GetBackupPlan(_ context.Context, project, location, id string) (*gkbdriver.Resource, error) {
	return m.get(m.backupPlans, backupPlansColl, project, location, id)
}

// ListBackupPlans returns every backup plan in a project+location.
func (m *Mock) ListBackupPlans(_ context.Context, project, location string) ([]gkbdriver.Resource, error) {
	return m.list(m.backupPlans, backupPlansColl, project, location)
}

// PatchBackupPlan applies a masked update to a backup plan.
func (m *Mock) PatchBackupPlan(_ context.Context, cfg *gkbdriver.Config, mask []string) (
	*gkbdriver.Resource, *gkbdriver.Operation, error,
) {
	return m.patch(m.backupPlans, backupPlansColl, cfg, mask, backupPlanState)
}

// DeleteBackupPlan removes a backup plan.
func (m *Mock) DeleteBackupPlan(_ context.Context, project, location, id string) (*gkbdriver.Operation, error) {
	return m.del(m.backupPlans, backupPlansColl, project, location, id)
}

// CreateRestorePlan provisions a new restore plan.
func (m *Mock) CreateRestorePlan(_ context.Context, cfg *gkbdriver.Config) (
	*gkbdriver.Resource, *gkbdriver.Operation, error,
) {
	return m.create(m.restorePlans, restorePlansColl, cfg, restorePlanState)
}

// GetRestorePlan returns a restore plan by identity.
func (m *Mock) GetRestorePlan(_ context.Context, project, location, id string) (*gkbdriver.Resource, error) {
	return m.get(m.restorePlans, restorePlansColl, project, location, id)
}

// ListRestorePlans returns every restore plan in a project+location.
func (m *Mock) ListRestorePlans(_ context.Context, project, location string) ([]gkbdriver.Resource, error) {
	return m.list(m.restorePlans, restorePlansColl, project, location)
}

// PatchRestorePlan applies a masked update to a restore plan.
func (m *Mock) PatchRestorePlan(_ context.Context, cfg *gkbdriver.Config, mask []string) (
	*gkbdriver.Resource, *gkbdriver.Operation, error,
) {
	return m.patch(m.restorePlans, restorePlansColl, cfg, mask, restorePlanState)
}

// DeleteRestorePlan removes a restore plan.
func (m *Mock) DeleteRestorePlan(_ context.Context, project, location, id string) (*gkbdriver.Operation, error) {
	return m.del(m.restorePlans, restorePlansColl, project, location, id)
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*gkbdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, gkbdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Backup for GKE does for a Get/Patch/Delete of a missing resource.
func notFoundErr(coll, project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", coll, resourceName(coll, project, location, id))
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *gkbdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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
