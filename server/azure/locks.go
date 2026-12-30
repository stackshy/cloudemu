package azure

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/locks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// lockChecker applies management locks to every resource type at once.
//
//   - Data-plane paths are exempt: locks are control-plane only.
//   - Reads are always allowed.
//   - The routes of the locks API are exempt (server.LockExempt), so a caller
//     can always remove a lock and unlock the scope it covers.
//   - Any other call is checked against the covering locks and gets 409
//     ScopeLocked when one blocks it.
//
// Without a locks handler nothing is locked.
type lockChecker struct{ locks *locks.Handler }

func newLockChecker(h *locks.Handler) lockChecker { return lockChecker{locks: h} }

// Check implements server.LockChecker.
func (k lockChecker) Check(_ context.Context, c *server.Call) error {
	verb := verbOf(c.Operation)
	if k.locks == nil || verb == verbRead || !isControlPlane(c.Resource) || c.Route.Locks == server.LockExempt {
		return nil
	}

	lockedScope, _, blocked := k.locks.Enforce(c.Resource, lockMethod(verb))
	if !blocked {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, azurearm.ReasonScopeLocked,
		"The scope '%s' cannot perform '%s' operation because the following scope(s) are locked: "+
			"'%s'. Please remove the lock and try again.", c.Resource, verb, lockedScope)
}

// lockMethod is the HTTP method the lock levels are defined on: a delete, or
// any other change.
func lockMethod(verb string) string {
	if verb == verbDelete {
		return http.MethodDelete
	}

	return http.MethodPut
}
