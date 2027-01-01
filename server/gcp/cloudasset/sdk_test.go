// Real-SDK round-trip test: the live google.golang.org/api/cloudasset/v1
// REST client drives the in-memory handler end-to-end.

package cloudasset_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/cloudasset/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	redisapi "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestSDKCloudAsset(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "my-test-project"

	// Seed inventory across services.
	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "audit-logs"))
	require.NoError(t, cloudP.GCS.PutBucketTagging(ctx, "audit-logs",
		map[string]string{"env": "prod", "team": "security"}))

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "stage-logs"))
	require.NoError(t, cloudP.GCS.PutBucketTagging(ctx, "stage-logs",
		map[string]string{"env": "stage"}))

	require.NoError(t, cloudP.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "events", PartitionKey: "pk"}))
	require.NoError(t, cloudP.Firestore.TagResource(ctx, "events", map[string]string{"env": "prod"}))

	_, err := cloudP.VPC.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		Firestore:         cloudP.Firestore,
		Networking:        cloudP.VPC,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	scope := "projects/" + projectID

	t.Run("searchAllResources returns everything when filter is empty", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Do()
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Results), 4, "expect 2 buckets + 1 table + 1 vpc")
	})

	t.Run("searchAllResources finds the firewall rules", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).AssetTypes("compute.googleapis.com/Firewall").Do()
		require.NoError(t, err)
		require.NotEmpty(t, out.Results, "the rules of the default network")
		assert.Contains(t, out.Results[0].Name, "/firewalls/")
	})

	t.Run("searchAllResources filters by service", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Query("service:storage.googleapis.com").Do()
		require.NoError(t, err)
		assert.Len(t, out.Results, 2)
		for _, r := range out.Results {
			assert.Equal(t, "storage.googleapis.com/Bucket", r.AssetType)
		}
	})

	t.Run("searchAllResources filters by label", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Query("labels.env:prod").Do()
		require.NoError(t, err)
		// audit-logs bucket, events table, and VPC: 3 prod resources.
		assert.Len(t, out.Results, 3)
	})

	t.Run("searchAllResources combines service + label", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Query("service:storage.googleapis.com labels.env:prod").Do()
		require.NoError(t, err)
		assert.Len(t, out.Results, 1)
		assert.Equal(t, "audit-logs", out.Results[0].DisplayName)
	})

	t.Run("searchAllResources: contradiction returns empty", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).
			Query("service:storage.googleapis.com service:firestore.googleapis.com").Do()
		require.NoError(t, err)
		assert.Empty(t, out.Results)
	})

	t.Run("searchAllResources: conflicting label values returns empty", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Query("labels.env:prod labels.env:stage").Do()
		require.NoError(t, err)
		assert.Empty(t, out.Results)
	})

	t.Run("searchAllIamPolicies returns empty (out of scope)", func(t *testing.T) {
		out, err := client.V1.SearchAllIamPolicies(scope).Do()
		require.NoError(t, err)
		assert.Empty(t, out.Results)
	})

	t.Run("assets.list returns full inventory", func(t *testing.T) {
		out, err := client.Assets.List(scope).Do()
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Assets), 4)
	})

	t.Run("assets.list with assetTypes narrows results", func(t *testing.T) {
		out, err := client.Assets.List(scope).
			AssetTypes("firestore.googleapis.com/Database").Do()
		require.NoError(t, err)
		assert.Len(t, out.Assets, 1)
	})

	t.Run("assets.list with multiple assetTypes is any-of", func(t *testing.T) {
		out, err := client.Assets.List(scope).
			AssetTypes("firestore.googleapis.com/Database", "storage.googleapis.com/Bucket").Do()
		require.NoError(t, err)
		// 1 firestore + 2 buckets = 3
		assert.Len(t, out.Assets, 3)
	})

	t.Run("exportAssets returns sync operation with results inline", func(t *testing.T) {
		op, err := client.V1.ExportAssets(scope, exportRequest()).Do()
		require.NoError(t, err)
		assert.True(t, op.Done)
		require.NotNil(t, op.Response)
		assert.Contains(t, string(op.Response), "audit-logs")
	})

	t.Run("returned resource names are GCP-shaped (//service/path)", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).
			Query("assetType:storage.googleapis.com/Bucket").Do()
		require.NoError(t, err)
		require.NotEmpty(t, out.Results)
		for _, r := range out.Results {
			assert.True(t, strings.HasPrefix(r.Name, "//storage.googleapis.com/"),
				"bucket name should start with //storage.googleapis.com/, got %q", r.Name)
		}
	})

	// ----- Feeds CRUD -----
	feedID := "audit-feed"
	feedName := scope + "/feeds/" + feedID

	t.Run("Feeds.Create", func(t *testing.T) {
		created, err := client.Feeds.Create(scope, &cloudasset.CreateFeedRequest{
			FeedId: feedID,
			Feed: &cloudasset.Feed{
				AssetTypes:  []string{"storage.googleapis.com/Bucket"},
				ContentType: "RESOURCE",
				FeedOutputConfig: &cloudasset.FeedOutputConfig{
					PubsubDestination: &cloudasset.PubsubDestination{
						Topic: "projects/" + projectID + "/topics/asset-changes",
					},
				},
			},
		}).Do()
		require.NoError(t, err)
		assert.Equal(t, feedName, created.Name)
	})

	t.Run("Feeds.Create duplicate fails with ALREADY_EXISTS", func(t *testing.T) {
		_, err := client.Feeds.Create(scope, &cloudasset.CreateFeedRequest{
			FeedId: feedID,
			Feed:   validFeed(),
		}).Do()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ALREADY_EXISTS")
	})

	t.Run("Feeds.List includes the new feed", func(t *testing.T) {
		out, err := client.Feeds.List(scope).Do()
		require.NoError(t, err)
		var names []string
		for _, f := range out.Feeds {
			names = append(names, f.Name)
		}
		assert.Contains(t, names, feedName)
	})

	t.Run("Feeds.Get returns the stored feed", func(t *testing.T) {
		got, err := client.Feeds.Get(feedName).Do()
		require.NoError(t, err)
		assert.Equal(t, []string{"storage.googleapis.com/Bucket"}, got.AssetTypes)
	})

	t.Run("Feeds.Patch updates the feed", func(t *testing.T) {
		patched, err := client.Feeds.Patch(feedName, &cloudasset.UpdateFeedRequest{
			Feed: &cloudasset.Feed{
				AssetTypes: []string{
					"storage.googleapis.com/Bucket",
					"firestore.googleapis.com/Database",
				},
			},
		}).Do()
		require.NoError(t, err)
		assert.Len(t, patched.AssetTypes, 2)
	})

	t.Run("Feeds.Delete removes the feed", func(t *testing.T) {
		_, err := client.Feeds.Delete(feedName).Do()
		require.NoError(t, err)

		out, err := client.Feeds.List(scope).Do()
		require.NoError(t, err)
		var names []string
		for _, f := range out.Feeds {
			names = append(names, f.Name)
		}
		assert.NotContains(t, names, feedName)
	})

	t.Run("Feeds.Get on deleted feed returns NOT_FOUND", func(t *testing.T) {
		_, err := client.Feeds.Get(feedName).Do()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "NOT_FOUND")
	})
}

// TestSDKCloudAssetScopeRespected pins the scope fix: searchAllResources reports
// asset names and the project field under the queried scope, not a fixed
// default project.
func TestSDKCloudAssetScopeRespected(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))

	_, _, err := cloudP.GKE.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "prod", Location: "us-central1"})
	require.NoError(t, err)

	// No ProjectID override: the handler's project == the engine account id, so
	// asset self-links embed that project.
	srv := gcpserver.New(gcpserver.Drivers{
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	engineProject := cloudP.ResourceDiscovery.AccountID()
	require.NotEmpty(t, engineProject)

	const queried = "audit-proj"

	out, err := client.V1.SearchAllResources("projects/" + queried).
		Query("assetType:container.googleapis.com/Cluster").Do()
	require.NoError(t, err)
	require.NotEmpty(t, out.Results)

	for _, r := range out.Results {
		assert.Equal(t, "projects/"+queried, r.Project, "project field must reflect the queried scope")
		assert.Contains(t, r.Name, "projects/"+queried+"/", "asset name must be rescoped to the queried project")
		assert.NotContains(t, r.Name, "projects/"+engineProject+"/",
			"asset name must not leak the engine's default project")
	}
}

// TestSDKCloudAssetExportOutputConfig pins the export fix: the requested
// outputConfig is reflected in the operation response instead of a fixed
// placeholder.
func TestSDKCloudAssetExportOutputConfig(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "export-proj"

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "bkt"))

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	const uri = "gs://my-export-bucket/dump.json"

	op, err := client.V1.ExportAssets("projects/"+projectID, &cloudasset.ExportAssetsRequest{
		OutputConfig: &cloudasset.OutputConfig{
			GcsDestination: &cloudasset.GcsDestination{Uri: uri},
		},
	}).Do()
	require.NoError(t, err)
	require.True(t, op.Done)
	require.NotNil(t, op.Response)

	// The response must carry the caller's destination, not "cloudemu://in-memory".
	assert.Contains(t, string(op.Response), uri)
	assert.NotContains(t, string(op.Response), "cloudemu://in-memory")
}

// TestSDKCloudAsset_KubernetesIndexing mirrors the Databricks/Azure precedent
// for the GKE types added in this PR: a cluster and its node pool must be
// retrievable through the real Cloud Asset search/list handler, and an
// assetType filter on the container-service types must actually narrow to them.
func TestSDKCloudAsset_KubernetesIndexing(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "my-test-project"

	_, _, err := cloudP.GKE.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "prod", Location: "us-central1",
	})
	require.NoError(t, err)

	npCount := int64(1)
	_, _, err = cloudP.GKE.CreateNodePool(ctx, "us-central1", "prod", &gkedriver.NodePoolSpec{
		Name: "np-1", InitialNodeCount: &npCount,
	})
	require.NoError(t, err)

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "control-bucket"))

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	scope := "projects/" + projectID

	t.Run("cluster + node pool appear in searchAllResources", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).Do()
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(out.Results), 3, "control bucket + GKE cluster + node pool")

		var haveCluster, haveNodePool bool
		for _, r := range out.Results {
			switch r.AssetType {
			case "container.googleapis.com/Cluster":
				haveCluster = true
			case "container.googleapis.com/NodePool":
				haveNodePool = true
			}
		}

		assert.True(t, haveCluster, "GKE cluster must be indexed")
		assert.True(t, haveNodePool, "GKE node pool must be indexed")
	})

	t.Run("assetType filter narrows to just the cluster", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).
			Query("assetType:container.googleapis.com/Cluster").Do()
		require.NoError(t, err)
		require.Len(t, out.Results, 1, "assetType must narrow to the cluster, not return all rows")
		assert.Equal(t, "container.googleapis.com/Cluster", out.Results[0].AssetType)
		assert.Equal(t, "prod", out.Results[0].DisplayName)
	})

	t.Run("assets.list with GKE assetType narrows", func(t *testing.T) {
		out, err := client.Assets.List(scope).
			AssetTypes("container.googleapis.com/Cluster").Do()
		require.NoError(t, err)
		assert.Len(t, out.Assets, 1)
	})
}

// TestEmptyProjectIDFallsBackToEngine confirms the Phase-3-style fallback:
// callers wiring ResourceDiscovery without ProjectID get the engine's own
// project ID, not a silently-empty handler.
func TestEmptyProjectIDFallsBackToEngine(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "bkt"))

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		// ProjectID intentionally omitted.
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	// Use the engine's accountID as scope; the handler must accept it.
	scope := "projects/" + cloudP.ResourceDiscovery.AccountID()
	out, err := client.V1.SearchAllResources(scope).Do()
	require.NoError(t, err)
	assert.NotEmpty(t, out.Results)
}

// TestSDKCloudAsset_BugFixes pins the three issues called out in the
// PR #198 review so they cannot silently regress.
func TestSDKCloudAsset_BugFixes(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "my-test-project"

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "bkt"))
	require.NoError(t, cloudP.GCS.PutBucketTagging(ctx, "bkt", map[string]string{"env": "prod"}))
	require.NoError(t, cloudP.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "tbl", PartitionKey: "pk"}))

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		Firestore:         cloudP.Firestore,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	scope := "projects/" + projectID

	t.Run("Bug 1: service vs assetType contradiction returns empty", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).
			Query("service:compute.googleapis.com assetType:storage.googleapis.com/Bucket").Do()
		require.NoError(t, err)
		assert.Empty(t, out.Results,
			"compute service + Bucket assetType is impossible — must yield zero")
	})

	t.Run("Bug 1: agreeing service+assetType still returns results", func(t *testing.T) {
		out, err := client.V1.SearchAllResources(scope).
			Query("service:storage.googleapis.com assetType:storage.googleapis.com/Bucket").Do()
		require.NoError(t, err)
		assert.Len(t, out.Results, 1)
	})

	t.Run("Bug 2: Operations.Get returns cached export result", func(t *testing.T) {
		// Trigger an export; caches the operation under its name.
		op, err := client.V1.ExportAssets(scope, exportRequest()).Do()
		require.NoError(t, err)
		require.NotEmpty(t, op.Name, "operation must have a non-empty name to be pollable")

		// Now poll via Operations.Get. Before the fix this 404'd.
		polled, err := client.Operations.Get(op.Name).Do()
		require.NoError(t, err, "Operations.Get must find the cached export op")
		assert.True(t, polled.Done)
		assert.Equal(t, op.Name, polled.Name)
		assert.NotEmpty(t, polled.Response, "polled op must carry the response payload")
	})

	t.Run("Bug 2: Operations.Get on unknown name still 404s", func(t *testing.T) {
		_, err := client.Operations.Get("projects/" + projectID + "/operations/cloudemu-export-bogus").Do()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "NOT_FOUND")
	})

	t.Run("Bug 3: feed id containing '/' is rejected", func(t *testing.T) {
		// Construct a malformed feed name. The SDK's Get builds the URL
		// from the name as-is.
		_, err := client.Feeds.Get(scope + "/feeds/nested/path").Do()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "NOT_FOUND")
	})
}

// TestSDKCloudAsset_BatchGetAssetsHistory fills the coverage gap from the
// review: the endpoint was implemented but not exercised by any test.
func TestSDKCloudAsset_BatchGetAssetsHistory(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "history-test"

	require.NoError(t, cloudP.GCS.CreateBucket(ctx, "h-bkt"))

	srv := gcpserver.New(gcpserver.Drivers{
		Storage:           cloudP.GCS,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	out, err := client.V1.BatchGetAssetsHistory("projects/" + projectID).Do()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(out.Assets), 1,
		"batchGetAssetsHistory should return the current snapshot wrapped in a temporal-asset entry")
	for _, a := range out.Assets {
		require.NotNil(t, a.Window, "each TemporalAsset must carry a window")
		assert.NotEmpty(t, a.Window.StartTime)
	}
}

// TestSDKCloudAssetErrorMessagesOmitCodePrefix guards against the wire error
// message leaking cloudemu's internal cerrors code name (e.g. "NotFound: ...",
// "AlreadyExists: ...") into the message an SDK caller sees. Real Cloud Asset
// never prefixes its error messages with an internal error-taxonomy name.
func TestSDKCloudAssetErrorMessagesOmitCodePrefix(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("errmsg-project", "export-proj", "history-test", "my-test-project"))
	const projectID = "errmsg-project"

	srv := gcpserver.New(gcpserver.Drivers{
		ResourceDiscovery: cloudP.ResourceDiscovery,
		CloudAsset:        cloudP.CloudAsset,
		Operations:        cloudP.Operations,
		ProjectID:         projectID,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := cloudasset.NewService(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	require.NoError(t, err)

	scope := "projects/" + projectID
	feedID := "errmsg-feed"
	feedName := scope + "/feeds/" + feedID

	t.Run("NotFound Feeds.Get", func(t *testing.T) {
		_, err := client.Feeds.Get(feedName).Do()
		require.Error(t, err)

		var gErr *googleapi.Error
		require.True(t, errors.As(err, &gErr), "expected a googleapi.Error, got %T", err)
		assertNoCodePrefix(t, gErr.Message)
	})

	t.Run("AlreadyExists Feeds.Create", func(t *testing.T) {
		_, err := client.Feeds.Create(scope, &cloudasset.CreateFeedRequest{
			FeedId: feedID,
			Feed:   validFeed(),
		}).Do()
		require.NoError(t, err)

		_, err = client.Feeds.Create(scope, &cloudasset.CreateFeedRequest{
			FeedId: feedID,
			Feed:   validFeed(),
		}).Do()
		require.Error(t, err)

		var gErr *googleapi.Error
		require.True(t, errors.As(err, &gErr), "expected a googleapi.Error, got %T", err)
		assertNoCodePrefix(t, gErr.Message)
	})
}

// exportRequest is an export to a Cloud Storage object.
func exportRequest() *cloudasset.ExportAssetsRequest {
	return &cloudasset.ExportAssetsRequest{OutputConfig: &cloudasset.OutputConfig{
		GcsDestination: &cloudasset.GcsDestination{Uri: "gs://exports/assets.json"},
	}}
}

// validFeed has the fields a feed needs.
func validFeed() *cloudasset.Feed {
	return &cloudasset.Feed{
		AssetTypes: []string{"storage.googleapis.com/Bucket"},
		FeedOutputConfig: &cloudasset.FeedOutputConfig{
			PubsubDestination: &cloudasset.PubsubDestination{Topic: "projects/demo/topics/t"},
		},
	}
}

// TestSDKRequiredFields: an export without a destination and a feed without a
// topic or without assets are refused, and a patch cannot take them away.
func TestSDKRequiredFields(t *testing.T) {
	svc := client(t, cloudemu.NewGCP(config.WithGCPProjects("demo")))

	refused := func(what, field string, err error) {
		t.Helper()

		var gErr *googleapi.Error
		if !errors.As(err, &gErr) || gErr.Code != http.StatusBadRequest ||
			!strings.Contains(gErr.Body, "INVALID_ARGUMENT") || !strings.Contains(gErr.Message, field) {
			t.Errorf("%s = %v, want 400 INVALID_ARGUMENT naming %s", what, err, field)
		}
	}

	_, err := svc.V1.ExportAssets("projects/demo", &cloudasset.ExportAssetsRequest{}).Do()
	refused("export without outputConfig", "output_config", err)

	_, err = svc.V1.ExportAssets("projects/demo", &cloudasset.ExportAssetsRequest{OutputConfig: &cloudasset.OutputConfig{}}).Do()
	refused("export without a destination", "gcs_destination", err)

	noTopic, noAssets := validFeed(), validFeed()
	noTopic.FeedOutputConfig, noAssets.AssetTypes = nil, nil

	for what, feed := range map[string]*cloudasset.Feed{"no topic": noTopic, "no assets": noAssets} {
		_, err = svc.Feeds.Create("projects/demo", &cloudasset.CreateFeedRequest{FeedId: "f", Feed: feed}).Do()
		field := "asset_types"
		if what == "no topic" {
			field = "pubsub_destination.topic"
		}

		refused("create with "+what, field, err)
	}

	if _, err = svc.Feeds.Create("projects/demo", &cloudasset.CreateFeedRequest{FeedId: "f", Feed: validFeed()}).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err = svc.Feeds.Patch("projects/demo/feeds/f", &cloudasset.UpdateFeedRequest{
		Feed: &cloudasset.Feed{AssetTypes: []string{}, ForceSendFields: []string{"AssetTypes"}}, UpdateMask: "asset_types",
	}).Do()
	refused("patch that removes the last asset type", "asset_types", err)

	got, err := svc.Feeds.Get("projects/demo/feeds/f").Do()
	if err != nil || len(got.AssetTypes) != 1 {
		t.Fatalf("feed after the refused patch = %+v, %v; want the asset type kept", got, err)
	}
}

// assertNoCodePrefix fails if msg contains one of cloudemu's internal
// canonical error-code names followed by a colon (the shape err.Error()
// produces via *cerrors.Error, as opposed to cerrors.Message(err)).
func assertNoCodePrefix(t *testing.T, msg string) {
	t.Helper()

	for _, prefix := range []string{"NotFound:", "AlreadyExists:", "InvalidArgument:", "FailedPrecondition:", "Internal:"} {
		if strings.Contains(msg, prefix) {
			t.Errorf("wire error message %q leaks internal code prefix %q", msg, prefix)
		}
	}
}

// The providers keep some defaults of a resource in tags of their own. Those
// are no labels, in an answer or in a search.
func TestSDKCloudAssetHidesInternalLabels(t *testing.T) {
	ctx := context.Background()

	const projectID = "my-test-project"

	cloudP := cloudemu.NewGCP(config.WithGCPProjects(projectID))
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudP))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	redis, err := redisapi.NewService(ctx, opts...)
	require.NoError(t, err)

	parent := "projects/" + projectID + "/locations/us-central1"
	_, err = redis.Projects.Locations.Instances.Create(parent, &redisapi.Instance{
		Tier: "BASIC", MemorySizeGb: 1, Labels: map[string]string{"env": "prod"},
	}).InstanceId("cache1").Do()
	require.NoError(t, err)

	client, err := cloudasset.NewService(ctx, opts...)
	require.NoError(t, err)

	out, err := client.V1.SearchAllResources("projects/" + projectID).Query("cache1").Do()
	require.NoError(t, err)
	require.Len(t, out.Results, 1)
	assert.Equal(t, map[string]string{"env": "prod"}, out.Results[0].Labels)

	out, err = client.V1.SearchAllResources("projects/" + projectID).Query("DIRECT_PEERING").Do()
	require.NoError(t, err)
	assert.Empty(t, out.Results)

	op, err := client.V1.ExportAssets("projects/"+projectID, exportRequest()).Do()
	require.NoError(t, err)
	assert.Contains(t, string(op.Response), "cache1")
	assert.NotContains(t, string(op.Response), `"cloudemu:`)
}
