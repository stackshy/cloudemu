package spanner

import (
	"context"
	"encoding/json"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func operationName(target, id string) string { return target + "/operations/" + id }

// record stores the finished operation op describes under op.TargetName and
// returns it. An empty id gets a generated one. The caller holds the write lock.
func (m *Mock) record(op *spdriver.Operation, id string) (*spdriver.Operation, error) {
	if id == "" {
		id = idgen.GenerateID("spanner-" + op.Type + "-")
	}

	start := opdriver.Start{
		Name:    operationName(op.TargetName, id),
		Kind:    opdriver.KindLRO,
		Service: spdriver.OperationService,
		Parent:  op.TargetName,
		Type:    op.Type,
		Target:  op.TargetName,
	}

	result, err := json.Marshal(spdriver.OperationResult{Instance: op.Instance, Database: op.Database, Backup: op.Backup})
	if err != nil {
		return nil, badRecord(start.Name, err)
	}

	detail, err := json.Marshal(spdriver.OperationDetail{
		Statements: op.Statements, UpdateMask: op.UpdateMask, SourceBackup: op.SourceBackup,
	})
	if err != nil {
		return nil, badRecord(start.Name, err)
	}

	start.Result, start.Detail = result, detail

	rec, err := m.ops.Record(start)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec)
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) (*spdriver.Operation, error) {
	var (
		result spdriver.OperationResult
		detail spdriver.OperationDetail
	)

	if err := json.Unmarshal(rec.Result, &result); err != nil {
		return nil, badRecord(rec.Name, err)
	}

	if err := json.Unmarshal(rec.Detail, &detail); err != nil {
		return nil, badRecord(rec.Name, err)
	}

	return &spdriver.Operation{
		Name:         rec.Name,
		Done:         rec.Done,
		TargetName:   rec.Target,
		Type:         rec.Type,
		Seq:          rec.Seq,
		StartTime:    rec.Started,
		EndTime:      rec.Ended,
		Instance:     result.Instance,
		Database:     result.Database,
		Backup:       result.Backup,
		Statements:   detail.Statements,
		UpdateMask:   detail.UpdateMask,
		SourceBackup: detail.SourceBackup,
	}, nil
}

func badRecord(name string, err error) error {
	return cerrors.Newf(cerrors.Internal, "operation %s: %v", name, err)
}

// GetOperation returns a recorded (done) long-running operation by name. An
// operation that was never created is NOT_FOUND, matching real GCP.
func (m *Mock) GetOperation(ctx context.Context, name string) (*spdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, spdriver.OperationService, name)
	if cerrors.IsNotFound(err) {
		return nil, notFound("operation", name)
	}

	if err != nil {
		return nil, err
	}

	return toOperation(rec)
}

// ListOperations returns the operations on parent and its children, newest first.
// parent is an instance, database or backup name, and must exist. A dropped
// database keeps its history, so its instance still lists it.
func (m *Mock) ListOperations(ctx context.Context, parent string) ([]spdriver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.instances.Has(parent) && !m.databases.Has(parent) && !m.backups.Has(parent) {
		return nil, notFound("resource", parent)
	}

	recs, err := m.ops.ListOperations(ctx, parent, opdriver.Filter{Service: spdriver.OperationService, ParentPrefix: true})
	if err != nil {
		return nil, err
	}

	slices.Reverse(recs)

	out := make([]spdriver.Operation, 0, len(recs))

	for i := range recs {
		op, err := toOperation(&recs[i])
		if err != nil {
			return nil, err
		}

		out = append(out, *op)
	}

	return out, nil
}
