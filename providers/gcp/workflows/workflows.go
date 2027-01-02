// Package workflows provides an in-memory mock of the Google Cloud Workflows
// control plane (workflows.googleapis.com/v1). It models workflow definitions
// and the long-running operations their mutating RPCs return. It is
// control-plane only: workflow execution (executions, callbacks, step logs) is
// out of scope.
//
// A workflow's revisionId is derived deterministically from its
// revision-defining fields (sourceContents, serviceAccount) and bumps only when
// one of them changes on a Patch, matching real GCP, where "modifying
// source_contents or service_account results in a new workflow revision". Every
// other computed field (state, createTime, updateTime) is minted once and stays
// stable across reads so a Terraform refresh never drifts.
package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

var _ wdriver.Workflows = (*Mock)(nil)

const (
	workflowsColl = "workflows"

	// stateActive is the output-only lifecycle state a healthy workflow reports.
	stateActive = "ACTIVE"

	// revisionSuffixLen is the number of hex characters in the "-XXX" suffix of a
	// revisionId (real GCP uses a short alphanumeric code, e.g. 000001-a1b).
	revisionSuffixLen = 3
)

// workflowRecord is one stored workflow plus its superseded revisions.
// History is oldest-first; Resource is always the current (latest) revision.
type workflowRecord struct {
	wdriver.Resource
	History []wdriver.Resource
}

// Mock is the in-memory Cloud Workflows control-plane implementation. The single
// resource collection is keyed by its full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	items *memstore.Store[workflowRecord]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Cloud Workflows mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		items:  memstore.New[workflowRecord](counted),
		opts:   opts,
		ops:    ops,
	}
}

// resourceName builds the full resource name for a workflow.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + workflowsColl + "/" + id
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name, as
// real Cloud Workflows does for a Get/Patch/Delete of a missing workflow.
func notFoundErr(project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "workflow %q not found", resourceName(project, location, id))
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(project, location, opType, target string, res *wdriver.Resource) (*wdriver.Operation, error) {
	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, wdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *wdriver.Operation {
	return &wdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created}
}

// CreateWorkflow provisions a new workflow with computed output fields derived
// deterministically, and returns the completed LRO.
func (m *Mock) CreateWorkflow(_ context.Context, cfg *wdriver.Config) (*wdriver.Resource, *wdriver.Operation, error) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(workflowsColl)
	}

	if cfg.Location == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)
	if m.items.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "workflow %q already exists", cfg.ID)
	}

	now := m.opts.Clock.Now().UTC()
	res := wdriver.Resource{
		Project:            cfg.Project,
		Location:           cfg.Location,
		ID:                 cfg.ID,
		Revision:           1,
		State:              stateActive,
		CreateTime:         now,
		UpdateTime:         now,
		RevisionCreateTime: now,
		Fields:             cfg.Fields,
	}
	res.RevisionID = mintRevisionID(res.Revision, revisionSignature(res.Fields))
	m.items.Set(key, workflowRecord{Resource: res.Clone()})

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetWorkflow returns a workflow by identity, cloned.
func (m *Mock) GetWorkflow(_ context.Context, project, location, id string) (*wdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.items.Get(resourceName(project, location, id))
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	out := r.Resource.Clone()

	return &out, nil
}

// GetWorkflowRevision returns one revision of a workflow, cloned and with the
// current workflow-wide fields, or NOT_FOUND when the workflow or revision is
// missing.
func (m *Mock) GetWorkflowRevision(
	_ context.Context, project, location, id, revisionID string,
) (*wdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := resourceName(project, location, id)

	rec, ok := m.items.Get(key)
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	if rec.Resource.RevisionID == revisionID {
		out := rec.Resource.Clone()

		return &out, nil
	}

	for i := range rec.History {
		if rec.History[i].RevisionID == revisionID {
			out := revisionView(&rec.Resource, &rec.History[i])

			return &out, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound,
		"workflow %q revision %q not found", key, revisionID)
}

// ListWorkflows returns every workflow in a project+location.
func (m *Mock) ListWorkflows(_ context.Context, project, location string) ([]wdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/locations/" + location + "/" + workflowsColl + "/"
	all := m.items.SortedValues()
	out := make([]wdriver.Resource, 0, len(all))

	for i := range all {
		key := resourceName(all[i].Project, all[i].Location, all[i].ID)
		if strings.HasPrefix(key, prefix) {
			out = append(out, all[i].Resource.Clone())
		}
	}

	return out, nil
}

// PatchWorkflow applies a masked update and returns the completed LRO. Only the
// masked top-level body fields are written; a field outside the mask is left
// untouched. The revisionId (and revisionCreateTime) bump only when a
// revision-defining field (sourceContents or serviceAccount) actually changes.
func (m *Mock) PatchWorkflow(_ context.Context, cfg *wdriver.Config, mask []string) (
	*wdriver.Resource, *wdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)

	rec, ok := m.items.Get(key)
	if !ok {
		return nil, nil, notFoundErr(cfg.Project, cfg.Location, cfg.ID)
	}

	r := rec.Resource.Clone()
	prev := rec.Resource.Clone() // snapshot of the revision being replaced
	oldSig := revisionSignature(r.Fields)
	applyMask(&r, cfg.Fields, mask)

	now := m.opts.Clock.Now().UTC()
	r.UpdateTime = now

	if revisionSignature(r.Fields) != oldSig {
		rec.History = append(rec.History, prev)
		r.Revision++
		r.RevisionID = mintRevisionID(r.Revision, revisionSignature(r.Fields))
		r.RevisionCreateTime = now
	}

	rec.Resource = r
	m.items.Set(key, rec)

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// DeleteWorkflow removes a workflow and returns the completed LRO.
func (m *Mock) DeleteWorkflow(_ context.Context, project, location, id string) (*wdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(project, location, id)
	if !m.items.Has(key) {
		return nil, notFoundErr(project, location, id)
	}

	m.items.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// ListWorkflowRevisions returns the workflow's revisions, current first and
// then superseded revisions newest-first, each cloned.
func (m *Mock) ListWorkflowRevisions(_ context.Context, project, location, id string) ([]wdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := resourceName(project, location, id)

	rec, ok := m.items.Get(key)
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	out := make([]wdriver.Resource, 0, len(rec.History)+1)
	out = append(out, rec.Resource.Clone())

	for i := len(rec.History) - 1; i >= 0; i-- {
		out = append(out, revisionView(&rec.Resource, &rec.History[i]))
	}

	return out, nil
}

// isRevisionField reports whether a workflow body field belongs to a single
// revision. The other body fields are workflow-wide and read from the current
// workflow even when an older revision is listed or fetched.
func isRevisionField(key string) bool {
	return key == "sourceContents" || key == "serviceAccount" || key == "userEnvVars"
}

// revisionView combines an old revision's revision-scoped fields with the
// current workflow's workflow-wide fields, as real Cloud Workflows does.
func revisionView(current, old *wdriver.Resource) wdriver.Resource {
	out := old.Clone()
	out.UpdateTime = current.UpdateTime
	out.Fields = make(map[string]json.RawMessage, len(current.Fields)+len(old.Fields))

	for k, v := range current.Fields {
		if isRevisionField(k) {
			continue
		}

		out.Fields[k] = append(json.RawMessage(nil), v...)
	}

	for k, v := range old.Fields {
		if !isRevisionField(k) {
			continue
		}

		out.Fields[k] = append(json.RawMessage(nil), v...)
	}

	return out
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*wdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, wdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *wdriver.Resource, desired map[string]json.RawMessage, mask []string) {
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

// revisionSignature returns the concatenation of the revision-defining fields
// (sourceContents, serviceAccount) so a Patch can detect whether the workflow
// revision must bump. Real GCP mints a new revision only when one of these two
// fields changes; every other field (labels, description, …) leaves the
// revision untouched.
func revisionSignature(fields map[string]json.RawMessage) string {
	return string(fields["sourceContents"]) + "\x00" + string(fields["serviceAccount"])
}

// mintRevisionID derives the deterministic "NNNNNN-XXX" revisionId a workflow
// reports: a zero-padded revision number and a short suffix hashed from the
// revision-defining signature. It is stable for a given revision+signature, so a
// Terraform refresh reads the same value, and changes cleanly when the source or
// service account changes.
func mintRevisionID(revision uint64, signature string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(signature))
	suffix := fmt.Sprintf("%016x", h.Sum64())[:revisionSuffixLen]

	return fmt.Sprintf("%06d-%s", revision, suffix)
}
