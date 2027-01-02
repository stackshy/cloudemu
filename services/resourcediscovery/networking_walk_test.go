package resourcediscovery

import (
	"context"
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/vpc"
	azurevnet "github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Discovery is what a sweep for orphaned infrastructure walks. An elastic IP
// that never appears keeps costing money, and an interface that never appears
// keeps blocking the VPC delete nobody can explain.
func TestWalkNetworkingIncludesAddressesAndInterfaces(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()
	vpcMock := vpc.New(opts)

	v, err := vpcMock.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatalf("CreateVPC: %v", err)
	}

	sub, err := vpcMock.CreateSubnet(ctx, netdriver.SubnetConfig{
		VPCID: v.ID, CIDRBlock: "10.0.1.0/24",
	})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}

	if _, err := vpcMock.AllocateAddress(ctx, netdriver.ElasticIPConfig{}); err != nil {
		t.Fatalf("AllocateAddress: %v", err)
	}

	// A NAT gateway holds an interface for as long as it lives. A private one
	// needs no Elastic IP, leaving the allocated EIP above standalone for the walk.
	if _, err := vpcMock.CreateNATGateway(ctx,
		netdriver.NATGatewayConfig{SubnetID: sub.ID, ConnectivityType: "private"}); err != nil {
		t.Fatalf("CreateNATGateway: %v", err)
	}

	eng := New(ProviderAWS, "123456789012", "us-east-1", &Drivers{Networking: vpcMock})

	got, err := eng.walkNetworking(ctx)
	if err != nil {
		t.Fatalf("walkNetworking: %v", err)
	}

	seen := map[string]int{}
	for _, r := range got {
		seen[r.Type]++
	}

	for _, want := range []string{TypeVPC, TypeSubnet, TypeElasticIP, TypeNetworkIface} {
		if seen[want] == 0 {
			t.Errorf("%s missing from discovery: %+v", want, seen)
		}
	}
}

// A driver that models interfaces and then fails to list them has a real
// problem. Reporting a complete inventory that silently omits whatever could
// not be read is worse than reporting the failure.
func TestWalkNetworkingPropagatesInterfaceErrors(t *testing.T) {
	eng := New(ProviderAWS, "123456789012", "us-east-1", &Drivers{
		Networking: failingInterfaces{Networking: vpc.New(config.NewOptions())},
	})

	if _, err := eng.walkNetworking(context.Background()); err == nil {
		t.Error("a failing interface listing should surface, not be swallowed")
	}
}

type failingInterfaces struct {
	netdriver.Networking
}

func (failingInterfaces) DescribeNetworkInterfaces(
	_ context.Context, _ []string,
) ([]netdriver.NetworkInterface, error) {
	return nil, errListFailed
}

func (failingInterfaces) DetachNetworkInterface(_ context.Context, _ string, _ bool) error {
	return nil
}

func (failingInterfaces) DeleteNetworkInterface(_ context.Context, _ string) error { return nil }

var errListFailed = errors.New("listing interfaces failed")

func TestWalkNetworkingSkipsAzureSyntheticVNetAnchor(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()

	azNet := azurevnet.New(opts)

	anchor, err := azNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
		Tags:      map[string]string{"cloudemu:azureSyntheticVNetAnchor": "true"},
	})
	if err != nil {
		t.Fatalf("CreateVPC anchor: %v", err)
	}

	if _, err := azNet.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{
		Name:  "n1",
		VPCID: anchor.ID,
		Tags:  map[string]string{"cloudemu:azureNSGName": "n1", "cloudemu:azureNSGResourceGroup": "rg1"},
	}); err != nil {
		t.Fatalf("CreateSecurityGroup: %v", err)
	}

	if _, err := azNet.CreateRouteTable(ctx, netdriver.RouteTableConfig{
		VPCID: anchor.ID,
		Tags:  map[string]string{"cloudemu:azureRouteTableName": "rt1", "cloudemu:azureRouteTableResourceGroup": "rg1"},
	}); err != nil {
		t.Fatalf("CreateRouteTable: %v", err)
	}

	if _, err := azNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.1.0.0/16",
		Tags:      map[string]string{"cloudemu:azureNetName": "real-vnet", "cloudemu:azureVNetResourceGroup": "rg1"},
	}); err != nil {
		t.Fatalf("CreateVPC real: %v", err)
	}

	azEng := New(ProviderAzure, "sub-1", "eastus", &Drivers{Networking: azNet})

	got, err := azEng.walkNetworking(ctx)
	if err != nil {
		t.Fatalf("walkNetworking azure: %v", err)
	}

	var vnetIDs []string
	var hasNSG, hasRT bool

	for _, r := range got {
		switch r.Type {
		case TypeVPC:
			vnetIDs = append(vnetIDs, r.ID)
		case TypeSecurityGroup:
			if r.ID == "n1" {
				hasNSG = true
			}
		case TypeRouteTable:
			if r.ID == "rt1" {
				hasRT = true
			}
		}
	}

	if len(vnetIDs) != 1 || vnetIDs[0] != "real-vnet" {
		t.Fatalf("azure discovered VNets = %v, want [real-vnet]", vnetIDs)
	}

	if !hasNSG {
		t.Fatal("expected NSG n1 in azure discovered networking resources")
	}

	if !hasRT {
		t.Fatal("expected route table rt1 in azure discovered networking resources")
	}
}

func TestWalkNetworkingAWSKeepsAzureAnchorTag(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()

	awsNet := vpc.New(opts)
	tagged, err := awsNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16",
		Tags:      map[string]string{"cloudemu:azureSyntheticVNetAnchor": "true"},
	})
	if err != nil {
		t.Fatalf("CreateVPC aws: %v", err)
	}

	awsEng := New(ProviderAWS, "123456789012", "us-east-1", &Drivers{Networking: awsNet})

	awsGot, err := awsEng.walkNetworking(ctx)
	if err != nil {
		t.Fatalf("walkNetworking aws: %v", err)
	}

	for _, r := range awsGot {
		if r.Type == TypeVPC && r.ID == tagged.ID {
			return
		}
	}

	t.Fatalf("expected AWS VPC %q to remain in discovered VPCs", tagged.ID)
}
