package spanner

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

const (
	// maxOperations bounds the operation history of the whole emulator, across
	// all projects. Real Spanner keeps finished operations for about a week;
	// this keeps a long-running emulator from growing without limit.
	maxOperations = 10000
	// evictBatch is how many of the oldest operations one overflow drops.
	evictBatch = 1000
)

// record names, timestamps and stores a finished operation on op.TargetName. An
// empty id gets a generated one. The caller holds the write lock.
func (m *Mock) record(op *spdriver.Operation, id string) *spdriver.Operation {
	op.Seq = m.opSeq.Add(1)
	if id == "" {
		id = fmt.Sprintf("spanner-%s-%d", op.Type, op.Seq)
	}

	op.Name = op.TargetName + "/operations/" + id
	op.Done = true
	op.StartTime = m.opts.Clock.Now().UTC()
	op.EndTime = op.StartTime
	m.operations.Set(op.Name, *op)

	if m.operations.Len() > maxOperations {
		m.evictOperations()
	}

	out := *op

	return &out
}

func (m *Mock) evictOperations() {
	all := m.operations.SortedValues()
	slices.SortFunc(all, func(a, b spdriver.Operation) int { return cmp.Compare(a.Seq, b.Seq) })

	for i := range all[:min(evictBatch, len(all))] {
		m.operations.Delete(all[i].Name)
	}
}

// GetOperation returns a recorded (done) long-running operation by name. An
// operation that was never created is NOT_FOUND, matching real GCP.
func (m *Mock) GetOperation(_ context.Context, name string) (*spdriver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	op, ok := m.operations.Get(name)
	if !ok {
		return nil, notFound("operation", name)
	}

	return &op, nil
}

// ListOperations returns the operations on parent and its children, newest first.
// parent is an instance, database or backup name, and must exist. A dropped
// database keeps its history, so its instance still lists it.
func (m *Mock) ListOperations(_ context.Context, parent string) ([]spdriver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.instances.Has(parent) && !m.databases.Has(parent) && !m.backups.Has(parent) {
		return nil, notFound("resource", parent)
	}

	all := m.operations.SortedValues()
	out := make([]spdriver.Operation, 0, len(all))

	for i := range all {
		if strings.HasPrefix(all[i].Name, parent+"/") {
			out = append(out, all[i])
		}
	}

	slices.SortFunc(out, func(a, b spdriver.Operation) int { return cmp.Compare(b.Seq, a.Seq) })

	return out, nil
}
