package s3_test

import (
	"bytes"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/require"
)

// TestS3CompleteMultipartPartOrder: S3 refuses a part list that is not in
// ascending order.
func TestS3CompleteMultipartPartOrder(t *testing.T) {
	client := newSuiteS3Client(t)
	ctx := t.Context()
	bucket, key := aws.String("part-order"), aws.String("k")

	suiteCreateBucket(t, client, *bucket)

	up, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: bucket, Key: key})
	require.NoError(t, err)

	var parts []types.CompletedPart

	for n := int32(1); n <= 2; n++ {
		out, perr := client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: bucket, Key: key, UploadId: up.UploadId, PartNumber: aws.Int32(n), Body: bytes.NewReader([]byte("x")),
		})
		require.NoError(t, perr)

		parts = append([]types.CompletedPart{{ETag: out.ETag, PartNumber: aws.Int32(n)}}, parts...)
	}

	_, err = client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: bucket, Key: key, UploadId: up.UploadId, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	require.ErrorContains(t, err, "InvalidPartOrder")
}
