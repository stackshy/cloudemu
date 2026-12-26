// Package operations is the registry of long-running operation records, one
// instance per cloud provider that has them. It is cloud-neutral like
// providers/kubernetes: the provider that starts an operation names it, and
// the cloud's codec renders it.
package operations

import (
	"cmp"
	"context"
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
	records *memstore.Store[opdriver.Operation] // by name
	parents map[string][]string                 // parent -> its record names in creation order
	seq     uint64
}

// New returns an empty registry that stamps records with clock.
func New(clock config.Clock, l Limits) *Mock {
	return &Mock{
		clock:      clock,
		overParent: above(l.PerParent),
		overTotal:  above(l.Total),
		records:    memstore.New[opdriver.Operation](),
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

	m.seq++
	op.Seq = m.seq

	m.add(op)

	return op.Clone(), nil
}

// add stores op as the newest record, in place of one of the same name, and
// drops the oldest ones past the caps. The caller holds m.mu.
//
//nolint:gocritic // the store keeps values
func (m *Mock) add(op opdriver.Operation) {
	m.remove(op.Name)
	m.records.Set(op.Name, op)
	m.parents[op.Parent] = append(m.parents[op.Parent], op.Name)

	for m.overParent(len(m.parents[op.Parent])) {
		m.remove(m.parents[op.Parent][0])
	}

	for m.overTotal(m.records.Len()) {
		m.remove(m.oldest())
	}
}

// remove deletes the record named name and reports whether it existed. The
// caller holds m.mu.
func (m *Mock) remove(name string) bool {
	op, ok := m.records.Get(name)
	if !ok {
		return false
	}

	m.records.Delete(name)

	names := m.parents[op.Parent]
	i := slices.Index(names, name)

	if names = slices.Delete(names, i, i+1); len(names) == 0 {
		delete(m.parents, op.Parent)
	} else {
		m.parents[op.Parent] = names
	}

	return true
}

// oldest returns the name of the record created first. The caller holds m.mu
// and has checked that there is a record.
func (m *Mock) oldest() string {
	var first opdriver.Operation

	for _, names := range m.parents {
		if op, _ := m.records.Get(names[0]); first.Name == "" || op.Seq < first.Seq {
			first = op
		}
	}

	return first.Name
}

// GetOperation implements opdriver.Operations.
func (m *Mock) GetOperation(_ context.Context, name string) (*opdriver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	op, ok := m.records.Get(name)
	if !ok {
		return nil, notFound(name)
	}

	op = op.Clone()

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

	ops := m.under(inScope)
	for i := range ops {
		if matches(&ops[i], &f) {
			out = append(out, ops[i].Clone())
		}
	}

	return out, nil
}

// under returns the records whose parent keep accepts, in creation order.
// They are shared with the store: read-only. The caller holds m.mu.
func (m *Mock) under(keep func(parent string) bool) []opdriver.Operation {
	var out []opdriver.Operation

	for parent, names := range m.parents {
		if !keep(parent) {
			continue
		}

		for _, name := range names {
			op, _ := m.records.Get(name)
			out = append(out, op)
		}
	}

	slices.SortFunc(out, func(a, b opdriver.Operation) int { return cmp.Compare(a.Seq, b.Seq) })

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

	var out opdriver.Operation

	found, err := m.records.Mutate(name, func(op *opdriver.Operation) error {
		op.Canceled = true
		out = op.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, notFound(name)
	}

	return &out, nil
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
