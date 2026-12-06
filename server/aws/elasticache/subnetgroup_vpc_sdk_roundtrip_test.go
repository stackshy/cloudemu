package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"

	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func mustVPC(t *testing.T, cloud *awsprovider.Provider) string {
	t.Helper()

	vpc, err := cloud.VPC.CreateVPC(context.Background(), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatalf("CreateVPC: %v", err)
	}

	return vpc.ID
}

func mustSubnet(t *testing.T, cloud *awsprovider.Provider, vpcID, cidr string) string {
	t.Helper()

	sn, err := cloud.VPC.CreateSubnet(context.Background(), netdriver.SubnetConfig{
		VPCID: vpcID, CIDRBlock: cidr, AvailabilityZone: "us-east-1a",
	})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}

	return sn.ID
}

// TestSDKCacheSubnetGroupSubnetChecks checks create and modify reject unknown
// subnets and subnets from more than one VPC with InvalidSubnet, and that a
// valid modify replaces the subnets and description and reports the VPC.
func TestSDKCacheSubnetGroupSubnetChecks(t *testing.T) {
	client, cloud := newSDKClientAndCloud(t)
	ctx := context.Background()

	vpcA, vpcB := mustVPC(t, cloud), mustVPC(t, cloud)
	a1, a2 := mustSubnet(t, cloud, vpcA, "10.0.1.0/24"), mustSubnet(t, cloud, vpcA, "10.0.2.0/24")
	b1 := mustSubnet(t, cloud, vpcB, "10.0.1.0/24")

	create := func(subnets ...string) error {
		_, err := client.CreateCacheSubnetGroup(ctx, &awselasticache.CreateCacheSubnetGroupInput{
			CacheSubnetGroupName: aws.String("sg"), CacheSubnetGroupDescription: aws.String("first"), SubnetIds: subnets,
		})

		return err
	}

	requireCode(t, create("subnet-doesnotexist"), "InvalidSubnet")
	requireCode(t, create(a1, b1), "InvalidSubnet")

	if err := create(a1); err != nil {
		t.Fatalf("CreateCacheSubnetGroup: %v", err)
	}

	modify := func(desc string, subnets ...string) (*awselasticache.ModifyCacheSubnetGroupOutput, error) {
		in := &awselasticache.ModifyCacheSubnetGroupInput{CacheSubnetGroupName: aws.String("sg"), SubnetIds: subnets}
		if desc != "" {
			in.CacheSubnetGroupDescription = aws.String(desc)
		}

		return client.ModifyCacheSubnetGroup(ctx, in)
	}

	_, err := modify("", a1, b1)
	requireCode(t, err, "InvalidSubnet")

	_, err = modify("", "subnet-doesnotexist")
	requireCode(t, err, "InvalidSubnet")

	out, err := modify("second", a1, a2)
	if err != nil {
		t.Fatalf("ModifyCacheSubnetGroup: %v", err)
	}

	sg := out.CacheSubnetGroup
	if aws.ToString(sg.VpcId) != vpcA || aws.ToString(sg.CacheSubnetGroupDescription) != "second" || len(sg.Subnets) != 2 {
		t.Fatalf("modified group = %+v", sg)
	}

	// A description-only modify keeps the subnets.
	if out, err = modify("third"); err != nil || len(out.CacheSubnetGroup.Subnets) != 2 {
		t.Fatalf("ModifyCacheSubnetGroup (description only) = %+v, %v", out, err)
	}

	_, err = client.ModifyCacheSubnetGroup(ctx, &awselasticache.ModifyCacheSubnetGroupInput{
		CacheSubnetGroupName: aws.String("nope"), SubnetIds: []string{a1},
	})
	requireCode(t, err, "CacheSubnetGroupNotFoundFault")

	// A missing group is reported ahead of a bad subnet.
	_, err = client.ModifyCacheSubnetGroup(ctx, &awselasticache.ModifyCacheSubnetGroupInput{
		CacheSubnetGroupName: aws.String("nope"), SubnetIds: []string{"subnet-doesnotexist"},
	})
	requireCode(t, err, "CacheSubnetGroupNotFoundFault")
}
