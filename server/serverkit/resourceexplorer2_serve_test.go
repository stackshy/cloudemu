package serverkit

import (
	"bytes"
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mrExplorer(url, region string) *rex.Client {
	return rex.New(rex.Options{
		Region: region, BaseEndpoint: aws.String(url),
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	})
}

// TestResourceExplorerAcrossRegions promotes one Region's index and checks which
// Regions each index searches, then that a snapshot restores all of it.
func TestResourceExplorerAcrossRegions(t *testing.T) {
	ctx := context.Background()
	app, ts := newMultiRegionApp(t)
	east, west := mrExplorer(ts.URL, mrEast), mrExplorer(ts.URL, mrWest)

	mrCreateTable(t, mrDynamo(t, ts.URL, mrEast), "east-table")
	mrCreateTable(t, mrDynamo(t, ts.URL, mrWest), "west-table")

	tables := func(c *rex.Client) []string {
		t.Helper()

		out, err := c.Search(ctx, &rex.SearchInput{QueryString: aws.String("service:dynamodb")})
		require.NoError(t, err)

		regions := make([]string, len(out.Resources))
		for i := range out.Resources {
			regions[i] = aws.ToString(out.Resources[i].Region)
		}

		return regions
	}

	assert.ElementsMatch(t, []string{mrEast, mrWest}, tables(east), "an untouched index searches every live Region")

	for _, c := range []*rex.Client{east, west} {
		_, err := c.CreateIndex(ctx, &rex.CreateIndexInput{})
		require.NoError(t, err)
	}

	idx, err := east.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	_, err = east.UpdateIndexType(ctx, &rex.UpdateIndexTypeInput{Arn: idx.Arn, Type: rextypes.IndexTypeAggregator})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{mrEast, mrWest}, tables(east))
	assert.Equal(t, []string{mrWest}, tables(west))

	snap, err := bundleOf(app)
	require.NoError(t, err)

	restored, fresh := newMultiRegionApp(t)
	_, err = restored.restore(bytes.NewReader(snap))
	require.NoError(t, err)

	restoredWest := mrExplorer(fresh.URL, mrWest)
	got, err := restoredWest.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{mrEast}, got.ReplicatingTo)
	assert.Equal(t, []string{mrWest}, tables(restoredWest))
	assert.ElementsMatch(t, []string{mrEast, mrWest}, tables(mrExplorer(fresh.URL, mrEast)))
}
