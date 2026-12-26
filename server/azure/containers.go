package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// SubscriptionStore is what the server needs of the subscription provider. The
// provider's *subscriptions.API satisfies it.
type SubscriptionStore interface {
	subdriver.Subscriptions
	subdriver.Directory
}

// newSubscriptionGate refuses every ARM request in a subscription that does not
// exist with the 404 SubscriptionNotFound ARM answers before it looks at the
// resource group or the resource type. Without a store there is no gate.
func newSubscriptionGate(subs SubscriptionStore) preDispatch {
	if subs == nil {
		return nil
	}

	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if !isControlPlane(r.URL.Path) {
			return r, true
		}

		id, _, _ := strings.Cut(r.URL.Path[len("/subscriptions/"):], "/")
		if id == "" {
			return r, true
		}

		if _, ok := subs.State(r.Context(), scope.Scope{Subscription: id}); ok {
			return r, true
		}

		azurearm.WriteCErr(w, subdriver.NotFound(id))

		return r, false
	}
}

// writeIntoDeleting refuses a write into a resource group whose delete is
// running, as ARM does: the resource would outlive its group. Reads go on, and
// so do deletes, which only finish what the group delete does.
func writeIntoDeleting(method, group string, st scope.State) error {
	if st != scope.StateDeleting {
		return nil
	}

	switch method {
	case http.MethodPut, http.MethodPatch, http.MethodPost:
		return driver.BeingDeleted(group)
	default:
		return nil
	}
}

// admitContainerWrite answers r when writeIntoDeleting refuses it and reports
// whether r may go on.
func admitContainerWrite(w http.ResponseWriter, r *http.Request, group string, st scope.State) bool {
	err := writeIntoDeleting(r.Method, group, st)
	if err == nil {
		return true
	}

	azurearm.WriteError(w, http.StatusConflict, cerrors.ReasonOf(err), cerrors.Message(err))

	return false
}
