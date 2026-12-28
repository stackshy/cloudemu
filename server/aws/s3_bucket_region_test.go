package aws_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

// TestS3BucketRegion: a bucket is in the region of its LocationConstraint.
// Every region lists it and knows its location, and any other call from the
// wrong region is told the right one.
func TestS3BucketRegion(t *testing.T) {
	const regionEU = "eu-west-1"

	ctx := t.Context()
	ts := newRegionServer(t)
	client := func(region string) *awss3.Client {
		return awss3.NewFromConfig(regionCfg(t, ts.URL, region), func(o *awss3.Options) { o.UsePathStyle = true })
	}
	east, eu, west := client(regionEast), client(regionEU), client(regionWest)
	inEU := &s3types.CreateBucketConfiguration{LocationConstraint: s3types.BucketLocationConstraintEuWest1}

	_, err := east.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("from-east"), CreateBucketConfiguration: inEU})
	require.NoError(t, err)

	_, err = eu.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("from-eu"), CreateBucketConfiguration: inEU})
	require.NoError(t, err)

	_, err = west.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("from-west"), CreateBucketConfiguration: inEU})
	require.Equal(t, "IllegalLocationConstraintException", apiCode(err))

	_, err = east.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("in-east")})
	require.NoError(t, err)

	for _, c := range []*awss3.Client{east, eu, west} {
		list, err := c.ListBuckets(ctx, &awss3.ListBucketsInput{})
		require.NoError(t, err)

		var names []string
		for _, b := range list.Buckets {
			names = append(names, aws.ToString(b.Name))
		}

		require.Equal(t, []string{"from-east", "from-eu", "in-east"}, names)

		loc, err := c.GetBucketLocation(ctx, &awss3.GetBucketLocationInput{Bucket: aws.String("from-east")})
		require.NoError(t, err)
		require.Equal(t, s3types.BucketLocationConstraintEuWest1, loc.LocationConstraint)

		loc, err = c.GetBucketLocation(ctx, &awss3.GetBucketLocationInput{Bucket: aws.String("in-east")})
		require.NoError(t, err)
		require.Empty(t, loc.LocationConstraint)
	}

	for _, name := range []string{"from-east", "from-eu"} {
		head, err := eu.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String(name)})
		require.NoError(t, err)
		require.Equal(t, regionEU, aws.ToString(head.BucketRegion))

		_, err = east.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String(name)})

		var answer *awshttp.ResponseError

		require.True(t, errors.As(err, &answer), "HeadBucket from us-east-1: %v", err)
		require.Equal(t, http.StatusMovedPermanently, answer.HTTPStatusCode())
		require.Equal(t, regionEU, answer.Response.Header.Get("X-Amz-Bucket-Region"))

		_, err = east.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String(name)})
		require.Equal(t, "PermanentRedirect", apiCode(err))
	}

	_, err = eu.DeleteBucket(ctx, &awss3.DeleteBucketInput{Bucket: aws.String("from-east")})
	require.NoError(t, err)

	_, err = east.GetBucketLocation(ctx, &awss3.GetBucketLocationInput{Bucket: aws.String("from-east")})
	require.Equal(t, "NoSuchBucket", apiCode(err))
}

func apiCode(err error) string {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return ""
	}

	return api.ErrorCode()
}
