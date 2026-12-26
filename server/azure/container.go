package azure

import (
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// refuseContainerWrite refuses a write into a resource group whose delete is
// running or that a move uses, as ARM does. Reads go on. So do deletes in a
// group being deleted, which only finish what the group delete does.
func refuseContainerWrite(verb, group string, st scope.State) error {
	switch {
	case verb == verbRead:
		return nil
	case st == scope.StateDeleting && verb != verbDelete:
		return driver.BeingDeleted(group)
	case st == scope.StateMoving:
		return driver.BeingMoved(group)
	default:
		return nil
	}
}
