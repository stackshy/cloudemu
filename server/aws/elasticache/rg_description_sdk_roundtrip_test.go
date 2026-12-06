package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
)

// TestSDKModifyReplicationGroupDescription checks ModifyReplicationGroup
// stores ReplicationGroupDescription, echoes it, and leaves it unchanged when
// the request is rejected.
func TestSDKModifyReplicationGroupDescription(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("first"),
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	out, err := client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("second"),
	})
	if err != nil {
		t.Fatalf("ModifyReplicationGroup: %v", err)
	}

	if got := aws.ToString(out.ReplicationGroup.Description); got != "second" {
		t.Fatalf("ModifyReplicationGroup description = %q, want second", got)
	}

	requireRGDescription(t, client, "rg1", "second")

	// A modify that omits the description keeps the current one.
	if _, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ApplyImmediately: aws.Bool(true),
	}); err != nil {
		t.Fatalf("ModifyReplicationGroup (no description): %v", err)
	}

	requireRGDescription(t, client, "rg1", "second")

	_, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("third"),
		CacheParameterGroupName: aws.String("nope"),
	})
	requireCode(t, err, "CacheParameterGroupNotFound")

	requireRGDescription(t, client, "rg1", "second")

	_, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("nope"), ReplicationGroupDescription: aws.String("x"),
	})
	requireCode(t, err, "ReplicationGroupNotFoundFault")
}

func requireRGDescription(t *testing.T, client *awselasticache.Client, id, want string) {
	t.Helper()

	out, err := client.DescribeReplicationGroups(context.Background(), &awselasticache.DescribeReplicationGroupsInput{
		ReplicationGroupId: aws.String(id),
	})
	if err != nil || len(out.ReplicationGroups) != 1 {
		t.Fatalf("DescribeReplicationGroups %s = %+v, %v", id, out, err)
	}

	if got := aws.ToString(out.ReplicationGroups[0].Description); got != want {
		t.Fatalf("%s description = %q, want %q", id, got, want)
	}
}
