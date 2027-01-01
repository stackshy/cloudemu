package chaosstudio

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/chaosstudio/driver"
)

// targetTypes is a sample of the target types Chaos Studio supports:
// https://learn.microsoft.com/azure/chaos-studio/chaos-studio-fault-providers
func targetTypes() []driver.TargetType {
	return []driver.TargetType{
		{Name: "Microsoft-AzureKubernetesServiceChaosMesh", DisplayName: "AKS Chaos Mesh",
			ResourceTypes: []string{"Microsoft.ContainerService/managedClusters"}},
		{Name: "Microsoft-CosmosDB", DisplayName: "Cosmos DB",
			ResourceTypes: []string{"Microsoft.DocumentDB/databaseAccounts"}},
		{Name: "Microsoft-KeyVault", DisplayName: "Key Vault", ResourceTypes: []string{"Microsoft.KeyVault/vaults"}},
		{Name: "Microsoft-NetworkSecurityGroup", DisplayName: "Network Security Group",
			ResourceTypes: []string{"Microsoft.Network/networkSecurityGroups"}},
		{Name: "Microsoft-VirtualMachine", DisplayName: "Virtual Machine",
			ResourceTypes: []string{"Microsoft.Compute/virtualMachines"}},
		{Name: "Microsoft-VirtualMachineScaleSet", DisplayName: "Virtual Machine Scale Set",
			ResourceTypes: []string{"Microsoft.Compute/virtualMachineScaleSets"}},
	}
}

// ListTargetTypes returns the target types of a location.
func (*Mock) ListTargetTypes(_ context.Context, _ string) ([]driver.TargetType, error) {
	return targetTypes(), nil
}

// GetTargetType returns one target type, or NotFound.
func (*Mock) GetTargetType(_ context.Context, location, name string) (*driver.TargetType, error) {
	for _, t := range targetTypes() {
		if strings.EqualFold(t.Name, name) {
			return &t, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "target type %q not found in location %q", name, location)
}
