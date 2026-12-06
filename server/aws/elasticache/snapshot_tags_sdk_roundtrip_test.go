package elasticache_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
)

func snapshotTags(t *testing.T, c *awselasticache.Client, arn string) map[string]string {
	t.Helper()

	out, err := c.ListTagsForResource(context.Background(), &awselasticache.ListTagsForResourceInput{ResourceName: aws.String(arn)})
	if err != nil {
		t.Fatalf("ListTagsForResource(%s): %v", arn, err)
	}

	got := map[string]string{}
	for _, tag := range out.TagList {
		got[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}

	return got
}

// TestSDKSnapshotTags checks snapshot ARNs take create-time tags and the tag
// operations, that a copy carries only its own tags, and that a snapshot
// re-created under a deleted one's name starts untagged.
func TestSDKSnapshotTags(t *testing.T) {
	ctx := context.Background()
	c := newSnapshotClient(t)

	mustCreateCluster(t, c, "src")

	snap, err := c.CreateSnapshot(ctx, &awselasticache.CreateSnapshotInput{
		CacheClusterId: aws.String("src"), SnapshotName: aws.String("Snap1"),
		Tags: []ectypes.Tag{{Key: aws.String("env"), Value: aws.String("dev")}},
	})
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	arn := aws.ToString(snap.Snapshot.ARN)

	// The name in a snapshot ARN is case-insensitive, like the snapshot name.
	mixed := strings.Replace(arn, ":snapshot:snap1", ":snapshot:Snap1", 1)
	if got := snapshotTags(t, c, mixed); !reflect.DeepEqual(got, map[string]string{"env": "dev"}) {
		t.Fatalf("tags via mixed-case ARN = %v", got)
	}

	if got := snapshotTags(t, c, arn); !reflect.DeepEqual(got, map[string]string{"env": "dev"}) {
		t.Fatalf("create-time tags = %v", got)
	}

	if _, err = c.AddTagsToResource(ctx, &awselasticache.AddTagsToResourceInput{
		ResourceName: aws.String(mixed), Tags: []ectypes.Tag{{Key: aws.String("team"), Value: aws.String("core")}},
	}); err != nil {
		t.Fatalf("AddTagsToResource: %v", err)
	}

	if _, err = c.RemoveTagsFromResource(ctx, &awselasticache.RemoveTagsFromResourceInput{
		ResourceName: aws.String(arn), TagKeys: []string{"env"},
	}); err != nil {
		t.Fatalf("RemoveTagsFromResource: %v", err)
	}

	if got := snapshotTags(t, c, arn); !reflect.DeepEqual(got, map[string]string{"team": "core"}) {
		t.Fatalf("tags after add/remove = %v", got)
	}

	cp, err := c.CopySnapshot(ctx, &awselasticache.CopySnapshotInput{
		SourceSnapshotName: aws.String("snap1"), TargetSnapshotName: aws.String("snap2"),
		Tags: []ectypes.Tag{{Key: aws.String("copy"), Value: aws.String("yes")}},
	})
	if err != nil {
		t.Fatalf("CopySnapshot: %v", err)
	}

	if got := snapshotTags(t, c, aws.ToString(cp.Snapshot.ARN)); !reflect.DeepEqual(got, map[string]string{"copy": "yes"}) {
		t.Fatalf("copy tags = %v", got)
	}

	if _, err = c.DeleteSnapshot(ctx, &awselasticache.DeleteSnapshotInput{SnapshotName: aws.String("snap1")}); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}

	_, err = c.ListTagsForResource(ctx, &awselasticache.ListTagsForResourceInput{ResourceName: aws.String(arn)})
	requireCode(t, err, "SnapshotNotFoundFault")

	if _, err = c.CreateSnapshot(ctx, &awselasticache.CreateSnapshotInput{
		CacheClusterId: aws.String("src"), SnapshotName: aws.String("snap1"),
	}); err != nil {
		t.Fatalf("CreateSnapshot (again): %v", err)
	}

	if got := snapshotTags(t, c, arn); len(got) != 0 {
		t.Fatalf("re-created snapshot tags = %v, want none", got)
	}
}
