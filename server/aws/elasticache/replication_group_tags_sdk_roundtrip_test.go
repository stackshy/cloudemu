package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
)

// TestSDKReplicationGroupCreateTags checks the tags given on
// CreateReplicationGroup are returned by ListTagsForResource.
func TestSDKReplicationGroupCreateTags(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	out, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("tagged"), ReplicationGroupDescription: aws.String("x"),
		Tags: []ectypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	tags, err := client.ListTagsForResource(ctx, &awselasticache.ListTagsForResourceInput{ResourceName: out.ReplicationGroup.ARN})
	if err != nil || len(tags.TagList) != 1 || aws.ToString(tags.TagList[0].Value) != "prod" {
		t.Fatalf("ListTagsForResource = %+v, %v; want env=prod", tags, err)
	}
}
