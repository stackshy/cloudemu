package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestCompartmentOperations: the work request of a compartment is listed in
// its parent, which is still there after the delete.
func TestCompartmentOperations(t *testing.T) {
	m := New(config.NewOptions())
	c := &driver.OCICompartmentInfo{ID: "ocid1.compartment.oc1..a", ParentID: "ocid1.tenancy.oc1..t"}

	created, ok := m.createCompartmentOperation(t.Context(), driver.OCICompartmentSpec{}, c)
	assert.True(t, ok)
	assert.Equal(t, "CREATE_COMPARTMENT", created.Type)

	deleted, ok := m.deleteCompartmentOperation(t.Context(), c.ID, c)
	assert.True(t, ok)
	assert.Equal(t, "DELETE_COMPARTMENT", deleted.Type)
	assert.Equal(t, c.ParentID, deleted.Parent)
	assert.Equal(t, c.ID, deleted.Target)
	assert.Equal(t, []opdriver.Resource{{Type: "compartment", ID: c.ID, Action: ociwork.Deleted}}, deleted.Resources)
	assert.NotEqual(t, created.Name, deleted.Name, "every work request has its own OCID")
}
