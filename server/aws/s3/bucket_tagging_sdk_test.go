// bucket_tagging_sdk_test.go: real aws-sdk-go-v2 tests for PutBucketTagging
// tag-set validation (duplicate keys and the reserved aws: prefix).
package s3_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestSDKPutBucketTaggingValidation(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "bktags")

	putTags := func(set []types.Tag) error {
		_, err := client.PutBucketTagging(ctx, &awss3.PutBucketTaggingInput{
			Bucket: aws.String("bktags"), Tagging: &types.Tagging{TagSet: set},
		})

		return err
	}

	// Duplicate keys are rejected, as on PutObjectTagging.
	requireAPIError(t, putTags([]types.Tag{
		{Key: aws.String("dup"), Value: aws.String("a")}, {Key: aws.String("dup"), Value: aws.String("b")},
	}), 400, "InvalidTag")

	// The aws: prefix is reserved for system tags, with PutBucketTagging's
	// own wording (not the CreateBucket one).
	err := putTags([]types.Tag{{Key: aws.String("aws:x"), Value: aws.String("v")}})
	requireAPIError(t, err, 400, "InvalidTag")

	if !strings.Contains(err.Error(), "System tags cannot be added/updated by requester") {
		t.Fatalf("aws: key error = %v, want the system-tags message", err)
	}

	// A valid set still applies.
	if err := putTags([]types.Tag{{Key: aws.String("env"), Value: aws.String("dev")}}); err != nil {
		t.Fatalf("PutBucketTagging with valid tags: %v", err)
	}

	out, err := client.GetBucketTagging(ctx, &awss3.GetBucketTaggingInput{Bucket: aws.String("bktags")})
	if err != nil {
		t.Fatalf("GetBucketTagging: %v", err)
	}

	if len(out.TagSet) != 1 || aws.ToString(out.TagSet[0].Key) != "env" {
		t.Fatalf("tag set = %+v, want single env tag", out.TagSet)
	}
}
