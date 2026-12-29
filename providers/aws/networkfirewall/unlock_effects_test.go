package networkfirewall

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnlockEffects(t *testing.T) {
	m := newMock()
	policy := seedPolicy(t, m, "p").ARN

	subnets := &lifecycletest.Subnets{Zone: "us-east-1c"}
	subnets.Back = func(ctx context.Context) { _, _ = m.DescribeVpcEndpointAssociation(ctx, "arn:none") }
	m.SetSubnetResolver(subnets)

	var fw *nfdriver.Firewall

	lifecycletest.Returns(t, &subnets.Reentrant, func(ctx context.Context) (err error) {
		fw, err = m.CreateFirewall(ctx, nfdriver.CreateFirewallConfig{
			Name: "fw", PolicyARN: policy, VPCID: "vpc-1a2b", SubnetIDs: []string{"subnet-1"},
		})

		return err
	})
	require.Equal(t, "us-east-1c", fw.SubnetDetails["subnet-1"].AvailabilityZone)

	lifecycletest.Returns(t, &subnets.Reentrant, func(ctx context.Context) error {
		a, err := m.CreateVpcEndpointAssociation(ctx, nfdriver.CreateVPCEndpointAssociationConfig{
			FirewallARN: fw.ARN, VPCID: "vpc-2b", SubnetID: "subnet-9",
		})
		if err == nil {
			assert.Equal(t, "us-east-1c", a.AvailabilityZone)
		}

		return err
	})

	subnets.Zone = "us-east-1d"

	lifecycletest.Returns(t, &subnets.Reentrant, func(ctx context.Context) error {
		_, err := m.AssociateSubnets(ctx, "fw", []nfdriver.SubnetMapping{{SubnetID: "subnet-2"}}, "")
		return err
	})
}
