// object_tagging_sdk_test.go: real aws-sdk-go-v2 tests for the create-time
// x-amz-tagging header on PutObject, CopyObject, and CreateMultipartUpload. The
// tag-set supplied at write time must be retrievable via GetObjectTagging.
package s3_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tagMap flattens a GetObjectTagging TagSet into a comparable map.
func tagMap(set []types.Tag) map[string]string {
	out := make(map[string]string, len(set))
	for _, t := range set {
		out[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}

	return out
}

func getObjectTags(t *testing.T, client *s3.Client, bucket, key string) map[string]string {
	t.Helper()

	out, err := client.GetObjectTagging(context.Background(), &s3.GetObjectTaggingInput{
		Bucket: aws.String(bucket), Key: aws.String(key),
	})
	require.NoError(t, err)

	return tagMap(out.TagSet)
}

// TestS3PutObjectTaggingHeader verifies the x-amz-tagging request header on
// PutObject sets the object's tag-set at upload time (previously silently
// dropped, leaving GetObjectTagging empty).
func TestS3PutObjectTaggingHeader(t *testing.T) {
	client := newSuiteS3Client(t)
	ctx := context.Background()

	const bucket = "tagging-put"
	suiteCreateBucket(t, client, bucket)

	_, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:  aws.String(bucket),
		Key:     aws.String("obj.txt"),
		Body:    bytes.NewReader([]byte("hi")),
		Tagging: aws.String("env=prod&team=payments"),
	})
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"env": "prod", "team": "payments"},
		getObjectTags(t, client, bucket, "obj.txt"))
}

// TestS3CopyObjectTaggingReplace verifies x-amz-tagging-directive: REPLACE takes
// the destination tag-set from the request's x-amz-tagging header instead of the
// source object's tags.
func TestS3CopyObjectTaggingReplace(t *testing.T) {
	client := newSuiteS3Client(t)
	ctx := context.Background()

	const bucket = "tagging-copy"
	suiteCreateBucket(t, client, bucket)

	_, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:  aws.String(bucket),
		Key:     aws.String("src.txt"),
		Body:    bytes.NewReader([]byte("body")),
		Tagging: aws.String("origin=src"),
	})
	require.NoError(t, err)

	_, err = client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:           aws.String(bucket),
		Key:              aws.String("dst.txt"),
		CopySource:       aws.String(bucket + "/src.txt"),
		TaggingDirective: types.TaggingDirectiveReplace,
		Tagging:          aws.String("origin=dst&stage=copied"),
	})
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"origin": "dst", "stage": "copied"},
		getObjectTags(t, client, bucket, "dst.txt"), "REPLACE takes the request tag-set")
}

// TestS3CreateMultipartUploadTaggingHeader verifies the x-amz-tagging header on
// CreateMultipartUpload carries through to the completed object's tag-set.
func TestS3CreateMultipartUploadTaggingHeader(t *testing.T) {
	client := newSuiteS3Client(t)
	ctx := context.Background()

	const bucket = "tagging-mpu"
	suiteCreateBucket(t, client, bucket)

	create, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:  aws.String(bucket),
		Key:     aws.String("big.bin"),
		Tagging: aws.String("kind=archive"),
	})
	require.NoError(t, err)

	part := make([]byte, 5<<20) // one 5 MiB part
	up, err := client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(bucket), Key: aws.String("big.bin"),
		UploadId: create.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewReader(part),
	})
	require.NoError(t, err)

	_, err = client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String("big.bin"), UploadId: create.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: []types.CompletedPart{{ETag: up.ETag, PartNumber: aws.Int32(1)}},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"kind": "archive"},
		getObjectTags(t, client, bucket, "big.bin"))
}

// TestS3ObjectVersionTagging: the tagging calls act on the version they name,
// and a delete marker has no tags.
func TestS3ObjectVersionTagging(t *testing.T) {
	client := newSuiteS3Client(t)
	ctx := t.Context()
	bucket, key := aws.String("tagging-versions"), aws.String("k")

	suiteCreateBucket(t, client, *bucket)

	_, err := client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket: bucket, VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled},
	})
	require.NoError(t, err)

	put := func(tags string) *string {
		out, perr := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: bucket, Key: key, Body: bytes.NewReader([]byte(tags)), Tagging: aws.String(tags),
		})
		require.NoError(t, perr)

		return out.VersionId
	}
	get := func(id *string) map[string]string {
		out, gerr := client.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: bucket, Key: key, VersionId: id})
		require.NoError(t, gerr)
		assert.Equal(t, aws.ToString(id), aws.ToString(out.VersionId))

		return tagMap(out.TagSet)
	}

	first, second := put("n=one"), put("n=two")
	assert.Equal(t, map[string]string{"n": "one"}, get(first))
	assert.Equal(t, map[string]string{"n": "two"}, get(second))

	_, err = client.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{
		Bucket: bucket, Key: key, VersionId: first,
		Tagging: &types.Tagging{TagSet: []types.Tag{{Key: aws.String("n"), Value: aws.String("old")}}},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"n": "old"}, get(first))
	assert.Equal(t, map[string]string{"n": "two"}, get(nil))

	_, err = client.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{Bucket: bucket, Key: key, VersionId: first})
	require.NoError(t, err)
	assert.Empty(t, get(first))

	del, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: bucket, Key: key})
	require.NoError(t, err)

	_, err = client.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: bucket, Key: key, VersionId: del.VersionId})
	require.ErrorContains(t, err, "MethodNotAllowed")
}
