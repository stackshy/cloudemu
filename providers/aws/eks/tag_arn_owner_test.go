package eks

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	eksdriver "github.com/stackshy/cloudemu/v2/services/eks/driver"
)

func TestTagResourceRefusesAForeignOrUnknownARN(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	c, err := m.CreateCluster(ctx, eksdriver.ClusterConfig{Name: "c1", RoleArn: "arn:aws:iam::123456789012:role/eks"})
	requireNoError(t, err)

	fields := strings.Split(c.ARN, ":")
	region, account := fields[3], fields[4]

	cases := []struct {
		name, arn, reason string
		code              cerrors.Code
	}{
		{"another account", strings.Replace(c.ARN, account, "999999999999", 1), eksdriver.ReasonNotFound, cerrors.NotFound},
		{"another region", strings.Replace(c.ARN, region, "xx-west-9", 1), eksdriver.ReasonNotFound, cerrors.NotFound},
		{"another service", "arn:aws:s3:::c1", eksdriver.ReasonBadRequest, cerrors.InvalidArgument},
		{"too short", "arn:aws:eks", eksdriver.ReasonBadRequest, cerrors.InvalidArgument},
		{"no resource type", "arn:aws:eks:" + region + ":" + account + ":c1", "", cerrors.NotFound},
		{"cluster with a child", c.ARN + "/extra", "", cerrors.NotFound},
	}

	for _, tc := range cases {
		err := m.TagResource(ctx, tc.arn, map[string]string{"k": "v"})
		if cerrors.GetCode(err) != tc.code || cerrors.ReasonOf(err) != tc.reason {
			t.Errorf("%s: err = %v (reason %q), want %v %q", tc.name, err, cerrors.ReasonOf(err), tc.code, tc.reason)
		}
	}

	tags, err := m.ListResourceTags(ctx, c.ARN)
	requireNoError(t, err)

	if len(tags) != 0 {
		t.Fatalf("tags after refused calls = %v, want none", tags)
	}

	// A bare name stays a cluster for direct Go callers.
	requireNoError(t, m.TagResource(ctx, "c1", map[string]string{"k": "v"}))
}

func TestDescribeResourceUpdateNeedsItsResource(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateCluster(ctx, eksdriver.ClusterConfig{Name: "c1", RoleArn: "arn:aws:iam::123456789012:role/eks"})
	requireNoError(t, err)

	_, err = m.CreateNodegroup(ctx, eksdriver.NodegroupConfig{
		ClusterName: "c1", NodegroupName: "ng", NodeRole: "arn:aws:iam::123456789012:role/node", Subnets: []string{"subnet-1"},
	})
	requireNoError(t, err)

	upd, err := m.UpdateNodegroupConfig(ctx, "c1", "ng", eksdriver.NodegroupConfigUpdate{AddOrUpdateLabels: map[string]string{"k": "v"}})
	requireNoError(t, err)

	if _, err := m.DescribeResourceUpdate(ctx, "c1", "ng", "", upd.ID); err != nil {
		t.Fatalf("with its node group: %v", err)
	}

	for _, tc := range []struct{ nodegroup, addon string }{{"", ""}, {"other", ""}, {"ng", "vpc-cni"}} {
		if _, err := m.DescribeResourceUpdate(ctx, "c1", tc.nodegroup, tc.addon, upd.ID); !cerrors.IsNotFound(err) {
			t.Errorf("nodegroup %q addon %q: err = %v, want NotFound", tc.nodegroup, tc.addon, err)
		}
	}
}
