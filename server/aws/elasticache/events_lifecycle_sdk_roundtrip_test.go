package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSDKDescribeEventsLifecycleAndPaging(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("mc"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(1),
	})
	require.NoError(t, err)

	_, err = client.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{
		CacheClusterId: aws.String("mc"), NumCacheNodes: aws.Int32(2), ApplyImmediately: aws.Bool(true),
	})
	require.NoError(t, err)

	_, err = client.RebootCacheCluster(ctx, &awselasticache.RebootCacheClusterInput{
		CacheClusterId: aws.String("mc"), CacheNodeIdsToReboot: []string{"0002"},
	})
	require.NoError(t, err)

	ev, err := client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{SourceIdentifier: aws.String("mc")})
	require.NoError(t, err)

	var msgs []string
	for _, e := range ev.Events {
		msgs = append(msgs, aws.ToString(e.Message))
		assert.Equal(t, ectypes.SourceTypeCacheCluster, e.SourceType)
	}

	assert.Equal(t, []string{
		"Cache cluster created",
		"Added cache node 0001 in availability zone us-east-1a",
		"Increasing number of requested nodes",
		"Added cache node 0002 in availability zone us-east-1a",
		"Finished modifying number of nodes from 1 to 2",
		"Cache node 0002 shutdown",
		"Cache node 0002 restarted",
	}, msgs)

	_, err = client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("big"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(30),
	})
	require.NoError(t, err)

	in := &awselasticache.DescribeEventsInput{SourceType: ectypes.SourceTypeCacheCluster, MaxRecords: aws.Int32(20)}
	pager := awselasticache.NewDescribeEventsPaginator(client, in)
	total, pages := 0, 0

	for pager.HasMorePages() {
		page, perr := pager.NextPage(ctx)
		require.NoError(t, perr)

		total += len(page.Events)
		pages++
	}

	assert.Equal(t, 7+31, total)
	assert.Equal(t, 2, pages)

	_, err = client.RebootCacheCluster(ctx, &awselasticache.RebootCacheClusterInput{
		CacheClusterId: aws.String("mc"), CacheNodeIdsToReboot: []string{"0009"},
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{Marker: aws.String("not-a-marker")})
	requireCode(t, err, "InvalidParameterValue")
}
