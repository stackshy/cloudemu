package vcn

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestNetworkOperations: a work request names the moved or changed resource
// and is listed in the compartment it is in after the call.
func TestNetworkOperations(t *testing.T) {
	const theirs = "ocid1.compartment.oc1..theirs"

	m := New(config.NewOptions())

	v, err := m.CreateVPC(scope.WithCompartment(t.Context(), theirs), driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	add, ok := m.addVCNCIDROperation(t.Context(), v.ID, "10.1.0.0/16")
	assert.True(t, ok)

	remove, ok := m.removeVCNCIDROperation(t.Context(), v.ID, "10.1.0.0/16")
	assert.True(t, ok)

	move, ok := m.changeCompartmentOperation(t.Context(), v.ID, theirs)
	assert.True(t, ok)

	for want, got := range map[string]opdriver.Start{
		"ADD_VCN_CIDR": add, "REMOVE_VCN_CIDR": remove, "CHANGE_VCN_COMPARTMENT": move,
	} {
		assert.Equal(t, want, got.Type)
		assert.Equal(t, theirs, got.Parent, want)
		assert.Equal(t, []opdriver.Resource{{Type: "vcn", ID: v.ID, Action: ociwork.Updated}}, got.Resources, want)
	}
}

// TestAddVCNCIDRs: the extra blocks of a create join the VCN, and a bad one
// fails the call.
func TestAddVCNCIDRs(t *testing.T) {
	m := New(config.NewOptions())

	v, err := m.CreateVPC(t.Context(), driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	require.NoError(t, m.AddVCNCIDRs(t.Context(), v.ID, []string{"10.1.0.0/16", "10.2.0.0/16"}))
	assert.Equal(t, []string{"10.0.0.0/16", "10.1.0.0/16", "10.2.0.0/16"}, m.VCNCIDRs(v.ID))
	assert.Error(t, m.AddVCNCIDRs(t.Context(), v.ID, []string{"10.1.0.0/16"}))
}
