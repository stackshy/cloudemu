package objectstorage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestCopyOperation: a copy is listed in the destination bucket's compartment
// and names the object it created.
func TestCopyOperation(t *testing.T) {
	opts := config.NewOptions()
	m := New(opts)
	require.NoError(t, m.CreateBucket(t.Context(), "dst"))

	got, ok := m.copyObjectWithOperation(t.Context(), driver.OCICopySpec{DestinationBucket: "dst", DestinationObject: "k"})
	assert.True(t, ok)
	assert.Equal(t, "COPY_OBJECT", got.Type)
	assert.Equal(t, opts.CompartmentID, got.Parent)
	assert.Equal(t, []opdriver.Resource{{Type: "object", ID: "dst/k", Action: ociwork.Created}}, got.Resources)
}
