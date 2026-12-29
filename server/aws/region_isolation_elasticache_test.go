package aws_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/smithy-go"
)

const ecRegionEU = "eu-west-1"

func ecErrCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

func ecClusterIDs(t *testing.T, c *awselasticache.Client) []string {
	t.Helper()

	out, err := c.DescribeCacheClusters(context.Background(), &awselasticache.DescribeCacheClustersInput{})
	if err != nil {
		t.Fatalf("DescribeCacheClusters: %v", err)
	}

	ids := make([]string, 0, len(out.CacheClusters))
	for i := range out.CacheClusters {
		ids = append(ids, aws.ToString(out.CacheClusters[i].CacheClusterId))
	}

	return ids
}

func ecSubnet(t *testing.T, url, region string) string {
	t.Helper()

	ctx := context.Background()
	ec2c := awsec2.NewFromConfig(regionCfg(t, url, region))

	vpc, err := ec2c.CreateVpc(ctx, &awsec2.CreateVpcInput{CidrBlock: aws.String("10.0.0.0/16")})
	if err != nil {
		t.Fatalf("%s CreateVpc: %v", region, err)
	}

	sn, err := ec2c.CreateSubnet(ctx, &awsec2.CreateSubnetInput{
		VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.0.1.0/24"),
	})
	if err != nil {
		t.Fatalf("%s CreateSubnet: %v", region, err)
	}

	return aws.ToString(sn.Subnet.SubnetId)
}

func ecCreateShared(t *testing.T, url, region string, c *awselasticache.Client) {
	t.Helper()

	ctx := context.Background()
	subnet := ecSubnet(t, url, region)

	if _, err := c.CreateCacheSubnetGroup(ctx, &awselasticache.CreateCacheSubnetGroupInput{
		CacheSubnetGroupName:        aws.String("shared-sg"),
		CacheSubnetGroupDescription: aws.String("sg"),
		SubnetIds:                   []string{subnet},
	}); err != nil {
		t.Fatalf("%s CreateCacheSubnetGroup: %v", region, err)
	}

	out, err := c.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("shared"), Engine: aws.String("redis"),
		CacheNodeType: aws.String("cache.t3.micro"), NumCacheNodes: aws.Int32(1),
		CacheSubnetGroupName: aws.String("shared-sg"),
	})
	if err != nil {
		t.Fatalf("%s CreateCacheCluster(shared) must succeed per region: %v", region, err)
	}

	if arn := aws.ToString(out.CacheCluster.ARN); !strings.Contains(arn, ":elasticache:"+region+":") {
		t.Errorf("%s cluster ARN %q does not carry its region", region, arn)
	}

	if _, err = c.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("shared-rg"), ReplicationGroupDescription: aws.String("rg"),
		Engine: aws.String("redis"), CacheNodeType: aws.String("cache.t3.micro"),
	}); err != nil {
		t.Fatalf("%s CreateReplicationGroup: %v", region, err)
	}

	if _, err = c.CreateCacheParameterGroup(ctx, &awselasticache.CreateCacheParameterGroupInput{
		CacheParameterGroupName: aws.String("shared-pg"), CacheParameterGroupFamily: aws.String("redis7"),
		Description: aws.String("pg"),
	}); err != nil {
		t.Fatalf("%s CreateCacheParameterGroup: %v", region, err)
	}

	if _, err = c.CreateSnapshot(ctx, &awselasticache.CreateSnapshotInput{
		SnapshotName: aws.String("shared-snap"), CacheClusterId: aws.String("shared"),
	}); err != nil {
		t.Fatalf("%s CreateSnapshot: %v", region, err)
	}
}

// TestWireRegionIsolationElastiCache creates the same ids in two regions and
// checks every ElastiCache resource type stays in the region that made it.
func TestWireRegionIsolationElastiCache(t *testing.T) {
	ts := newRegionServer(t)
	ctx := context.Background()

	east := awselasticache.NewFromConfig(regionCfg(t, ts.URL, regionEast))
	eu := awselasticache.NewFromConfig(regionCfg(t, ts.URL, ecRegionEU))

	ecCreateShared(t, ts.URL, regionEast, east)
	ecCreateShared(t, ts.URL, ecRegionEU, eu)

	if _, err := east.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("east-only"), Engine: aws.String("redis"), NumCacheNodes: aws.Int32(1),
	}); err != nil {
		t.Fatalf("east-only create: %v", err)
	}

	if ids := ecClusterIDs(t, eu); len(ids) != 2 {
		t.Errorf("eu clusters = %v, want [shared shared-rg-001]", ids)
	}

	if ids := ecClusterIDs(t, east); len(ids) != 3 {
		t.Errorf("east clusters = %v, want 3", ids)
	}

	_, err := eu.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{CacheClusterId: aws.String("east-only")})
	if ecErrCode(err) != "CacheClusterNotFound" {
		t.Errorf("eu describe east-only err = %v, want CacheClusterNotFound", err)
	}

	if _, err = eu.AddTagsToResource(ctx, &awselasticache.AddTagsToResourceInput{
		ResourceName: aws.String("arn:aws:elasticache:" + ecRegionEU + ":000000000000:cluster:shared"),
		Tags:         []ectypes.Tag{{Key: aws.String("k"), Value: aws.String("eu")}},
	}); err != nil {
		t.Fatalf("eu AddTagsToResource: %v", err)
	}

	tags, err := east.ListTagsForResource(ctx, &awselasticache.ListTagsForResourceInput{
		ResourceName: aws.String("arn:aws:elasticache:" + regionEast + ":000000000000:cluster:shared"),
	})
	if err != nil || len(tags.TagList) != 0 {
		t.Errorf("east tags = %v (err %v), want none", tags, err)
	}

	if _, err = eu.DeleteCacheCluster(ctx, &awselasticache.DeleteCacheClusterInput{CacheClusterId: aws.String("shared")}); err != nil {
		t.Fatalf("eu DeleteCacheCluster: %v", err)
	}

	if ids := ecClusterIDs(t, eu); len(ids) != 1 {
		t.Errorf("eu clusters after delete = %v, want only the group member", ids)
	}

	if ids := ecClusterIDs(t, east); len(ids) != 3 {
		t.Errorf("east clusters after eu delete = %v, want 3", ids)
	}

	rgs, err := eu.DescribeReplicationGroups(ctx, &awselasticache.DescribeReplicationGroupsInput{})
	if err != nil || len(rgs.ReplicationGroups) != 1 {
		t.Errorf("eu replication groups = %v (err %v), want its own single copy", rgs, err)
	}

	snaps, err := eu.DescribeSnapshots(ctx, &awselasticache.DescribeSnapshotsInput{})
	if err != nil || len(snaps.Snapshots) != 1 {
		t.Errorf("eu snapshots = %v (err %v), want its own single copy", snaps, err)
	}
}
