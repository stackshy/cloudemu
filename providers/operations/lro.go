package operations

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The helpers of a provider whose driver calls return their operation: it
// records the operation itself, in the store the factory gives it.

// LocationStart describes a finished operation of a GCP location.
func LocationStart(clock config.Clock, service, project, location, typ, target string) opdriver.Start {
	parent := "projects/" + project + "/locations/" + location

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(clock.Now()),
		Kind:    opdriver.KindLRO,
		Service: service,
		Parent:  parent,
		Type:    typ,
		Target:  target,
	}
}

// RecordResult records s with result, the driver value the call returned. A
// nil result, as of a delete, leaves the record without one.
//
//nolint:gocritic // hugeParam: s goes on to Record, which takes the description by value
func RecordResult[T any](rec opdriver.Recorder, s opdriver.Start, result *T) (opdriver.Operation, error) {
	if result != nil {
		raw, err := json.Marshal(result)
		if err != nil {
			return opdriver.Operation{}, cerrors.Newf(cerrors.Internal, "operation %s: %v", s.Name, err)
		}

		s.Result = raw
	}

	return rec.Record(s)
}

// Owned returns the record named name if it belongs to service, or a NotFound
// error.
func Owned(ctx context.Context, ops opdriver.Operations, service, name string) (*opdriver.Operation, error) {
	op, err := ops.GetOperation(ctx, name)
	if err != nil {
		return nil, err
	}

	if op.Service != service {
		return nil, notFound(name)
	}

	return op, nil
}
