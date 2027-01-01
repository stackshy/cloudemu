package resourceexplorer2_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newParityServer serves a whole AWS provider holding one security group tagged
// env=prod and the buckets billing-data and photos.
func newParityServer(t *testing.T) (*rex.Client, string) {
	t.Helper()

	ctx := context.Background()
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)
	ec2Client := ec2.New(ec2.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL), Credentials: client.Options().Credentials,
	})

	vpc, err := ec2Client.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.0.0.0/16")})
	require.NoError(t, err)

	_, err = ec2Client.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		VpcId:     vpc.Vpc.VpcId,
		GroupName: aws.String("web"), Description: aws.String("web"),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeSecurityGroup,
			Tags:         []ec2types.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
		}},
	})
	require.NoError(t, err)

	for _, name := range []string{"billing-data", "photos"} {
		require.NoError(t, cloud.S3.CreateBucket(ctx, name))
	}

	return client, ts.URL
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()

	var apiErr smithy.APIError

	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, code, apiErr.ErrorCode())
}

func arnsOf(rs []rextypes.Resource) []string {
	out := make([]string, len(rs))
	for i := range rs {
		out[i] = aws.ToString(rs[i].Arn)
	}

	return out
}

func TestSDKSearchFreeTextAndFilters(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("billing")})
	require.NoError(t, err)
	assert.Equal(t, []string{"arn:aws:s3:::billing-data"}, arnsOf(out.Resources))
	assert.Equal(t, int64(1), aws.ToInt64(out.Count.TotalResources))
	assert.True(t, aws.ToBool(out.Count.Complete))

	out, err = client.Search(ctx, &rex.SearchInput{QueryString: aws.String("resourcetype:ec2:security-group tag:env=prod")})
	require.NoError(t, err)
	require.Len(t, out.Resources, 1)

	sg := out.Resources[0]
	assert.Equal(t, "ec2:security-group", aws.ToString(sg.ResourceType))
	assert.Equal(t, "ec2", aws.ToString(sg.Service))
	assert.Equal(t, "123456789012", aws.ToString(sg.OwningAccountId))
	assert.NotNil(t, sg.LastReportedAt)
	require.Len(t, sg.Properties, 1)
	assert.Equal(t, "tags", aws.ToString(sg.Properties[0].Name))

	var tags []map[string]string

	require.NoError(t, sg.Properties[0].Data.UnmarshalSmithyDocument(&tags))
	assert.Contains(t, tags, map[string]string{"Key": "env", "Value": "prod"})

	_, err = client.Search(ctx, &rex.SearchInput{QueryString: aws.String("tag:env")})
	requireCode(t, err, "ValidationException")

	_, err = client.Search(ctx, &rex.SearchInput{QueryString: aws.String(""), ViewArn: aws.String(ghostViewARN)})
	requireCode(t, err, "ResourceNotFoundException")
}

func TestSDKDefaultViewAppliesToSearches(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	v, err := client.CreateView(ctx, &rex.CreateViewInput{
		ViewName: aws.String("buckets"), Filters: &rextypes.SearchFilter{FilterString: aws.String("service:s3")},
	})
	require.NoError(t, err)

	_, err = client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: v.View.ViewArn})
	require.NoError(t, err)

	// The view hides tags, so no form of tag filter may probe them.
	for _, q := range []string{"tag:env=prod", "tag.env:prod", "tag.env:p*"} {
		_, err = client.Search(ctx, &rex.SearchInput{QueryString: aws.String(q)})
		requireCode(t, err, "ValidationException")
	}

	pages := rex.NewSearchPaginator(client, &rex.SearchInput{QueryString: aws.String("*"), MaxResults: aws.Int32(1)})

	var got []string

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(page.Resources), 1)
		assert.Equal(t, v.View.ViewArn, page.ViewArn)

		got = append(got, arnsOf(page.Resources)...)
	}

	assert.Equal(t, []string{"arn:aws:s3:::billing-data", "arn:aws:s3:::photos"}, got)

	list, err := client.ListResources(ctx, &rex.ListResourcesInput{
		Filters: &rextypes.SearchFilter{FilterString: aws.String("id:nothing,arn:aws:s3:::photos")},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"arn:aws:s3:::photos"}, arnsOf(list.Resources))
	assert.Equal(t, v.View.ViewArn, list.ViewArn)

	_, err = client.ListResources(ctx, &rex.ListResourcesInput{Filters: &rextypes.SearchFilter{FilterString: aws.String("photos")}})
	requireCode(t, err, "ValidationException")
}

func TestSDKIndexLifecycle(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	created, err := client.CreateIndex(ctx, &rex.CreateIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, rextypes.IndexStateCreating, created.State)

	_, err = client.CreateIndex(ctx, &rex.CreateIndexInput{})
	requireCode(t, err, "ConflictException")

	up, err := client.UpdateIndexType(ctx, &rex.UpdateIndexTypeInput{Arn: created.Arn, Type: rextypes.IndexTypeAggregator})
	require.NoError(t, err)
	assert.Equal(t, rextypes.IndexStateUpdating, up.State)
	assert.Equal(t, rextypes.IndexTypeAggregator, up.Type)
	assert.NotNil(t, up.LastUpdatedAt)

	got, err := client.GetIndex(ctx, &rex.GetIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, rextypes.IndexTypeAggregator, got.Type)
	assert.Equal(t, rextypes.IndexStateActive, got.State)
	assert.NotNil(t, got.LastUpdatedAt)

	svc, err := client.GetServiceIndex(ctx, &rex.GetServiceIndexInput{})
	require.NoError(t, err)
	assert.Equal(t, created.Arn, svc.Arn)

	_, err = client.UpdateIndexType(ctx, &rex.UpdateIndexTypeInput{Arn: aws.String(ghostViewARN), Type: rextypes.IndexTypeLocal})
	requireCode(t, err, "ResourceNotFoundException")

	del, err := client.DeleteIndex(ctx, &rex.DeleteIndexInput{Arn: created.Arn})
	require.NoError(t, err)
	assert.Equal(t, rextypes.IndexStateDeleting, del.State)
	assert.NotNil(t, del.LastUpdatedAt)

	_, err = client.Search(ctx, &rex.SearchInput{QueryString: aws.String("*")})
	requireCode(t, err, "UnauthorizedException")
}

func TestSDKViewsBatchAndPages(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	var arns []string

	for _, name := range []string{"a", "b", "c"} {
		v, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String(name)})
		require.NoError(t, err)

		arns = append(arns, aws.ToString(v.View.ViewArn))
	}

	batch, err := client.BatchGetView(ctx, &rex.BatchGetViewInput{ViewArns: []string{arns[0], ghostViewARN}})
	require.NoError(t, err)
	require.Len(t, batch.Views, 1)
	require.Len(t, batch.Errors, 1)
	assert.Equal(t, ghostViewARN, aws.ToString(batch.Errors[0].ViewArn))
	assert.NotEmpty(t, aws.ToString(batch.Errors[0].ErrorMessage))

	pages := rex.NewListViewsPaginator(client, &rex.ListViewsInput{MaxResults: aws.Int32(2)})

	var got []string

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)

		got = append(got, page.Views...)
	}

	assert.ElementsMatch(t, arns, got)

	_, err = client.ListViews(ctx, &rex.ListViewsInput{MaxResults: aws.Int32(51)})
	requireCode(t, err, "ValidationException")
}

func TestSDKSetup(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	task, err := client.CreateResourceExplorerSetup(ctx, &rex.CreateResourceExplorerSetupInput{
		RegionList: []string{"us-east-1", "eu-west-1"}, AggregatorRegions: []string{"us-east-1"}, ViewName: aws.String("all"),
	})
	require.NoError(t, err)

	got, err := client.GetResourceExplorerSetup(ctx, &rex.GetResourceExplorerSetupInput{TaskId: task.TaskId})
	require.NoError(t, err)
	require.Len(t, got.Regions, 2)

	for _, r := range got.Regions {
		assert.Equal(t, rextypes.OperationStatusSucceeded, r.Index.Status)
		assert.Equal(t, rextypes.OperationStatusSucceeded, r.View.Status)
		assert.Equal(t, "all", aws.ToString(r.View.View.ViewName))
	}

	idx, err := client.ListIndexes(ctx, &rex.ListIndexesInput{Type: rextypes.IndexTypeAggregator})
	require.NoError(t, err)
	require.Len(t, idx.Indexes, 1)
	assert.Equal(t, "us-east-1", aws.ToString(idx.Indexes[0].Region))

	_, err = client.DeleteResourceExplorerSetup(ctx, &rex.DeleteResourceExplorerSetupInput{
		RegionList: []string{"eu-west-1"}, DeleteInAllRegions: aws.Bool(true),
	})
	requireCode(t, err, "ValidationException")

	del, err := client.DeleteResourceExplorerSetup(ctx, &rex.DeleteResourceExplorerSetupInput{DeleteInAllRegions: aws.Bool(true)})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(del.TaskId))

	_, err = client.GetIndex(ctx, &rex.GetIndexInput{})
	requireCode(t, err, "ResourceNotFoundException")
}

func TestSDKAccountAndManagedOperations(t *testing.T) {
	ctx := context.Background()
	client, _ := newParityServer(t)

	types, err := client.ListSupportedResourceTypes(ctx, &rex.ListSupportedResourceTypesInput{MaxResults: aws.Int32(1000)})
	require.NoError(t, err)
	assert.Contains(t, types.ResourceTypes, rextypes.SupportedResourceType{
		Service: aws.String("ec2"), ResourceType: aws.String("ec2:security-group"),
	})

	cfg, err := client.GetAccountLevelServiceConfiguration(ctx, &rex.GetAccountLevelServiceConfigurationInput{})
	require.NoError(t, err)
	assert.Equal(t, rextypes.AWSServiceAccessStatusDisabled, cfg.OrgConfiguration.AWSServiceAccessStatus)

	_, err = client.ListIndexesForMembers(ctx, &rex.ListIndexesForMembersInput{AccountIdList: []string{"123456789012"}})
	requireCode(t, err, "AccessDeniedException")

	managed, err := client.ListManagedViews(ctx, &rex.ListManagedViewsInput{})
	require.NoError(t, err)
	assert.Empty(t, managed.ManagedViews)

	_, err = client.GetManagedView(ctx, &rex.GetManagedViewInput{ManagedViewArn: aws.String(ghostViewARN)})
	requireCode(t, err, "ResourceNotFoundException")

	indexes, err := client.ListServiceIndexes(ctx, &rex.ListServiceIndexesInput{})
	require.NoError(t, err)
	assert.Len(t, indexes.Indexes, 1)

	views, err := client.ListServiceViews(ctx, &rex.ListServiceViewsInput{})
	require.NoError(t, err)
	assert.Empty(t, views.ServiceViews)

	_, err = client.GetServiceView(ctx, &rex.GetServiceViewInput{ServiceViewArn: aws.String(ghostViewARN)})
	requireCode(t, err, "ResourceNotFoundException")

	streaming, err := client.ListStreamingAccessForServices(ctx, &rex.ListStreamingAccessForServicesInput{})
	require.NoError(t, err)
	assert.Empty(t, streaming.StreamingAccessForServices)
}

// TestRawBodies covers what the SDK never sends: a missing required member, an
// empty body and a malformed one.
func TestRawBodies(t *testing.T) {
	_, url := newParityServer(t)

	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/Search", "", http.StatusBadRequest},
		{"/Search", `{"QueryString":""}`, http.StatusOK},
		{"/GetIndex", "", http.StatusOK},
		{"/ListViews", "{", http.StatusBadRequest},
		{"/ListViews", `{"MaxResults":0}`, http.StatusBadRequest},
	} {
		resp, err := http.Post(url+tc.path, "application/json", strings.NewReader(tc.body)) //nolint:noctx // test
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, tc.status, resp.StatusCode, "%s %s", tc.path, tc.body)
	}
}
