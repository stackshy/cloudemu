// Package operations is the registry of long-running operation records, one
// instance per cloud provider that has them. It is cloud-neutral like
// providers/kubernetes: the provider that starts an operation names it, and
// the cloud's codec renders it.
package operations

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var (
	_ opdriver.Operations = (*Mock)(nil)
	_ opdriver.Recorder   = (*Mock)(nil)
)

// progressDone is the progress of a record whose Start gives none.
const progressDone = 100

// uuidPattern is the form of a request id. The zero UUID is not a valid one.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

const zeroUUID = "00000000-0000-0000-0000-000000000000"

// Limits caps how many records the registry keeps. Past a cap the oldest
// record is dropped. 0 is no cap.
type Limits struct {
	// PerParent is the cap for each exact Parent.
	PerParent int
	// Total is the cap for all records together.
	Total int
}

// Mock is the in-memory registry.
type Mock struct {
	clock config.Clock
	// The caps of the factory that built the registry; a snapshot has none.
	overParent func(records int) bool
	overTotal  func(records int) bool

	mu      sync.RWMutex
	records *memstore.Store[*entry] // by name
	parents map[string][]string     // parent -> its record names in creation order
	seq     uint64
}

// entry is one operation of the registry. Nothing changes it: a cancel puts
// another one in its place.
type entry struct {
	op opdriver.Operation
	// saved is the JSON of op. A registry is saved far more often than a record
	// is made, so each record is encoded once and not once per snapshot.
	saved json.RawMessage
}

func newEntry(op *opdriver.Operation) (*entry, error) {
	saved, err := json.Marshal(op)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: %v", op.Name, err)
	}

	return &entry{op: *op, saved: saved}, nil
}

// New returns an empty registry that stamps records with clock.
func New(clock config.Clock, l Limits) *Mock {
	return &Mock{
		clock:      clock,
		overParent: above(l.PerParent),
		overTotal:  above(l.Total),
		records:    memstore.New[*entry](),
		parents:    map[string][]string{},
	}
}

// above returns the check whether a count is past limit; 0 has no limit.
func above(limit int) func(int) bool {
	return func(n int) bool { return limit > 0 && n > limit }
}

// Record implements opdriver.Recorder.
//
//cloudemu:nointercept the write side: a step of the call that started the operation, not an operation of its own
//nolint:gocritic // the contract passes the description by value
func (m *Mock) Record(s opdriver.Start) (opdriver.Operation, error) {
	if s.Name == "" {
		return opdriver.Operation{}, cerrors.New(cerrors.InvalidArgument, "operation name is required")
	}

	if !slices.Contains(opdriver.Kinds(), s.Kind) {
		return opdriver.Operation{}, cerrors.Newf(cerrors.InvalidArgument, "operation %s: unknown kind %q", s.Name, s.Kind)
	}

	now := m.clock.Now().UTC()
	op := opdriver.Operation{
		Name:       s.Name,
		Kind:       s.Kind,
		Service:    s.Service,
		Parent:     s.Parent,
		Type:       s.Type,
		Target:     s.Target,
		TargetID:   s.TargetID,
		RequestID:  s.RequestID,
		ResultPath: s.ResultPath,
		Done:       true,
		Err:        s.Err,
		Progress:   cmp.Or(s.Progress, progressDone),
		Resources:  s.Resources,
		Result:     s.Result,
		Detail:     s.Detail,
		Created:    now,
		Started:    now,
		Ended:      now,
	}.Clone() // the caller keeps its slices

	m.mu.Lock()
	defer m.mu.Unlock()

	op.Seq = m.seq + 1

	r, err := newEntry(&op)
	if err != nil {
		return opdriver.Operation{}, err
	}

	m.seq = op.Seq
	m.add(r)

	return op.Clone(), nil
}

// add stores r as the newest record, in place of one of the same name, and
// drops the oldest ones past the caps. The caller holds m.mu.
func (m *Mock) add(r *entry) {
	name, parent := r.op.Name, r.op.Parent

	m.remove(name)
	m.records.Set(name, r)
	m.parents[parent] = append(m.parents[parent], name)

	for m.overParent(len(m.parents[parent])) {
		m.remove(m.parents[parent][0])
	}

	for m.overTotal(m.records.Len()) {
		m.remove(m.oldest())
	}
}

// remove deletes the record named name and reports whether it existed. The
// caller holds m.mu.
func (m *Mock) remove(name string) bool {
	r, ok := m.records.Get(name)
	if !ok {
		return false
	}

	m.records.Delete(name)

	names := m.parents[r.op.Parent]
	i := slices.Index(names, name)

	if names = slices.Delete(names, i, i+1); len(names) == 0 {
		delete(m.parents, r.op.Parent)
	} else {
		m.parents[r.op.Parent] = names
	}

	return true
}

// oldest returns the name of the record created first. The caller holds m.mu
// and has checked that there is a record.
func (m *Mock) oldest() string {
	var first *entry

	for _, names := range m.parents {
		if r, _ := m.records.Get(names[0]); first == nil || r.op.Seq < first.op.Seq {
			first = r
		}
	}

	return first.op.Name
}

// GetOperation implements opdriver.Operations.
func (m *Mock) GetOperation(_ context.Context, name string) (*opdriver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.records.Get(name)
	if !ok {
		return nil, notFound(name)
	}

	op := r.op.Clone()

	return &op, nil
}

// ListOperations implements opdriver.Operations.
func (m *Mock) ListOperations(_ context.Context, parent string, f opdriver.Filter) ([]opdriver.Operation, error) {
	inScope := func(p string) bool {
		return p == parent || (f.ParentPrefix && strings.HasPrefix(p, parent+"/"))
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []opdriver.Operation{}

	for _, r := range m.under(inScope) {
		if matches(&r.op, &f) {
			out = append(out, r.op.Clone())
		}
	}

	return out, nil
}

// FirstOperation implements opdriver.Operations.
func (m *Mock) FirstOperation(_ context.Context, requestID, opType, target string) (*opdriver.Operation, error) {
	if !uuidPattern.MatchString(requestID) || requestID == zeroUUID {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'requestId': '%s'. Must be a valid UUID that is not zero.", requestID)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, r := range m.under(func(string) bool { return true }) {
		if r.op.RequestID == requestID && r.op.Type == opType && inTarget(r.op.Target, target) {
			op := r.op.Clone()

			return &op, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "no operation of request %q", requestID)
}

// inTarget reports whether got is target, or a resource of the collection
// target when that ends in "/".
func inTarget(got, target string) bool {
	return got == target || (strings.HasSuffix(target, "/") && strings.HasPrefix(got, target))
}

// under returns the records whose parent keep accepts, in creation order.
// The caller holds m.mu.
func (m *Mock) under(keep func(parent string) bool) []*entry {
	var out []*entry

	for parent, names := range m.parents {
		if !keep(parent) {
			continue
		}

		for _, name := range names {
			r, _ := m.records.Get(name)
			out = append(out, r)
		}
	}

	slices.SortFunc(out, func(a, b *entry) int { return cmp.Compare(a.op.Seq, b.op.Seq) })

	return out
}

// matches reports whether op passes the field filters of f.
func matches(op *opdriver.Operation, f *opdriver.Filter) bool {
	for _, c := range [][2]string{{f.Service, op.Service}, {f.Type, op.Type}, {f.Target, op.Target}, {f.Kind, op.Kind}} {
		if want, got := c[0], c[1]; want != "" && want != got {
			return false
		}
	}

	return true
}

// CancelOperation implements opdriver.Operations. The work is already done, so
// it only changes what a later poll reports.
func (m *Mock) CancelOperation(_ context.Context, name string) (*opdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.records.Get(name)
	if !ok {
		return nil, notFound(name)
	}

	op := r.op.Clone()
	op.Canceled = true

	canceled, err := newEntry(&op)
	if err != nil {
		return nil, err
	}

	m.records.Set(name, canceled)

	op = op.Clone()

	return &op, nil
}

// DeleteOperation implements opdriver.Operations.
func (m *Mock) DeleteOperation(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.remove(name) {
		return notFound(name)
	}

	return nil
}

func notFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "operation %s not found", name)
}
