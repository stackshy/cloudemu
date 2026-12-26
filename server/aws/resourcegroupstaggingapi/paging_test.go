package resourcegroupstaggingapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	rgta "github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	rgtatypes "github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newPagingClient returns a client of a server that holds the given number of
// tagged buckets and nothing else.
func newPagingClient(t *testing.T, buckets int) *rgta.Client {
	t.Helper()

	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	for i := range buckets {
		name := fmt.Sprintf("bucket-%03d", i)
		require.NoError(t, cloud.S3.CreateBucket(ctx, name))
		require.NoError(t, cloud.S3.PutBucketTagging(ctx, name, map[string]string{"env": "prod"}))
	}

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		S3: cloud.S3, ResourceDiscovery: cloud.ResourceDiscovery, AccountID: "123456789012", Region: "us-east-1",
	}))
	t.Cleanup(ts.Close)

	return newRGTAClient(t, ts.URL)
}

func onlyBuckets(perPage *int32, token *string) *rgta.GetResourcesInput {
	return &rgta.GetResourcesInput{
		ResourceTypeFilters: []string{"s3"}, ResourcesPerPage: perPage, PaginationToken: token,
	}
}

func TestGetResourcesPagesBy50WhenNoSizeIsGiven(t *testing.T) {
	ctx := context.Background()
	client := newPagingClient(t, 60)

	first, err := client.GetResources(ctx, onlyBuckets(nil, nil))
	require.NoError(t, err)
	require.Len(t, first.ResourceTagMappingList, 50)
	require.NotEmpty(t, aws.ToString(first.PaginationToken))

	second, err := client.GetResources(ctx, onlyBuckets(nil, first.PaginationToken))
	require.NoError(t, err)
	assert.Len(t, second.ResourceTagMappingList, 10)
	assert.Empty(t, aws.ToString(second.PaginationToken))

	seen := map[string]bool{}
	for _, m := range append(first.ResourceTagMappingList, second.ResourceTagMappingList...) {
		seen[aws.ToString(m.ResourceARN)] = true
	}

	assert.Len(t, seen, 60, "every bucket is on exactly one page")
}

func TestGetResourcesPageSizeBounds(t *testing.T) {
	ctx := context.Background()
	client := newPagingClient(t, 3)

	for _, size := range []int32{-1, 0, 101} {
		_, err := client.GetResources(ctx, onlyBuckets(aws.Int32(size), nil))

		var invalid *rgtatypes.InvalidParameterException
		require.ErrorAs(t, err, &invalid, "ResourcesPerPage %d", size)
	}

	for size, want := range map[int32]int{1: 1, 100: 3} {
		out, err := client.GetResources(ctx, onlyBuckets(aws.Int32(size), nil))
		require.NoError(t, err)
		assert.Len(t, out.ResourceTagMappingList, want, "ResourcesPerPage %d", size)
	}
}

func TestUnknownPaginationTokenIsRefused(t *testing.T) {
	ctx := context.Background()
	client := newPagingClient(t, 3)

	// Not base64, base64 of a word, and base64 of a negative number.
	for _, token := range []string{"not a token", "d29yZA==", "LTU="} {
		calls := map[string]func() error{
			"GetResources": func() error {
				_, err := client.GetResources(ctx, onlyBuckets(nil, aws.String(token)))
				return err
			},
			"GetTagKeys": func() error {
				_, err := client.GetTagKeys(ctx, &rgta.GetTagKeysInput{PaginationToken: aws.String(token)})
				return err
			},
			"GetTagValues": func() error {
				_, err := client.GetTagValues(ctx, &rgta.GetTagValuesInput{
					Key: aws.String("env"), PaginationToken: aws.String(token),
				})
				return err
			},
		}

		for name, call := range calls {
			var expired *rgtatypes.PaginationTokenExpiredException
			require.ErrorAs(t, call(), &expired, "%s with token %q", name, token)
		}
	}
}
