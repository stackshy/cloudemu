package ec2_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// TestNetworkInterfaceSecurityGroups: an interface returns its security groups
// with their names, and the group-id filter finds it.
func TestNetworkInterfaceSecurityGroups(t *testing.T) {
	ctx := context.Background()
	c := newRoutingEdgeEC2(t)
	vpcID, subnetID := mkVPCSubnet(t, c)

	group := func(name string) string {
		out, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
			GroupName: aws.String(name), Description: aws.String(name), VpcId: aws.String(vpcID),
		})
		if err != nil {
			t.Fatalf("CreateSecurityGroup(%s): %v", name, err)
		}

		return aws.ToString(out.GroupId)
	}

	web, db := group("web"), group("db")

	created, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{
		SubnetId: aws.String(subnetID), Groups: []string{web},
	})
	if err != nil {
		t.Fatalf("CreateNetworkInterface: %v", err)
	}

	wantGroup := func(step string, got []ec2types.GroupIdentifier, id, name string) {
		t.Helper()

		if len(got) != 1 || aws.ToString(got[0].GroupId) != id || aws.ToString(got[0].GroupName) != name {
			t.Errorf("%s: groups = %+v, want %s (%s)", step, got, id, name)
		}
	}

	wantGroup("create", created.NetworkInterface.Groups, web, "web")

	eniID := created.NetworkInterface.NetworkInterfaceId

	if _, err = c.ModifyNetworkInterfaceAttribute(ctx, &ec2.ModifyNetworkInterfaceAttributeInput{
		NetworkInterfaceId: eniID, Groups: []string{db},
	}); err != nil {
		t.Fatalf("ModifyNetworkInterfaceAttribute: %v", err)
	}

	byGroup := func(id string) []ec2types.NetworkInterface {
		t.Helper()

		out, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{
			Filters: []ec2types.Filter{{Name: aws.String("group-id"), Values: []string{id}}},
		})
		if err != nil {
			t.Fatalf("DescribeNetworkInterfaces: %v", err)
		}

		return out.NetworkInterfaces
	}

	if got := byGroup(web); len(got) != 0 {
		t.Errorf("the interface left %s, but the filter still finds %d", web, len(got))
	}

	got := byGroup(db)
	if len(got) != 1 {
		t.Fatalf("group-id filter found %d interfaces, want 1", len(got))
	}

	wantGroup("describe", got[0].Groups, db, "db")
}
