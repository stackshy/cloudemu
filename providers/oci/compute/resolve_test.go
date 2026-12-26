package compute_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	ocicompute "github.com/stackshy/cloudemu/v2/providers/oci/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.InstanceResolver = (*ocicompute.Mock)(nil)

func TestResolveInstance(t *testing.T) {
	f := newFixture(t)
	id := f.launch(t).ID

	got, err := f.compute.ResolveInstance(f.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, id, got)

	for _, ref := range []string{"", "ocid1.instance.oc1.iad.missing"} {
		_, err := f.compute.ResolveInstance(f.ctx, ref)
		assert.True(t, cerrors.IsNotFound(err), "ResolveInstance(%q) err = %v, want NotFound", ref, err)
	}
}
