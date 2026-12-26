package azure

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/azure/subscriptions"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// newSubscriptionGate refuses every ARM request in a subscription that does not
// exist with the 404 SubscriptionNotFound ARM answers before it looks at the
// resource group or the resource type. Without a store there is no gate.
func newSubscriptionGate(subs subscriptions.Backend) preDispatch {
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

// refuseContainerWrite refuses a write into a resource group whose delete is
// running or that a move uses, as ARM does. Reads go on. So do deletes in a
// group being deleted, which only finish what the group delete does.
func refuseContainerWrite(method, group string, st scope.State) error {
	switch method {
	case http.MethodPut, http.MethodPatch, http.MethodPost:
		if st == scope.StateDeleting {
			return driver.BeingDeleted(group)
		}
	case http.MethodDelete:
	default:
		return nil
	}

	if st == scope.StateMoving {
		return driver.BeingMoved(group)
	}

	return nil
}

// admitContainerWrite answers r when refuseContainerWrite refuses it and reports
// whether r may go on.
func admitContainerWrite(w http.ResponseWriter, r *http.Request, group string, st scope.State) bool {
	err := refuseContainerWrite(r.Method, group, st)
	if err == nil {
		return true
	}

	resourcegroups.WriteErr(w, err)

	return false
}
