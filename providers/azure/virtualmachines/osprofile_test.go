package virtualmachines

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stretchr/testify/require"
)

func TestPatchInstanceRefusesOSProfileChange(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "img-1", InstanceType: "Standard_B1s",
		ComputerName: "one", AdminUsername: "azureuser",
	}, 1)
	require.NoError(t, err)
	id := instances[0].ID

	same := "one"
	require.NoError(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{ComputerName: &same}))

	other := "two"
	require.Error(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{ComputerName: &other}))

	empty := ""
	require.Error(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{ComputerName: &empty}))
	require.Error(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{AdminUsername: &empty}))

	inst, ok := m.instances.Get(id)
	require.True(t, ok)
	require.Equal(t, "one", inst.ComputerName)
	require.Equal(t, "azureuser", inst.AdminUsername)
}
