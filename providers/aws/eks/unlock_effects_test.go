package eks

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	eksdriver "github.com/stackshy/cloudemu/v2/services/eks/driver"
)

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	m.SetK8sAPI(kubernetes.NewAPIServer())

	back := func(ctx context.Context) { _, _ = m.DeleteNodegroup(ctx, "none", "none") }
	mon, subnets := &lifecycletest.Monitoring{}, &lifecycletest.Subnets{Zone: "us-east-1c"}
	mon.Back, subnets.Back = back, back
	m.SetMonitoring(mon)
	m.SetSubnetResolver(subnets)

	cluster := eksdriver.ClusterConfig{
		Name: "c1", RoleArn: "arn:aws:iam::123456789012:role/eks",
		VPCConfig: eksdriver.VPCConfig{SubnetIDs: []string{"subnet-1", "subnet-2"}},
	}
	group := eksdriver.NodegroupConfig{
		ClusterName: "c1", NodegroupName: "ng1", NodeRole: "arn:aws:iam::123456789012:role/node",
		Subnets: []string{"subnet-1"}, ScalingConfig: &eksdriver.NodegroupScalingConfig{MinSize: 1, MaxSize: 3, DesiredSize: 1},
	}

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateCluster(ctx, cluster)
		return err
	})
	lifecycletest.Returns(t, &subnets.Reentrant, func(ctx context.Context) error {
		_, err := m.CreateNodegroup(ctx, group)
		return err
	})
	lifecycletest.Returns(t, &subnets.Reentrant, func(ctx context.Context) error {
		_, err := m.UpdateNodegroupConfig(ctx, "c1", "ng1", eksdriver.NodegroupConfigUpdate{})
		return err
	})

	got, err := m.DescribeCluster(context.Background(), "c1")
	requireNoError(t, err)
	assertEqual(t, "vpc-1", got.VPCConfig.VpcID)
}
