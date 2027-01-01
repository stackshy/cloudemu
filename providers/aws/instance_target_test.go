package aws

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestInstanceTarget(t *testing.T) {
	ctx := context.Background()
	p := New()

	t.Cleanup(func() { _ = p.Close() })

	eip, err := p.VPC.AllocateAddress(ctx, netdriver.ElasticIPConfig{})
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.VPC.AssociateAddress(ctx, eip.AllocationID, netdriver.AssociateAddressInput{InstanceID: "i-none"})
	if !cerrors.IsNotFound(err) {
		t.Errorf("AssociateAddress to no instance: %v, want NotFound", err)
	}

	vpc, err := p.VPC.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	subnet, err := p.VPC.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: "10.0.1.0/24"})
	if err != nil {
		t.Fatal(err)
	}

	eni, err := p.VPC.CreateNetworkInterface(ctx, subnet.ID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// The interface exists, so only the missing instance can refuse the call.
	if _, err = p.VPC.AttachNetworkInterface(ctx, eni.ID, "i-none", 1); !cerrors.IsNotFound(err) {
		t.Errorf("AttachNetworkInterface to no instance: %v, want NotFound", err)
	}

	if got, err := p.VPC.DescribeNetworkInterfaces(ctx, []string{eni.ID}); err != nil || len(got) != 1 || got[0].Status != "available" {
		t.Errorf("the interface after the refusal: %+v, %v, want it available", got, err)
	}

	insts, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t2.micro"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.VPC.AssociateAddress(ctx, eip.AllocationID, netdriver.AssociateAddressInput{InstanceID: insts[0].ID})
	if err != nil {
		t.Errorf("AssociateAddress: %v", err)
	}
}
