package compute_test

import (
	"testing"

	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestISCSIAfterRestore attaches a volume over iSCSI, restores the provider
// into a fresh one and attaches another: the first attachment kept its portal
// and the second has a different one.
func TestISCSIAfterRestore(t *testing.T) {
	src, dst := ociprovider.New(), ociprovider.New()
	c, restored := sdkClientsFor(t, src), sdkClientsFor(t, dst)
	vm := c.launch(t)
	first := c.attachISCSI(t, vm)

	require.NoError(t, snapshottest.Copy(t.Context(), src, dst))

	out, err := restored.compute.GetVolumeAttachment(t.Context(), core.GetVolumeAttachmentRequest{VolumeAttachmentId: first.Id})
	require.NoError(t, err)

	kept, ok := out.VolumeAttachment.(core.IScsiVolumeAttachment)
	require.True(t, ok, "got %T", out.VolumeAttachment)
	assert.Equal(t, *first.Ipv4, *kept.Ipv4)
	assert.Equal(t, *first.Iqn, *kept.Iqn)

	second := restored.attachISCSI(t, vm)
	assert.NotEqual(t, *first.Ipv4, *second.Ipv4)
}
