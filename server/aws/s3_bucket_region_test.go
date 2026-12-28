package aws_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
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

// TestS3BucketRegionEU: "EU" is the first name of eu-west-1 and still works.
func TestS3BucketRegionEU(t *testing.T) {
	ts := newRegionServer(t)
	eu := awss3.NewFromConfig(regionCfg(t, ts.URL, "eu-west-1"), func(o *awss3.Options) { o.UsePathStyle = true })

	for _, from := range []string{regionEast, "eu-west-1", regionWest} {
		c := awss3.NewFromConfig(regionCfg(t, ts.URL, from), func(o *awss3.Options) { o.UsePathStyle = true })
		name := aws.String("old-name-" + from)

		_, err := c.CreateBucket(t.Context(), &awss3.CreateBucketInput{
			Bucket: name, CreateBucketConfiguration: &s3types.CreateBucketConfiguration{LocationConstraint: s3types.BucketLocationConstraintEu},
		})
		if from == regionWest {
			require.Equal(t, "IllegalLocationConstraintException", apiCode(err))
			continue
		}

		require.NoError(t, err, from)

		head, err := eu.HeadBucket(t.Context(), &awss3.HeadBucketInput{Bucket: name})
		require.NoError(t, err)
		require.Equal(t, "eu-west-1", aws.ToString(head.BucketRegion))
	}
}

// TestS3BucketRegionOneBackend: a server made from one S3 backend answers for
// every region, whatever region the backend calls home.
func TestS3BucketRegionOneBackend(t *testing.T) {
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloudemu.NewAWS(config.WithRegion("eu-central-1")).S3}))
	t.Cleanup(ts.Close)

	create := func(from, in string) error {
		c := awss3.NewFromConfig(regionCfg(t, ts.URL, from), func(o *awss3.Options) { o.UsePathStyle = true })
		_, err := c.CreateBucket(t.Context(), &awss3.CreateBucketInput{
			Bucket:                    aws.String("from-" + from + "-in-" + in),
			CreateBucketConfiguration: &s3types.CreateBucketConfiguration{LocationConstraint: s3types.BucketLocationConstraint(in)},
		})

		return err
	}

	require.NoError(t, create(regionWest, regionWest))
	require.NoError(t, create("eu-central-1", "eu-central-1"))
	require.NoError(t, create(regionEast, regionWest))
	require.Equal(t, "IllegalLocationConstraintException", apiCode(create(regionWest, "eu-central-1")))
}

func apiCode(err error) string {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return ""
	}

	return api.ErrorCode()
}
