package vpclattice

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/vpclattice/driver"
)

type reentrantVPCs struct{ lifecycletest.Reentrant }

func (v *reentrantVPCs) DescribeVPCs(ctx context.Context, ids []string) ([]netdriver.VPCInfo, error) {
	v.Called(ctx)

	return []netdriver.VPCInfo{{ID: ids[0]}}, nil
}

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()

	sn, err := m.CreateServiceNetwork(context.Background(), &driver.CreateServiceNetworkInput{Name: "sn"})
	if err != nil {
		t.Fatal(err)
	}

	vpcs := &reentrantVPCs{}
	vpcs.Back = func(ctx context.Context) {
		_, _ = m.CreateServiceNetwork(ctx, &driver.CreateServiceNetworkInput{Name: "other"})
	}
	m.SetNetworking(vpcs)

	lifecycletest.Returns(t, &vpcs.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateSNVpcAssociation(ctx, &driver.CreateSNVpcAssociationInput{ServiceNetworkID: sn.ID, VpcID: "vpc-1"})
		return err
	})
}
