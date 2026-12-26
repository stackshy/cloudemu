package resourcegroups

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	operationService = "Microsoft.Resources"

	// OperationDelete and OperationMove are the types of the operations a
	// resource group delete and a move of its resources start. A finished move
	// has no body to answer.
	OperationDelete = "delete"
	OperationMove   = "move"

	// reasonDeletionBlocked is the reason ARM reports when part of a resource
	// group could not be deleted.
	reasonDeletionBlocked = "ResourceGroupDeletionBlocked"
)

// Deletion is the outcome of a resource group delete that started. Failure
// is set when a resource in the group could not be deleted.
type Deletion struct {
	Failure *opdriver.Error
}

// DeleteResourceGroup deletes the group sub/name and runs purge to delete what
// is in it. When purge fails the group is put back, as ARM rolls it back, and
// the operation reports the failure. A missing group is NotFound.
//
//cloudemu:operation arm
func (m *Mock) DeleteResourceGroup(
	ctx context.Context, sub, name string, purge func(context.Context) error,
) (*Deletion, error) {
	m.mu.Lock()
	group, existed := m.store.Get(key(sub, name))
	m.store.Delete(key(sub, name))
	m.mu.Unlock()

	if !existed {
		return nil, cerrors.Newf(cerrors.NotFound, "Resource group '%s' could not be found.", name)
	}

	if err := purge(opdriver.WithoutSlot(ctx)); err != nil {
		m.Put(sub, name, group)

		return &Deletion{Failure: &opdriver.Error{
			Code: cerrors.FailedPrecondition, Reason: reasonDeletionBlocked,
			Message: "Deletion of resource group '" + name + "' failed as resources in it could not be deleted: " +
				err.Error() + ". The provisioning state of the resource group will be rolled back.",
		}}, nil
	}

	return &Deletion{}, nil
}

// RecordMove is called once the resources of the group sub/name moved, or were
// checked for a move.
//
//cloudemu:operation arm
func (*Mock) RecordMove(_ context.Context, _, _ string) error { return nil }

// deleteResourceGroupOperation describes the delete under the group's name, so
// the delete of a group that was created again replaces the record.
func (*Mock) deleteResourceGroupOperation(
	_ context.Context, sub, name string, _ func(context.Context) error, out *Deletion,
) (opdriver.Start, bool) {
	s := operation(sub, OperationDelete, name, name)
	s.Err = out.Failure

	return s, true
}

func (*Mock) recordMoveOperation(_ context.Context, sub, name string) (opdriver.Start, bool) {
	return operation(sub, OperationMove, name, "move-"+idgen.UUID()), true
}

// operation describes an operation ARM reports with Location only.
func operation(sub, verb, group, id string) opdriver.Start {
	s := opdriver.ARMStart("/subscriptions/"+sub+"/operationresults/"+id, operationService, verb,
		"/subscriptions/"+sub+"/resourceGroups/"+strings.ToLower(group))
	s.ResultPath = s.Name

	return s
}

// defaultRecords caps the operation records NewDefault keeps.
const defaultRecords = 1000

// NewDefault returns the store of a server that was wired without one. Its
// calls start operations as the provider's do.
func NewDefault() *API {
	o := config.NewOptions()
	records := operations.New(o.Clock, operations.Limits{Total: defaultRecords})

	return NewAPI(New(o), intercept.New(o, "azure", intercept.WithOperations(records)), "resourcegroups")
}
