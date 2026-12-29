package resourcegroupstaggingapi_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	rgta "github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	rgtatypes "github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const spyBucketARN = "arn:aws:s3:::spied"

// TestInterceptorsSeeTaggingCalls: a tagging or inventory request is one call
// of the interceptors, however many services it reads, and an injected fault
// reaches the client as the API reports it and changes nothing.
func TestInterceptorsSeeTaggingCalls(t *testing.T) {
	ctx := t.Context()
	spy := &drivertest.Spy{}
	cloud := cloudemu.NewAWS(config.WithInterceptors(spy))

	require.NoError(t, cloud.S3.CreateBucket(ctx, "spied"))

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
	tags, costs := rgta.NewFromConfig(cfg), costexplorer.NewFromConfig(cfg)

	tag := func(ctx context.Context) (*rgta.TagResourcesOutput, error) {
		return tags.TagResources(ctx, &rgta.TagResourcesInput{
			ResourceARNList: []string{spyBucketARN}, Tags: map[string]string{"team": "x"},
		})
	}

	for _, tc := range []struct {
		op   string
		call func() error
	}{
		{"TagResourceByARN", func() error { _, err := tag(ctx); return err }},
		{"ListAll", func() error { _, err := tags.GetResources(ctx, &rgta.GetResourcesInput{}); return err }},
		{"GetTagKeys", func() error { _, err := tags.GetTagKeys(ctx, &rgta.GetTagKeysInput{}); return err }},
		{"GetTagValues", func() error {
			_, err := tags.GetTagValues(ctx, &rgta.GetTagValuesInput{Key: aws.String("team")})
			return err
		}},
		{"UntagResourceByARN", func() error {
			_, err := tags.UntagResources(ctx, &rgta.UntagResourcesInput{ResourceARNList: []string{spyBucketARN}, TagKeys: []string{"team"}})
			return err
		}},
		{"ListAll", func() error {
			_, err := costs.GetCostAndUsage(ctx, &costexplorer.GetCostAndUsageInput{
				TimePeriod:  &cetypes.DateInterval{Start: aws.String("2026-01-01"), End: aws.String("2026-01-02")},
				Granularity: cetypes.GranularityDaily, Metrics: []string{"UnblendedCost"},
			})
			return err
		}},
	} {
		spy.Take()
		require.NoError(t, tc.call(), tc.op)
		assert.Equal(t, []string{tc.op}, spy.Take())
	}

	spy.Fail("TagResourceByARN", cerrors.New(cerrors.Internal, "injected"))

	out, err := tag(ctx)
	require.NoError(t, err)
	assert.Equal(t, rgtatypes.ErrorCodeInternalServiceException, out.FailedResourcesMap[spyBucketARN].ErrorCode)

	spy.Fail("TagResourceByARN", cerrors.New(cerrors.Throttled, "slow down"))

	_, err = tag(ctx)

	var api smithy.APIError

	require.ErrorAs(t, err, &api)
	assert.Equal(t, "ThrottledException", api.ErrorCode())

	got, err := cloud.S3.Mock.GetBucketTagging(ctx, "spied")
	if err == nil {
		assert.Empty(t, got, "a failed call tags nothing")
	}
}
