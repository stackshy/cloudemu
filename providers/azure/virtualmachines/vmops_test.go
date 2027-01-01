package virtualmachines

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func runVM(t *testing.T, m *Mock, cfg driver.InstanceConfig) string {
	t.Helper()

	got, err := m.RunInstances(context.Background(), cfg, 1)
	require.NoError(t, err)

	return got[0].ID
}

func TestCheckCommand(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	linux := runVM(t, m, driver.InstanceConfig{OSType: "Linux"})
	windows := runVM(t, m, driver.InstanceConfig{OSType: "Windows"})
	script := []string{"date"}

	require.NoError(t, m.CheckCommand(ctx, linux, driver.AzureCommand{ID: "runshellscript", Script: script}))
	require.NoError(t, m.CheckCommand(ctx, windows, driver.AzureCommand{ID: "ipconfig"}))

	for name, cmd := range map[string]driver.AzureCommand{
		"no id":             {},
		"command of the OS": {ID: "RunPowerShellScript", Script: script},
		"no script":         {ID: "RunShellScript"},
	} {
		assert.True(t, cerrors.IsInvalidArgument(m.CheckCommand(ctx, linux, cmd)), name)
	}

	require.NoError(t, m.StopInstances(ctx, []string{linux}))

	_, runErr := m.RunCommand(ctx, linux)
	_, assessErr := m.AssessPatches(ctx, linux)

	for _, err := range []error{runErr, assessErr, m.CheckCommand(ctx, linux, driver.AzureCommand{ID: "ifconfig"})} {
		assert.Equal(t, driver.AzureReasonOperationNotAllowed, cerrors.ReasonOf(err))
	}
}

func TestSimulateEviction(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	regular := runVM(t, m, driver.InstanceConfig{})
	spot := runVM(t, m, driver.InstanceConfig{Priority: "Spot"})

	assert.Equal(t, driver.AzureReasonOperationNotAllowed, cerrors.ReasonOf(m.SimulateEviction(ctx, regular)))
	require.NoError(t, m.SimulateEviction(ctx, spot))
	assert.Equal(t, driver.AzureReasonOperationNotAllowed, cerrors.ReasonOf(m.SimulateEviction(ctx, spot)), "it no longer runs")
}

func TestCheckCapture(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	id := runVM(t, m, driver.InstanceConfig{})

	assert.Equal(t, driver.AzureReasonOperationNotAllowed, cerrors.ReasonOf(m.CheckCapture(ctx, id)))
	require.NoError(t, m.StopInstances(ctx, []string{id}))
	require.NoError(t, m.GeneralizeInstance(ctx, id))
	require.NoError(t, m.CheckCapture(ctx, id))
}
