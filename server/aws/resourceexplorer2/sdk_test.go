// Real-SDK round-trip test: the live aws-sdk-go-v2 Resource Explorer 2
// client drives the in-memory handler end-to-end.

package resourceexplorer2_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	eksdriver "github.com/stackshy/cloudemu/v2/providers/aws/eks/driver"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestSDKResourceExplorer2(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	require.NoError(t, cloud.S3.CreateBucket(ctx, "prod-bucket"))
	require.NoError(t, cloud.S3.PutBucketTagging(ctx, "prod-bucket", map[string]string{"env": "prod"}))

	require.NoError(t, cloud.S3.CreateBucket(ctx, "stage-bucket"))
	require.NoError(t, cloud.S3.PutBucketTagging(ctx, "stage-bucket", map[string]string{"env": "stage"}))

	require.NoError(t, cloud.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "events", PartitionKey: "pk"}))
	require.NoError(t, cloud.DynamoDB.TagResource(ctx, "events", map[string]string{"env": "prod"}))

	_, err := cloud.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	srv := awsserver.New(awsserver.Drivers{
		S3:                cloud.S3,
		DynamoDB:          cloud.DynamoDB,
		VPC:               cloud.VPC,
		ResourceDiscovery: cloud.ResourceDiscovery,
		ResourceExplorer:  cloud.ResourceExplorer,
		AccountID:         "123456789012",
		Region:            "us-east-1",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)

	t.Run("GetIndex returns bootstrap index", func(t *testing.T) {
		out, err := client.GetIndex(ctx, &rex.GetIndexInput{})
		require.NoError(t, err)
		assert.NotEmpty(t, aws.ToString(out.Arn))
		assert.Equal(t, rextypes.IndexTypeLocal, out.Type)
	})

	t.Run("ListIndexes returns at least the local index", func(t *testing.T) {
		out, err := client.ListIndexes(ctx, &rex.ListIndexesInput{})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Indexes), 1)
	})

	t.Run("Search with no view returns all resources", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			QueryString: aws.String(""),
		})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Resources), 4, "expect 2 buckets + 1 table + 1 vpc")
	})

	t.Run("ResourceType uses AWS service:type form", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("")})
		require.NoError(t, err)

		// Real Resource Explorer reports ResourceType as "s3:bucket",
		// "dynamodb:table", not CloudEmu's internal "storage:bucket" /
		// "database:table" category.
		assert.True(t, rexHasResourceType(out.Resources, "s3:bucket"),
			"S3 bucket must surface as s3:bucket")
		assert.True(t, rexHasResourceType(out.Resources, "dynamodb:table"),
			"DynamoDB table must surface as dynamodb:table")

		for _, r := range out.Resources {
			rt := aws.ToString(r.ResourceType)
			assert.NotContains(t, rt, "storage:", "internal category leaked into ResourceType: %s", rt)
			assert.NotContains(t, rt, "database:", "internal category leaked into ResourceType: %s", rt)
		}
	})

	t.Run("Search filters by tag", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			QueryString: aws.String("tag.env:prod"),
		})
		require.NoError(t, err)
		// prod-bucket, events table, vpc: 3 prod resources
		assert.Len(t, out.Resources, 3)
	})

	t.Run("Search filters by service", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			QueryString: aws.String("service:s3"),
		})
		require.NoError(t, err)
		assert.Len(t, out.Resources, 2, "two s3 buckets")
	})

	t.Run("Search combines service + tag", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			QueryString: aws.String("service:s3 tag.env:prod"),
		})
		require.NoError(t, err)
		assert.Len(t, out.Resources, 1)
		assert.Equal(t, "arn:aws:s3:::prod-bucket", aws.ToString(out.Resources[0].Arn))
	})

	var viewArn string

	t.Run("CreateView", func(t *testing.T) {
		out, err := client.CreateView(ctx, &rex.CreateViewInput{
			ViewName: aws.String("prod-only"),
			Filters: &rextypes.SearchFilter{
				FilterString: aws.String("tag.env:prod"),
			},
		})
		require.NoError(t, err)
		require.NotNil(t, out.View)
		viewArn = aws.ToString(out.View.ViewArn)
		assert.NotEmpty(t, viewArn)
	})

	t.Run("ListViews includes the new view", func(t *testing.T) {
		out, err := client.ListViews(ctx, &rex.ListViewsInput{})
		require.NoError(t, err)
		assert.Contains(t, out.Views, viewArn)
	})

	t.Run("GetView returns the filter", func(t *testing.T) {
		out, err := client.GetView(ctx, &rex.GetViewInput{ViewArn: aws.String(viewArn)})
		require.NoError(t, err)
		require.NotNil(t, out.View)
		require.NotNil(t, out.View.Filters)
		assert.Equal(t, "tag.env:prod", aws.ToString(out.View.Filters.FilterString))
	})

	t.Run("Search via view filters server-side", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			ViewArn:     aws.String(viewArn),
			QueryString: aws.String(""),
		})
		require.NoError(t, err)
		assert.Len(t, out.Resources, 3, "view's tag.env:prod filter applies")
	})

	t.Run("DeleteView", func(t *testing.T) {
		_, err := client.DeleteView(ctx, &rex.DeleteViewInput{ViewArn: aws.String(viewArn)})
		require.NoError(t, err)

		listOut, err := client.ListViews(ctx, &rex.ListViewsInput{})
		require.NoError(t, err)
		assert.NotContains(t, listOut.Views, viewArn)
	})
}

// TestSDKResourceExplorer2_BugFixes exercises the four review-fix paths in
// isolation so each can fail with a clear signal if it regresses.
func TestSDKResourceExplorer2_BugFixes(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	// Seed one VPC (networking) and one EC2 instance via the engine surface.
	_, err := cloud.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	require.NoError(t, cloud.S3.CreateBucket(ctx, "log-bucket"))
	require.NoError(t, cloud.S3.PutBucketTagging(ctx, "log-bucket", map[string]string{"env": "prod"}))

	srv := awsserver.New(awsserver.Drivers{
		S3:                cloud.S3,
		VPC:               cloud.VPC,
		ResourceDiscovery: cloud.ResourceDiscovery,
		ResourceExplorer:  cloud.ResourceExplorer,
		AccountID:         "123456789012",
		Region:            "us-east-1",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)

	t.Run("CreateIndex is idempotent and returns the local index", func(t *testing.T) {
		out, err := client.CreateIndex(ctx, &rex.CreateIndexInput{})
		require.NoError(t, err, "CreateIndex must not return a 405/HTML deserialize error (#319 theme D)")
		assert.NotEmpty(t, aws.ToString(out.Arn))
	})

	t.Run("GetDefaultView returns the associated view", func(t *testing.T) {
		created, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("default-probe")})
		require.NoError(t, err)

		empty, err := client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
		require.NoError(t, err)
		assert.Empty(t, aws.ToString(empty.ViewArn), "CreateView must not auto-associate a default view")

		_, err = client.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: created.View.ViewArn})
		require.NoError(t, err)

		got, err := client.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
		require.NoError(t, err, "GetDefaultView must not return a 405/HTML deserialize error (#319 theme D)")
		assert.Equal(t, aws.ToString(created.View.ViewArn), aws.ToString(got.ViewArn))
	})

	t.Run("service:ec2 matches networking (not s3)", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{
			QueryString: aws.String("service:ec2"),
		})
		require.NoError(t, err)
		require.NotEmpty(t, out.Resources, "service:ec2 should expand to compute+networking and match the VPC (+ its main route table)")
		for _, r := range out.Resources {
			assert.Equal(t, "ec2", aws.ToString(r.Service), "service:ec2 must only match compute+networking, never s3")
		}
	})

	t.Run("CreateView rejects duplicate name", func(t *testing.T) {
		_, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("dup")})
		require.NoError(t, err)

		_, err = client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("dup")})
		require.Error(t, err, "second CreateView with the same name must fail")
		assert.Contains(t, err.Error(), "ConflictException")
	})

	t.Run("View Owner field carries the account ID", func(t *testing.T) {
		created, err := client.CreateView(ctx, &rex.CreateViewInput{ViewName: aws.String("owned-view")})
		require.NoError(t, err)

		got, err := client.GetView(ctx, &rex.GetViewInput{ViewArn: created.View.ViewArn})
		require.NoError(t, err)
		assert.Equal(t, "123456789012", aws.ToString(got.View.Owner))
	})
}

// TestSDKResourceExplorer2_KubernetesIndexing mirrors the Databricks/Azure/GCP
// precedent for the EKS types added in this PR: a cluster and its node group
// must be retrievable through the real Resource Explorer Search handler, and a
// service filter must actually narrow to them.
func TestSDKResourceExplorer2_KubernetesIndexing(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	_, err := cloud.EKS.CreateCluster(ctx, eksdriver.ClusterConfig{
		Name: "prod", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	_, err = cloud.EKS.CreateNodegroup(ctx, eksdriver.NodegroupConfig{
		ClusterName: "prod", NodegroupName: "ng-1",
	})
	require.NoError(t, err)

	require.NoError(t, cloud.S3.CreateBucket(ctx, "control-bucket"))

	srv := awsserver.New(awsserver.Drivers{
		S3:                cloud.S3,
		ResourceDiscovery: cloud.ResourceDiscovery,
		ResourceExplorer:  cloud.ResourceExplorer,
		AccountID:         "123456789012",
		Region:            "us-east-1",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)

	t.Run("cluster + node group appear in unscoped Search", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("")})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Resources), 3, "control bucket + EKS cluster + node group")
		assert.True(t, rexHasResourceType(out.Resources, "kubernetes:cluster"),
			"EKS cluster must be indexed")
		assert.True(t, rexHasResourceType(out.Resources, "kubernetes:nodegroup"),
			"EKS node group must be indexed")
	})

	t.Run("service:kubernetes narrows to the EKS resources", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("service:kubernetes")})
		require.NoError(t, err)
		assert.Len(t, out.Resources, 2, "cluster + node group, not the bucket")
	})

	t.Run("cluster ARN is EKS-shaped", func(t *testing.T) {
		out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("service:kubernetes")})
		require.NoError(t, err)

		var clusterARN string
		for _, r := range out.Resources {
			if aws.ToString(r.ResourceType) == "kubernetes:cluster" {
				clusterARN = aws.ToString(r.Arn)
			}
		}

		assert.Contains(t, clusterARN, ":eks:")
		assert.Contains(t, clusterARN, ":cluster/prod")
	})
}

func rexHasResourceType(resources []rextypes.Resource, want string) bool {
	for i := range resources {
		if aws.ToString(resources[i].ResourceType) == want {
			return true
		}
	}

	return false
}

func newREXClient(t *testing.T, baseURL string) *rex.Client {
	t.Helper()

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("k", "s", "")),
	)
	if err != nil {
		t.Fatalf("awsconfig: %v", err)
	}

	return rex.NewFromConfig(cfg, func(o *rex.Options) {
		o.BaseEndpoint = aws.String(baseURL)
	})
}
