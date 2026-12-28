package aws_test

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestS3BucketNamedLikeAnotherService: a bucket may have the name of the root
// path of another service. The signature says the request is for S3. The server
// has every service, or none would compete for the path.
func TestS3BucketNamedLikeAnotherService(t *testing.T) {
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(awsprovider.New())))
	t.Cleanup(ts.Close)

	client := s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL), UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	})

	for _, name := range []string{
		"admin", "clusters", "detector", "invitation", "organization", "restapis", "services", "tags", "functions", "v20180820",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, bucket := t.Context(), aws.String(name)

			_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: bucket})
			require.NoError(t, err)

			_, err = client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: bucket})
			require.NoError(t, err)

			key := aws.String("tags/a")
			_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("x")})
			require.NoError(t, err)

			list, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: bucket})
			require.NoError(t, err)
			assert.Len(t, list.Contents, 1)

			got, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key})
			require.NoError(t, err)

			body, err := io.ReadAll(got.Body)
			require.NoError(t, err)
			assert.Equal(t, "x", string(body))

			_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: bucket, Key: key})
			require.NoError(t, err)

			_, err = client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: bucket})
			require.NoError(t, err)
		})
	}
}
