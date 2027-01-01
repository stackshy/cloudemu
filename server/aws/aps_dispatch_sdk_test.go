package aws_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsamp "github.com/aws/aws-sdk-go-v2/service/amp"
	amptypes "github.com/aws/aws-sdk-go-v2/service/amp/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

// TestAPSMalformedTagARN checks on the fully assembled server that a tag call
// signed for APS reaches APS whatever its ARN looks like.
func TestAPSMalformedTagARN(t *testing.T) {
	ctx := context.Background()
	c := awsamp.NewFromConfig(sdkConfig(t, fullAWSServer(t).URL))

	for _, arn := range []string{
		"not-an-arn", "arn:aws:aps:us-east-1:123456789012:nope/x", "arn:aws:eks:us-east-1:123456789012:cluster/c",
	} {
		_, err := c.ListTagsForResource(ctx, &awsamp.ListTagsForResourceInput{ResourceArn: aws.String(arn)})

		var invalid *amptypes.ValidationException
		require.ErrorAsf(t, err, &invalid, "ListTagsForResource(%s)", arn)

		_, err = c.TagResource(ctx, &awsamp.TagResourceInput{ResourceArn: aws.String(arn), Tags: map[string]string{"a": "b"}})
		require.ErrorAsf(t, err, &invalid, "TagResource(%s)", arn)

		_, err = c.UntagResource(ctx, &awsamp.UntagResourceInput{ResourceArn: aws.String(arn), TagKeys: []string{"a"}})
		require.ErrorAsf(t, err, &invalid, "UntagResource(%s)", arn)
	}
}

// TestAPSConfigurationBesideGrafana checks that the configuration path APS
// shares with Grafana, which registers first, still reaches APS.
func TestAPSConfigurationBesideGrafana(t *testing.T) {
	ctx := context.Background()
	c := awsamp.NewFromConfig(sdkConfig(t, fullAWSServer(t).URL))

	ws, err := c.CreateWorkspace(ctx, &awsamp.CreateWorkspaceInput{})
	require.NoError(t, err)

	got, err := c.DescribeWorkspaceConfiguration(ctx, &awsamp.DescribeWorkspaceConfigurationInput{WorkspaceId: ws.WorkspaceId})
	require.NoError(t, err)
	require.EqualValues(t, 150, aws.ToInt32(got.WorkspaceConfiguration.RetentionPeriodInDays))
}

// TestS3BucketNamedScrapers checks that the APS scraper root does not take a
// path-style bucket of the same name from S3.
func TestS3BucketNamedScrapers(t *testing.T) {
	ctx := context.Background()
	c := s3.NewFromConfig(sdkConfig(t, fullAWSServer(t).URL), func(o *s3.Options) { o.UsePathStyle = true })

	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("scrapers")})
	require.NoError(t, err)

	list, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("scrapers")})
	require.NoError(t, err)
	require.EqualValues(t, 0, aws.ToInt32(list.KeyCount))
}

// TestS3AnonymousReadBesideScrapers checks that an unsigned read of a bucket
// named like an APS scraper root still reaches S3.
func TestS3AnonymousReadBesideScrapers(t *testing.T) {
	ctx := context.Background()
	url := fullAWSServer(t).URL
	c := s3.NewFromConfig(sdkConfig(t, url), func(o *s3.Options) { o.UsePathStyle = true })

	for _, bucket := range []string{"scrapers", "scraperconfiguration"} {
		_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
		require.NoError(t, err)
		_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("obj.txt"), Body: strings.NewReader("hello")})
		require.NoError(t, err)

		resp, err := http.Get(url + "/" + bucket + "/obj.txt")
		require.NoError(t, err)

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, "hello", string(body))
	}
}
