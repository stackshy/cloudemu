package resourceexplorer2_test

import (
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

// basicDriver has the methods of driver.ResourceExplorer and none of the
// optional interfaces, because it embeds the interface and not the provider.
type basicDriver struct{ driver.ResourceExplorer }

func TestBasicDriver(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewAWS()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ResourceExplorer: basicDriver{cloud.ResourceExplorer}}))
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)

	created, err := client.CreateIndex(ctx, &rex.CreateIndexInput{Tags: map[string]string{"env": "dev"}})
	require.NoError(t, err)
	_, err = client.CreateIndex(ctx, &rex.CreateIndexInput{})
	requireCode(t, err, "ConflictException")

	got, err := client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, got.Tags)

	indexes, err := client.ListIndexes(ctx, &rex.ListIndexesInput{})
	require.NoError(t, err)
	require.Len(t, indexes.Indexes, 1)
	assert.Equal(t, created.Arn, indexes.Indexes[0].Arn)
	assert.Nil(t, indexes.NextToken)

	view, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("v")})
	require.NoError(t, err)

	views, err := client.ListViews(ctx, &rex.ListViewsInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{aws.ToString(view.View.ViewArn)}, views.Views)

	// What the plain methods cannot do is refused, not answered as if it had
	// not been asked.
	for name, in := range map[string]*rex.ListIndexesInput{
		"Regions":    {Regions: []string{"us-west-2"}},
		"Type":       {Type: rextypes.IndexTypeAggregator},
		"MaxResults": {MaxResults: aws.Int32(1)},
		"NextToken":  {NextToken: aws.String("x")},
	} {
		_, err := client.ListIndexes(ctx, in)
		require.ErrorContains(t, err, "this driver does not support", name)
	}

	_, err = client.ListViews(ctx, &rex.ListViewsInput{MaxResults: aws.Int32(1)})
	require.ErrorContains(t, err, "this driver does not support")
}
