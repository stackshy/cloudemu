package s3_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// TestSDKGetDeleteMarkerVersion verifies that a version-addressed GET/HEAD of a
// delete marker returns 405 MethodNotAllowed with x-amz-delete-marker: true,
// not 404, because a delete marker has no retrievable content.
func TestSDKGetDeleteMarkerVersion(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "dmb")

	if _, err := client.PutBucketVersioning(ctx, &awss3.PutBucketVersioningInput{
		Bucket:                  aws.String("dmb"),
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled},
	}); err != nil {
		t.Fatalf("PutBucketVersioning: %v", err)
	}

	if _, err := client.PutObject(ctx, &awss3.PutObjectInput{
		Bucket: aws.String("dmb"), Key: aws.String("k"), Body: bytes.NewReader([]byte("v1")),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	del, err := client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: aws.String("dmb"), Key: aws.String("k")})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}

	markerID := aws.ToString(del.VersionId)
	if markerID == "" || !aws.ToBool(del.DeleteMarker) {
		t.Fatalf("DeleteObject did not report a delete marker: id=%q marker=%v", markerID, aws.ToBool(del.DeleteMarker))
	}

	_, err = client.GetObject(ctx, &awss3.GetObjectInput{
		Bucket: aws.String("dmb"), Key: aws.String("k"), VersionId: aws.String(markerID),
	})

	var re *awshttp.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("GetObject(delete-marker version) error = %T %v, want *awshttp.ResponseError", err, err)
	}

	if re.HTTPStatusCode() != 405 {
		t.Fatalf("GetObject(delete-marker version) status = %d, want 405", re.HTTPStatusCode())
	}

	if re.Response.Header.Get("x-amz-delete-marker") != "true" {
		t.Fatalf("missing x-amz-delete-marker: true header; got %q", re.Response.Header.Get("x-amz-delete-marker"))
	}

	// S3 documents the delete marker's Last-Modified timestamp as part of the 405
	// response for a version-addressed GET of a delete marker.
	if re.Response.Header.Get("Last-Modified") == "" {
		t.Fatalf("missing Last-Modified header on delete-marker 405 response")
	}

	// HEAD of the same delete-marker version is likewise a 405.
	_, err = client.HeadObject(ctx, &awss3.HeadObjectInput{
		Bucket: aws.String("dmb"), Key: aws.String("k"), VersionId: aws.String(markerID),
	})

	if !errors.As(err, &re) || re.HTTPStatusCode() != 405 {
		t.Fatalf("HeadObject(delete-marker version) = %v, want 405", err)
	}
}

// TestSDKGetHeadCurrentDeleteMarker verifies a plain GET/HEAD (no version id)
// of a key whose current version is a delete marker answers 404 NoSuchKey with
// x-amz-delete-marker: true and the marker's x-amz-version-id.
func TestSDKGetHeadCurrentDeleteMarker(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "dmcur")

	if _, err := client.PutBucketVersioning(ctx, &awss3.PutBucketVersioningInput{
		Bucket:                  aws.String("dmcur"),
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled},
	}); err != nil {
		t.Fatalf("PutBucketVersioning: %v", err)
	}

	if _, err := client.PutObject(ctx, &awss3.PutObjectInput{
		Bucket: aws.String("dmcur"), Key: aws.String("k"), Body: bytes.NewReader([]byte("v1")),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	del, err := client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: aws.String("dmcur"), Key: aws.String("k")})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}

	markerID := aws.ToString(del.VersionId)

	_, getErr := client.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("dmcur"), Key: aws.String("k")})
	requireAPIError(t, getErr, 404, "NoSuchKey")

	_, headErr := client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: aws.String("dmcur"), Key: aws.String("k")})

	for name, err := range map[string]error{"GetObject": getErr, "HeadObject": headErr} {
		var re *awshttp.ResponseError
		if !errors.As(err, &re) || re.HTTPStatusCode() != 404 {
			t.Fatalf("%s = %v, want 404", name, err)
		}

		if got := re.Response.Header.Get("x-amz-delete-marker"); got != "true" {
			t.Fatalf("%s x-amz-delete-marker = %q, want true", name, got)
		}

		if got := re.Response.Header.Get("x-amz-version-id"); got != markerID {
			t.Fatalf("%s x-amz-version-id = %q, want marker %q", name, got, markerID)
		}
	}
}
