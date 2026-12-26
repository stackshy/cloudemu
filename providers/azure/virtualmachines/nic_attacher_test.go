package virtualmachines

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// countingEngine records what a VM create starts and stops.
type countingEngine struct {
	provisioned, deprovisioned int
	onProvision                func()
}

func (e *countingEngine) Provision(context.Context, config.ComputeProvisionRequest) (config.ComputeProvisionResult, error) {
	e.provisioned++

	if e.onProvision != nil {
		e.onProvision()
	}

	return config.ComputeProvisionResult{IP: "10.0.0.5"}, nil
}

func (*countingEngine) ConsoleOutput(context.Context, string) ([]byte, error) { return nil, nil }

func (e *countingEngine) Deprovision(context.Context, string) error {
	e.deprovisioned++

	return nil
}

func nicVMConfig(names ...string) driver.InstanceConfig {
	cfg := driver.InstanceConfig{ImageID: "img-123", InstanceType: "Standard_B1s", ResourceGroup: rollbackNICRG}
	for _, n := range names {
		cfg.NetworkInterfaces = append(cfg.NetworkInterfaces, driver.AzureNICRef{ResourceGroup: rollbackNICRG, Name: n})
	}

	return cfg
}

func requireNoVMs(t *testing.T, m *Mock) {
	t.Helper()

	insts, err := m.DescribeInstances(context.Background(), nil, nil)
	require.NoError(t, err)
	require.Empty(t, insts, "a refused create must leave no VM")
}

func requireMissingNIC(t *testing.T, err error, name string) {
	t.Helper()

	require.True(t, cerrors.IsInvalidArgument(err), "error = %v", err)
	require.Equal(t, driver.AzureCodeNetworkInterfaceNotFound, cerrors.ReasonOf(err))
	require.Contains(t, cerrors.Message(err), name)
}

func TestCreateVMRejectsMissingNIC(t *testing.T) {
	ctx := context.Background()
	engine := &countingEngine{}
	m, net := newVMMockWithVNet(engine)
	createSharedNIC(t, net, "nic-ok")

	_, err := m.RunInstances(ctx, nicVMConfig("nic-ok", "nic-missing"), 1)
	requireMissingNIC(t, err, "nic-missing")
	requireNoVMs(t, m)
	assert.Zero(t, engine.provisioned, "the references are checked before anything starts")

	insts, err := m.RunInstances(ctx, nicVMConfig("nic-ok"), 1)
	require.NoError(t, err)

	err = m.UpdateInstance(ctx, insts[0].ID, nicVMConfig("nic-missing"))
	requireMissingNIC(t, err, "nic-missing")

	nic, err := net.GetNetworkInterface(ctx, rollbackNICRG, "nic-ok")
	require.NoError(t, err)
	assert.NotEmpty(t, nic.VirtualMachineID, "a refused update keeps the attached interface")
}

func TestCreateVMRejectsAttachedNIC(t *testing.T) {
	ctx := context.Background()
	engine := &countingEngine{}
	m, net := newVMMockWithVNet(engine)
	createSharedNIC(t, net, "nic-a")
	createSharedNIC(t, net, "nic-b")

	_, err := m.RunInstances(ctx, nicVMConfig("nic-a"), 1)
	require.NoError(t, err)

	_, err = m.RunInstances(ctx, nicVMConfig("nic-b", "nic-a"), 1)

	inUse, ok := cerrors.DetailOf[netdriver.AzureNICHolder](err)
	require.True(t, ok, "error = %v", err)
	assert.Equal(t, "nic-a", inUse.Name)
	assert.Equal(t, 1, engine.provisioned, "the second VM must not start")

	free, err := net.GetNetworkInterface(ctx, rollbackNICRG, "nic-b")
	require.NoError(t, err)
	assert.Empty(t, free.VirtualMachineID)
}

// TestCreateVMUndoneWhenAttachFails deletes the interface after the check and
// before the attach: the VM the engine already started must be stopped again.
func TestCreateVMUndoneWhenAttachFails(t *testing.T) {
	ctx := context.Background()
	engine := &countingEngine{}
	m, net := newVMMockWithVNet(engine)
	createSharedNIC(t, net, "nic-gone")

	engine.onProvision = func() { require.NoError(t, net.DeleteNetworkInterface(ctx, rollbackNICRG, "nic-gone")) }

	_, err := m.RunInstances(ctx, nicVMConfig("nic-gone"), 1)
	requireMissingNIC(t, err, "nic-gone")
	requireNoVMs(t, m)
	assert.Equal(t, engine.provisioned, engine.deprovisioned, "the started VM must be stopped")
}

// TestCreateVMAgainstNICDelete races a create against the delete of its
// interface: either the VM exists and holds the interface, or neither does.
func TestCreateVMAgainstNICDelete(t *testing.T) {
	const rounds = 50

	ctx := context.Background()

	for range rounds {
		m, net := newVMMockWithVNet(nil)
		createSharedNIC(t, net, "nic-race")

		var (
			wg             sync.WaitGroup
			runErr, delErr error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			_, runErr = m.RunInstances(ctx, nicVMConfig("nic-race"), 1)
		}()
		go func() {
			defer wg.Done()

			delErr = net.DeleteNetworkInterface(ctx, rollbackNICRG, "nic-race")
		}()

		wg.Wait()
		checkCreateDeleteOutcome(t, m, net, runErr, delErr)
	}
}

func checkCreateDeleteOutcome(t *testing.T, m *Mock, net *vnet.Mock, runErr, delErr error) {
	t.Helper()

	if runErr != nil {
		requireMissingNIC(t, runErr, "nic-race")
		require.NoError(t, delErr)
		requireNoVMs(t, m)

		return
	}

	require.Equal(t, netdriver.AzureReasonNICInUse, cerrors.ReasonOf(delErr), "delete error = %v", delErr)

	nic, err := net.GetNetworkInterface(context.Background(), rollbackNICRG, "nic-race")
	require.NoError(t, err)
	require.NotEmpty(t, nic.VirtualMachineID)
}
