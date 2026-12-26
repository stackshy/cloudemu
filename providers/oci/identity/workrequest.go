package identity

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation. A
// compartment's work request is listed in its parent.

func (m *Mock) createCompartmentOperation(
	_ context.Context, _ driver.OCICompartmentSpec, out *driver.OCICompartmentInfo,
) (opdriver.Start, bool) {
	return m.compartmentWork("CREATE_COMPARTMENT", ociwork.Created, out), true
}

func (m *Mock) deleteCompartmentOperation(_ context.Context, _ string, out *driver.OCICompartmentInfo) (opdriver.Start, bool) {
	return m.compartmentWork("DELETE_COMPARTMENT", ociwork.Deleted, out), true
}

func (m *Mock) compartmentWork(operation, action string, c *driver.OCICompartmentInfo) opdriver.Start {
	return ociwork.Request(m.opts, "identity", c.ParentID, operation,
		opdriver.Resource{Type: kindCompartment, ID: c.ID, Action: action})
}
