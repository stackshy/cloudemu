package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
)

// TestSDKCacheClusterReportsSubnetGroup checks DescribeCacheClusters reports
// CacheSubnetGroupName for a standalone cluster and for a replication group's
// member, where Terraform reads a replication group's subnet_group_name.
func TestSDKCacheClusterReportsSubnetGroup(t *testing.T) {
	client, cloud := newSDKClientAndCloud(t)
	ctx := context.Background()

	if _, err := client.CreateCacheSubnetGroup(ctx, &awselasticache.CreateCacheSubnetGroupInput{
		CacheSubnetGroupName: aws.String("sg"), CacheSubnetGroupDescription: aws.String("x"),
		SubnetIds: []string{mustSubnet(t, cloud, mustVPC(t, cloud), "10.0.1.0/24")},
	}); err != nil {
		t.Fatalf("CreateCacheSubnetGroup: %v", err)
	}

	if _, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("c1"), Engine: aws.String("redis"), CacheNodeType: aws.String("cache.t3.micro"),
		NumCacheNodes: aws.Int32(1), CacheSubnetGroupName: aws.String("sg"),
	}); err != nil {
		t.Fatalf("CreateCacheCluster: %v", err)
	}

	if _, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("x"),
		CacheSubnetGroupName: aws.String("sg"),
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	for _, id := range []string{"c1", "rg1-001"} {
		out, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{CacheClusterId: aws.String(id)})
		if err != nil || len(out.CacheClusters) != 1 {
			t.Fatalf("DescribeCacheClusters(%s) = %+v, %v", id, out, err)
		}

		if got := aws.ToString(out.CacheClusters[0].CacheSubnetGroupName); got != "sg" {
			t.Fatalf("%s CacheSubnetGroupName = %q, want sg", id, got)
		}
	}
}
