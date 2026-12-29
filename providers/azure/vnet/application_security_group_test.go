package vnet

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestResourcesWithoutLocation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	net, _, err := m.PutAzureNetworkResource(ctx, driver.AzureNetworkResource{Type: "networkWatchers", ResourceGroup: "rg", Name: "n"})
	if err != nil {
		t.Fatalf("create a network watcher: %v", err)
	}

	if err := m.PutAzureNSGMetadata(ctx, "nsg", driver.AzureNSGMetadata{}); err != nil {
		t.Fatalf("put NSG metadata: %v", err)
	}

	if err := m.PutAzureRouteTableMetadata(ctx, "rt", driver.AzureRouteTableMetadata{}); err != nil {
		t.Fatalf("put route table metadata: %v", err)
	}

	if err := m.PutAzureVNetMetadata(ctx, "v", driver.AzureVNetMetadata{}); err != nil {
		t.Fatalf("put network metadata: %v", err)
	}

	nsg, _ := m.GetAzureNSGMetadata(ctx, "nsg")
	table, _ := m.GetAzureRouteTableMetadata(ctx, "rt")
	vnet, _ := m.GetAzureVNetMetadata(ctx, "v")

	for name, got := range map[string]string{
		"network watcher":    net.Location,
		"security group":     nsg.Location,
		"route table":        table.Location,
		"virtual network":    vnet.Location,
		"application group":  m.PutAzureApplicationSecurityGroup(ctx, driver.AzureApplicationSecurityGroup{Name: "n"}).Location,
		"network gateway":    m.PutAzureVirtualNetworkGateway(ctx, driver.AzureVirtualNetworkGateway{Name: "n"}).Location,
		"local gateway":      m.PutAzureLocalNetworkGateway(ctx, driver.AzureLocalNetworkGateway{Name: "n"}).Location,
		"gateway connection": m.PutAzureVirtualNetworkGatewayConnection(ctx, driver.AzureVirtualNetworkGatewayConnection{Name: "n"}).Location,
		"private endpoint":   m.PutAzurePrivateEndpoint(ctx, driver.AzurePrivateEndpoint{Name: "n"}).Location,
		"private link":       m.PutAzurePrivateLinkService(ctx, driver.AzurePrivateLinkService{Name: "n"}).Location,
	} {
		if got != "eastus" {
			t.Errorf("%s: location = %q, want eastus", name, got)
		}
	}
}
