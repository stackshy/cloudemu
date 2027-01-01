package elasticache_test

import (
	"context"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
)

// TestSDKReplicationGroupSecurityGroups checks the security groups named on a
// replication group are validated, reported by every member cluster as active,
// and replaced by ModifyReplicationGroup, as Terraform needs to plan clean.
func TestSDKReplicationGroupSecurityGroups(t *testing.T) {
	client, cloud := newSDKClientAndCloud(t)
	ctx := context.Background()

	vpc := mustVPC(t, cloud)
	sgA, sgB := mustSecurityGroup(t, cloud, vpc, "rg-a"), mustSecurityGroup(t, cloud, vpc, "rg-b")

	_, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("bad"), ReplicationGroupDescription: aws.String("x"),
		SecurityGroupIds: []string{"sg-doesnotexist"},
	})
	requireCode(t, err, "InvalidParameterValue")

	if _, err = client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("x"),
		NumCacheClusters: aws.Int32(2), SecurityGroupIds: []string{sgA},
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	// The rejected create left nothing behind.
	if _, err = client.DescribeReplicationGroups(ctx, &awselasticache.DescribeReplicationGroupsInput{
		ReplicationGroupId: aws.String("bad"),
	}); err == nil {
		t.Error("rejected create left a replication group")
	}

	check := func(want ...string) {
		t.Helper()

		for _, member := range []string{"rg1-001", "rg1-002"} {
			if got := sgIDs(describeCluster(t, client, member)); !slices.Equal(got, want) {
				t.Errorf("%s SecurityGroups = %v, want %v", member, got, want)
			}
		}
	}

	check(sgA)

	if _, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), SecurityGroupIds: []string{sgB},
	}); err != nil {
		t.Fatalf("ModifyReplicationGroup: %v", err)
	}

	check(sgB)

	_, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), SecurityGroupIds: []string{"sg-doesnotexist"},
	})
	requireCode(t, err, "InvalidParameterValue")
	check(sgB)

	testInvalidSGAppliesNothing(t, client)

	// A modify that names no security groups leaves them alone.
	if _, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("y"),
	}); err != nil {
		t.Fatalf("ModifyReplicationGroup: %v", err)
	}

	check(sgB)
}

// testInvalidSGAppliesNothing checks a modify naming an unknown security group is
// rejected whole: the parameter group, snapshot settings and description stay put.
func testInvalidSGAppliesNothing(t *testing.T, client *awselasticache.Client) {
	t.Helper()

	ctx := context.Background()

	createRedis7ParamGroup(t, client, "pg-other")

	_, err := client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), SecurityGroupIds: []string{"sg-doesnotexist"},
		CacheParameterGroupName: aws.String("pg-other"), SnapshotRetentionLimit: aws.Int32(7),
		ReplicationGroupDescription: aws.String("changed"),
	})
	requireCode(t, err, "InvalidParameterValue")

	out, err := client.DescribeReplicationGroups(ctx, &awselasticache.DescribeReplicationGroupsInput{
		ReplicationGroupId: aws.String("rg1"),
	})
	if err != nil || len(out.ReplicationGroups) != 1 {
		t.Fatalf("DescribeReplicationGroups = %+v, %v", out, err)
	}

	rg := out.ReplicationGroups[0]
	if aws.ToString(rg.Description) != "x" || aws.ToInt32(rg.SnapshotRetentionLimit) != 0 {
		t.Errorf("rejected modify changed the group: desc=%q retention=%d",
			aws.ToString(rg.Description), aws.ToInt32(rg.SnapshotRetentionLimit))
	}

	c := describeCluster(t, client, "rg1-001").CacheClusters[0]
	if c.CacheParameterGroup != nil && aws.ToString(c.CacheParameterGroup.CacheParameterGroupName) == "pg-other" {
		t.Error("rejected modify changed the parameter group")
	}
}
