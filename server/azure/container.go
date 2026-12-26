package azure

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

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
