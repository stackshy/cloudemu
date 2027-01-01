package resourceexplorer2_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const ghostViewARN = "arn:aws:resource-explorer-2:us-east-1:123456789012:view/ghost/x"

func newViewsClient(t *testing.T) *rex.Client {
	t.Helper()

	cloud := cloudemu.NewAWS()
	// EKS is wired too: its Matches claims every /tags request, so Resource
	// Explorer tag calls only work when it registers ahead of EKS.
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		EKS:               cloud.EKS,
		ResourceDiscovery: cloud.ResourceDiscovery,
		ResourceExplorer:  cloud.ResourceExplorer,
		AccountID:         "123456789012",
		Region:            "us-east-1",
	}))
	t.Cleanup(ts.Close)

	return newREXClient(t, ts.URL)
}

func TestSDKResourceExplorer2ViewTags(t *testing.T) {
	ctx := context.Background()
	client := newViewsClient(t)

	created, err := client.CreateView(ctx, &rex.CreateViewInput{
		ViewName:           aws.String("tagged"),
		Tags:               map[string]string{"env": "prod"},
		Filters:            &rextypes.SearchFilter{FilterString: aws.String("service:ec2")},
		IncludedProperties: []rextypes.IncludedProperty{{Name: aws.String("tags")}},
	})
	require.NoError(t, err)

	arn := created.View.ViewArn
	require.Len(t, created.View.IncludedProperties, 1)
	assert.Equal(t, "tags", aws.ToString(created.View.IncludedProperties[0].Name))

	_, err = client.TagResource(ctx, &rex.TagResourceInput{
		ResourceArn: arn, Tags: map[string]string{"team": "a", "env": "stage"},
	})
	require.NoError(t, err)

	tags, err := client.ListTagsForResource(ctx, &rex.ListTagsForResourceInput{ResourceArn: arn})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "stage", "team": "a"}, tags.Tags)

	_, err = client.UntagResource(ctx, &rex.UntagResourceInput{ResourceArn: arn, TagKeys: []string{"team"}})
	require.NoError(t, err)

	got, err := client.GetView(ctx, &rex.GetViewInput{ViewArn: arn})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "stage"}, got.Tags)

	_, err = client.TagResource(ctx, &rex.TagResourceInput{
		ResourceArn: aws.String(ghostViewARN), Tags: map[string]string{"a": "b"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFoundException")
}

func TestSDKResourceExplorer2IndexTags(t *testing.T) {
	ctx := context.Background()
	client := newViewsClient(t)

	idx, err := client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)

	_, err = client.TagResource(ctx, &rex.TagResourceInput{ResourceArn: idx.Arn, Tags: map[string]string{"k": "v"}})
	require.NoError(t, err)

	idx, err = client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"k": "v"}, idx.Tags)

	_, err = client.CreateIndex(ctx, &rex.CreateIndexInput{Tags: map[string]string{"k2": "v2"}})
	require.NoError(t, err)

	idx, err = client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"k2": "v2"}, idx.Tags)
}

func TestSDKResourceExplorer2DeleteIndex(t *testing.T) {
	ctx := context.Background()
	client := newViewsClient(t)

	idx, err := client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)

	v, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("goes-with-index")})
	require.NoError(t, err)

	got, err := client.GetView(ctx, &rex.GetViewInput{ViewArn: v.View.ViewArn})
	require.NoError(t, err)
	assert.Equal(t, "goes-with-index", aws.ToString(got.View.ViewName), "GetView must return ViewName (hashicorp/aws 6.x reads it)")

	out, err := client.DeleteIndex(ctx, &rex.DeleteIndexInput{Arn: idx.Arn})
	require.NoError(t, err)
	assert.Equal(t, rextypes.IndexStateDeleting, out.State)

	_, err = client.GetView(ctx, &rex.GetViewInput{ViewArn: v.View.ViewArn})
	require.Error(t, err, "DeleteIndex deletes every view in the Region")

	_, err = client.GetIndex(ctx, &rex.GetIndexInput{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFoundException")

	_, err = client.DeleteIndex(ctx, &rex.DeleteIndexInput{Arn: idx.Arn})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFoundException")

	_, err = client.CreateIndex(ctx, &rex.CreateIndexInput{})
	require.NoError(t, err)
}

func TestSDKResourceExplorer2DefaultView(t *testing.T) {
	ctx := context.Background()
	client := newViewsClient(t)

	first, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("first")})
	require.NoError(t, err)

	second, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("second")})
	require.NoError(t, err)

	def, err := client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(def.ViewArn), "CreateView must not auto-associate a default view")

	_, err = client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("bad name!")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ValidationException")

	assoc, err := client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: second.View.ViewArn})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(second.View.ViewArn), aws.ToString(assoc.ViewArn))

	def, err = client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(second.View.ViewArn), aws.ToString(def.ViewArn))

	_, err = client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: aws.String(ghostViewARN)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFoundException")

	_, err = client.DisassociateDefaultView(ctx, &rex.DisassociateDefaultViewInput{})
	require.NoError(t, err)

	def, err = client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(def.ViewArn))

	// Deleting the default view clears the default; another view can become default again.
	_, err = client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: first.View.ViewArn})
	require.NoError(t, err)
	_, err = client.DeleteView(ctx, &rex.DeleteViewInput{ViewArn: first.View.ViewArn})
	require.NoError(t, err)

	def, err = client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(def.ViewArn), "deleting the default view must clear the default")

	_, err = client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: second.View.ViewArn})
	require.NoError(t, err)
}

func TestSDKResourceExplorer2UpdateView(t *testing.T) {
	ctx := context.Background()
	client := newViewsClient(t)

	created, err := client.CreateView(ctx, &rex.CreateViewInput{
		ViewName: aws.String("upd"),
		Filters:  &rextypes.SearchFilter{FilterString: aws.String("service:s3")},
	})
	require.NoError(t, err)

	out, err := client.UpdateView(ctx, &rex.UpdateViewInput{
		ViewArn:            created.View.ViewArn,
		Filters:            &rextypes.SearchFilter{FilterString: aws.String("service:ec2")},
		IncludedProperties: []rextypes.IncludedProperty{{Name: aws.String("tags")}},
	})
	require.NoError(t, err)
	assert.Equal(t, "service:ec2", aws.ToString(out.View.Filters.FilterString))

	got, err := client.GetView(ctx, &rex.GetViewInput{ViewArn: created.View.ViewArn})
	require.NoError(t, err)
	assert.Equal(t, "service:ec2", aws.ToString(got.View.Filters.FilterString))
	require.Len(t, got.View.IncludedProperties, 1)

	// Omitting both fields leaves the view unchanged.
	_, err = client.UpdateView(ctx, &rex.UpdateViewInput{ViewArn: created.View.ViewArn})
	require.NoError(t, err)

	got, err = client.GetView(ctx, &rex.GetViewInput{ViewArn: created.View.ViewArn})
	require.NoError(t, err)
	assert.Equal(t, "service:ec2", aws.ToString(got.View.Filters.FilterString))

	_, err = client.UpdateView(ctx, &rex.UpdateViewInput{ViewArn: aws.String(ghostViewARN)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFoundException")
}

func TestSDKResourceExplorer2ARNLength(t *testing.T) {
	client := newViewsClient(t)
	ctx := context.Background()
	long := aws.String(strings.Repeat("x", 1012))

	_, deleteErr := client.DeleteIndex(ctx, &rex.DeleteIndexInput{Arn: long})
	_, defaultErr := client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: long})
	_, updateErr := client.UpdateView(ctx, &rex.UpdateViewInput{ViewArn: long})

	for name, err := range map[string]error{
		"DeleteIndex": deleteErr, "AssociateDefaultView": defaultErr, "UpdateView": updateErr,
	} {
		var invalid *rextypes.ValidationException
		require.ErrorAs(t, err, &invalid, name)
	}
}
