package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestVMOfASecondSubscriptionLetsGoOfItsNIC: a library caller that names no
// subscription deletes a VM, or its group, in the second one. The interface the
// VM held there is released, though the default subscription has one of that name.
func TestVMOfASecondSubscriptionLetsGoOfItsNIC(t *testing.T) {
	setup := func(t *testing.T) (p *azure.Provider, ctxB context.Context, vmID string) {
		t.Helper()

		p = azure.New(config.WithAzureSubscriptions("sub-b"))
		ctxB = scope.WithSubscription(context.Background(), "sub-b")

		_, err := p.ResourceGroups.CreateOrUpdateResourceGroup(ctxB, "sub-b", "rg", map[string]any{"location": "eastus"})
		noError(t, err)

		for _, ctx := range []context.Context{context.Background(), ctxB} {
			vnet, err := p.VNet.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
			noError(t, err)

			subnet, err := p.VNet.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vnet.ID, CIDRBlock: "10.0.0.0/24"})
			noError(t, err)

			_, err = p.VNet.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", netdriver.AzureNICConfig{
				IPConfigs: []netdriver.AzureIPConfig{{Name: "ip", SubnetID: subnet.ID}},
			})
			noError(t, err)
		}

		// The tag alone says where the VM is.
		vms, err := p.VirtualMachines.RunInstances(context.Background(), computedriver.InstanceConfig{
			ImageID: "i", InstanceType: "Standard_B1s", ResourceGroup: "rg",
			NetworkInterfaces: []computedriver.AzureNICRef{{ResourceGroup: "rg", Name: "nic"}},
			Tags:              map[string]string{"cloudemu:azureSub": "sub-b", "cloudemu:azureVMName": "vm"},
		}, 1)
		noError(t, err)

		nic, err := p.VNet.GetNetworkInterface(ctxB, "rg", "nic")
		noError(t, err)

		if nic.VirtualMachineID == "" {
			t.Fatal("the VM did not take the interface of its own subscription")
		}

		return p, ctxB, vms[0].ID
	}

	t.Run("terminate", func(t *testing.T) {
		p, ctxB, vmID := setup(t)
		noError(t, p.VirtualMachines.TerminateInstances(context.Background(), []string{vmID}))

		nic, err := p.VNet.GetNetworkInterface(ctxB, "rg", "nic")
		noError(t, err)

		if nic.VirtualMachineID != "" {
			t.Errorf("interface still names the machine %q", nic.VirtualMachineID)
		}
	})

	t.Run("group delete", func(t *testing.T) {
		p, ctxB, _ := setup(t)

		_, err := p.ResourceGroups.DeleteResourceGroup(context.Background(), "sub-b", "rg")
		noError(t, err)

		if _, err := p.VNet.GetNetworkInterface(ctxB, "rg", "nic"); !cerrors.IsNotFound(err) {
			t.Errorf("interface after the group delete: %v, want NotFound", err)
		}

		if _, err := p.VNet.GetNetworkInterface(context.Background(), "rg", "nic"); err != nil {
			t.Errorf("interface of the default subscription: %v", err)
		}
	})
}
