package virtualmachines

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stretchr/testify/require"
)

func TestPatchInstanceRecordsLegacyOSProfileUnlessSkipped(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "img-1", InstanceType: "Standard_B1s",
	}, 1)
	require.NoError(t, err)
	id := instances[0].ID

	name := "one"
	user := "azureuser"
	require.NoError(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{
		ComputerName: &name, AdminUsername: &user, SkipOSProfileRecord: true,
	}))
	inst, ok := m.instances.Get(id)
	require.True(t, ok)
	require.Empty(t, inst.ComputerName)
	require.Empty(t, inst.AdminUsername)

	require.NoError(t, m.PatchInstance(ctx, id, driver.AzureVMPatch{
		ComputerName: &name, AdminUsername: &user,
	}))
	inst, ok = m.instances.Get(id)
	require.True(t, ok)
	require.Equal(t, "one", inst.ComputerName)
	require.Equal(t, "azureuser", inst.AdminUsername)

	empty := ""
	err = m.PatchInstance(ctx, id, driver.AzureVMPatch{ComputerName: &empty})
	require.Error(t, err)
	inst, ok = m.instances.Get(id)
	require.True(t, ok)
	require.Equal(t, "one", inst.ComputerName)
}
