package resourcegroups

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// reasonDeletionBlocked is the reason ARM reports when part of a resource
// group could not be deleted.
const reasonDeletionBlocked = "ResourceGroupDeletionBlocked"

// DeleteResourceGroup deletes the group sub/name with everything the
// registered services keep in it, and reports whether the delete started. The
// group is Deleting until the last resource is gone. When a resource cannot be
// deleted the group stays, as ARM rolls it back, and the operation reports the
// failure: ARM accepts the delete and says so on the poll. A missing group is
// NotFound.
//
//cloudemu:operation arm
func (m *Mock) DeleteResourceGroup(ctx context.Context, sub, name string) (existed bool, err error) {
	if serr := m.inSubscription(ctx, sub); serr != nil {
		return false, serr
	}

	k := key(sub, name)
	started := false

	err = m.members.Delete(opdriver.WithoutSlot(ctx), scope.Scope{Subscription: sub, ResourceGroup: name},
		func(st scope.State) error {
			merr := m.mark(k, name, st)
			started = started || merr == nil

			return merr
		})

	switch {
	case err == nil:
		return true, nil
	case !started:
		return false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.failures[k] = &opdriver.Error{
		Code: cerrors.FailedPrecondition, Reason: reasonDeletionBlocked,
		Message: "Deletion of resource group '" + name + "' failed as resources in it could not be deleted: " +
			err.Error() + ". The provisioning state of the resource group will be rolled back.",
	}

	return true, nil
}

// mark stores a step of the delete of the group at k.
func (m *Mock) mark(k, name string, st scope.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	switch st {
	case scope.StateDeleting:
		// The delete then also reaches what the move brings in.
		for m.moving[k] {
			m.moved.Wait()
		}

		if err := m.writable(k, name); err != nil {
			return err
		}

		if !m.store.Has(k) {
			return notFound(name)
		}

		m.deleting[k] = true
	case scope.StateDeleted:
		m.store.Delete(k)
		delete(m.deleting, k)
	case scope.StateActive, scope.StateDeleteRequested, scope.StateMoving:
		delete(m.deleting, k)
	}

	return nil
}

// takeFailure returns why the last delete of the group sub/name failed, once.
func (m *Mock) takeFailure(sub, name string) *opdriver.Error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, name)
	failure := m.failures[k]
	delete(m.failures, k)

	return failure
}
