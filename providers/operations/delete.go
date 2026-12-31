package operations

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// DeleteUnder deletes the records of service on parent and on everything below
// it, for a provider whose delete of a resource also drops its operations.
func DeleteUnder(ctx context.Context, ops opdriver.Operations, service, parent string) error {
	recs, err := ops.ListOperations(ctx, parent, opdriver.Filter{Service: service, ParentPrefix: true})
	if err != nil {
		return err
	}

	for i := range recs {
		// The cap may have dropped it since the list.
		if err := ops.DeleteOperation(ctx, recs[i].Name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}
