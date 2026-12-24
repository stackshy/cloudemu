package elasticache_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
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

func TestSDKMemcachedRemoveNamedNodes(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("mc"), Engine: aws.String("memcached"), NumCacheNodes: aws.Int32(3),
	})
	require.NoError(t, err)

	_, err = client.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{
		CacheClusterId: aws.String("mc"), NumCacheNodes: aws.Int32(2), CacheNodeIdsToRemove: []string{"0009"},
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{
		CacheClusterId: aws.String("mc"), NumCacheNodes: aws.Int32(2), CacheNodeIdsToRemove: []string{"0001"}, ApplyImmediately: aws.Bool(true),
	})
	require.NoError(t, err)

	out, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{
		CacheClusterId: aws.String("mc"), ShowCacheNodeInfo: aws.Bool(true),
	})
	require.NoError(t, err)

	var ids []string
	for _, n := range out.CacheClusters[0].CacheNodes {
		ids = append(ids, aws.ToString(n.CacheNodeId))
	}

	assert.Equal(t, []string{"0002", "0003"}, ids)

	ev, err := client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{SourceIdentifier: aws.String("mc")})
	require.NoError(t, err)
	assert.Equal(t, "Removed cache node 0001 in availability zone us-east-1a", aws.ToString(ev.Events[len(ev.Events)-2].Message))
}

// The SDK refuses to send a reboot without node ids, so this posts the query
// form directly: the parameter is required on the wire.
func TestRebootCacheClusterRequiresNodeIDs(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache}))
	t.Cleanup(ts.Close)

	post := func(form url.Values) (int, string) {
		form.Set("Version", "2015-02-02")

		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL, strings.NewReader(form.Encode()))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)

		defer resp.Body.Close()

		body, _ := io.ReadAll(resp.Body)

		return resp.StatusCode, string(body)
	}

	code, _ := post(url.Values{"Action": {"CreateCacheCluster"}, "CacheClusterId": {"mc"}, "Engine": {"memcached"}})
	require.Equal(t, http.StatusOK, code)

	code, body := post(url.Values{"Action": {"RebootCacheCluster"}, "CacheClusterId": {"mc"}})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "<Code>MissingParameter</Code>")

	code, _ = post(url.Values{
		"Action": {"RebootCacheCluster"}, "CacheClusterId": {"mc"}, "CacheNodeIdsToReboot.CacheNodeId.1": {"0001"},
	})
	assert.Equal(t, http.StatusOK, code)
}
