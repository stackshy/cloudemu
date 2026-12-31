package ec2_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// TestFilterWildcards: * and ? in a filter value work on attributes and tags,
// for networking resources and for instances.
func TestFilterWildcards(t *testing.T) {
	ctx := context.Background()
	c := newRoutingEdgeEC2(t)
	vpcID, _ := mkVPCSubnet(t, c)

	tag := func(rt ec2types.ResourceType, value string) []ec2types.TagSpecification {
		return []ec2types.TagSpecification{{
			ResourceType: rt, Tags: []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String(value)}},
		}}
	}

	for _, name := range []string{"terraform-1", "terraform-22", "other"} {
		if _, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
			GroupName: aws.String(name), Description: aws.String("test"), VpcId: aws.String(vpcID),
			TagSpecifications: tag(ec2types.ResourceTypeSecurityGroup, name),
		}); err != nil {
			t.Fatalf("CreateSecurityGroup: %v", err)
		}
	}

	if _, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-1"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		TagSpecifications: tag(ec2types.ResourceTypeInstance, "web-1"),
	}); err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	for _, tc := range []struct {
		name, value       string
		groups, instances int
	}{
		{"group-name", "terraform-*", 2, -1},
		{"group-name", "terraform-?", 1, -1},
		{"group-name", `terraform-\*`, 0, -1},
		{"tag:Name", "*-1", 1, 1},
		{"tag:Nothing", "*", 0, 0},
		{"instance-type", "t3.*", -1, 1},
		{"instance-type", "m5.*", -1, 0},
	} {
		filters := []ec2types.Filter{{Name: aws.String(tc.name), Values: []string{tc.value}}}

		if tc.groups >= 0 {
			out, err := c.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{Filters: filters})
			if err != nil || len(out.SecurityGroups) != tc.groups {
				t.Errorf("%s=%s: %d groups, %v, want %d", tc.name, tc.value, len(out.SecurityGroups), err, tc.groups)
			}
		}

		if tc.instances >= 0 {
			out, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: filters})
			if err != nil || len(out.Reservations) != tc.instances {
				t.Errorf("%s=%s: %d reservations, %v, want %d", tc.name, tc.value, len(out.Reservations), err, tc.instances)
			}
		}
	}
}
