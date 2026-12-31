package aws

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestAddressAndInterfaceNeedAnExistingInstance(t *testing.T) {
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

	if _, err = p.VPC.AttachNetworkInterface(ctx, "eni-none", "i-none", 1); !cerrors.IsNotFound(err) {
		t.Errorf("AttachNetworkInterface to no instance: %v, want NotFound", err)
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
