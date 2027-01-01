package kusto_test

import (
	"errors"
	"net/http"

	"context"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestSDKKustoClusterUpdate drives the cluster PATCH (ClustersClient.Update):
// tags are replaced wholesale, sku capacity and a mutable property are
// applied, and the synthesized URIs / run state are preserved.
func TestSDKKustoClusterUpdate(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	createCluster(t, ctx, clusters)

	poller, err := clusters.BeginUpdate(ctx, rgName, clusterName, armkusto.ClusterUpdate{
		Tags: map[string]*string{"team": to.Ptr("data")},
		SKU: &armkusto.AzureSKU{
			Name:     to.Ptr(armkusto.AzureSKUNameStandardD11V2),
			Tier:     to.Ptr(armkusto.AzureSKUTierStandard),
			Capacity: to.Ptr[int32](4),
		},
		Properties: &armkusto.ClusterProperties{EnableStreamingIngest: to.Ptr(true)},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate cluster: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll cluster update: %v", err)
	}

	got, err := clusters.Get(ctx, rgName, clusterName, nil)
	if err != nil {
		t.Fatalf("Get cluster: %v", err)
	}

	// Resource-level tag PATCH replaces the set wholesale: the cluster was
	// created with {env: test}, so after a PATCH of {team: data} only team remains.
	if got.Tags["team"] == nil || *got.Tags["team"] != "data" {
		t.Errorf("tag team = %v, want data", got.Tags["team"])
	}

	if _, ok := got.Tags["env"]; ok {
		t.Errorf("tag env survived a replace PATCH that omitted it: %v", got.Tags["env"])
	}

	if got.SKU == nil || got.SKU.Capacity == nil || *got.SKU.Capacity != 4 {
		t.Errorf("sku capacity = %v, want 4", got.SKU)
	}

	if got.Properties == nil || got.Properties.EnableStreamingIngest == nil || !*got.Properties.EnableStreamingIngest {
		t.Errorf("enableStreamingIngest not applied: %+v", got.Properties)
	}

	// Server-computed fields survive the PATCH.
	assertClusterURIs(t, got.Properties)

	if got.Properties.State == nil || *got.Properties.State != armkusto.StateRunning {
		t.Errorf("state = %v, want Running (preserved)", got.Properties.State)
	}
}

// TestSDKKustoClusterUpdateMissing verifies a PATCH on a missing cluster is a 404.
func TestSDKKustoClusterUpdateMissing(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	_, err = clusters.BeginUpdate(ctx, rgName, "no-such-cluster",
		armkusto.ClusterUpdate{Tags: map[string]*string{"x": to.Ptr("y")}}, nil)
	if err == nil {
		t.Fatal("expected error updating a missing cluster, got nil")
	}
}

// TestSDKKustoDatabaseUpdate drives the database PATCH (DatabasesClient.Update):
// the supplied retention window is applied and the untouched one is preserved.
func TestSDKKustoDatabaseUpdate(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	createCluster(t, ctx, clusters)

	databases, err := armkusto.NewDatabasesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewDatabasesClient: %v", err)
	}

	createDatabase(t, ctx, databases)

	poller, err := databases.BeginUpdate(ctx, rgName, clusterName, dbName, &armkusto.ReadWriteDatabase{
		Kind:       to.Ptr(armkusto.KindReadWrite),
		Properties: &armkusto.ReadWriteDatabaseProperties{HotCachePeriod: to.Ptr("P14D")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate database: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll database update: %v", err)
	}

	got, err := databases.Get(ctx, rgName, clusterName, dbName, nil)
	if err != nil {
		t.Fatalf("Get database: %v", err)
	}

	rw, ok := got.DatabaseClassification.(*armkusto.ReadWriteDatabase)
	if !ok {
		t.Fatalf("database kind = %T, want *ReadWriteDatabase", got.DatabaseClassification)
	}

	if rw.Properties == nil || rw.Properties.HotCachePeriod == nil || *rw.Properties.HotCachePeriod != "P14D" {
		t.Errorf("hotCachePeriod = %v, want P14D", rw.Properties)
	}

	// The retention window not sent in the PATCH must be preserved.
	if rw.Properties.SoftDeletePeriod == nil || *rw.Properties.SoftDeletePeriod != "P30D" {
		t.Errorf("softDeletePeriod = %v, want P30D (preserved)", rw.Properties.SoftDeletePeriod)
	}
}

// TestSDKKustoDatabaseUpdateMissing verifies a PATCH on a missing database is a 404.
func TestSDKKustoDatabaseUpdateMissing(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	createCluster(t, ctx, clusters)

	databases, err := armkusto.NewDatabasesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewDatabasesClient: %v", err)
	}

	_, err = databases.BeginUpdate(ctx, rgName, clusterName, "no-such-db", &armkusto.ReadWriteDatabase{
		Kind:       to.Ptr(armkusto.KindReadWrite),
		Properties: &armkusto.ReadWriteDatabaseProperties{HotCachePeriod: to.Ptr("P1D")},
	}, nil)
	if err == nil {
		t.Fatal("expected error updating a missing database, got nil")
	}
}

// TestSDKKustoClusterNameTakenInSameLocation pins that a cluster name is unique
// per location: a second group cannot claim it in the same location, the owner
// is left unchanged, and a different location may reuse it.
func TestSDKKustoClusterNameTakenInSameLocation(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	createCluster(t, ctx, clusters)
	ensureRG(t, ts, subID, "other-rg")

	_, err = clusters.BeginCreateOrUpdate(ctx, "other-rg", clusterName, armkusto.Cluster{
		Location: to.Ptr("eastus"),
		SKU:      &armkusto.AzureSKU{Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard)},
	}, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusConflict {
		t.Fatalf("create in another group = %v, want a 409 ResponseError", err)
	}

	got, err := clusters.Get(ctx, rgName, clusterName, nil)
	if err != nil {
		t.Fatalf("Get owner: %v", err)
	}

	if *got.Location != "eastus" {
		t.Errorf("owner location = %s, want eastus", *got.Location)
	}

	p, err := clusters.BeginCreateOrUpdate(ctx, "other-rg", clusterName, armkusto.Cluster{
		Location: to.Ptr("westus"),
		SKU:      &armkusto.AzureSKU{Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard)},
	}, nil)
	if err != nil {
		t.Fatalf("create in another location = %v, want success", err)
	}

	if _, err = p.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll: %v", err)
	}

	other, err := clusters.Get(ctx, "other-rg", clusterName, nil)
	if err != nil || *other.Location != "westus" {
		t.Errorf("same-named cluster in the other group = %v, %v", other.Location, err)
	}

	if again, gerr := clusters.Get(ctx, rgName, clusterName, nil); gerr != nil || *again.Location != "eastus" {
		t.Errorf("owner after the second create = %v, %v", again.Location, gerr)
	}
}

// TestSDKKustoClusterLocationCannotChange: neither a PATCH nor a PUT can move an
// existing cluster to another region, which would also dodge the per-location
// name check.
func TestSDKKustoClusterLocationCannotChange(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	createCluster(t, ctx, clusters)
	ensureRG(t, ts, subID, "other-rg")

	sku := &armkusto.AzureSKU{Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard)}

	p, err := clusters.BeginCreateOrUpdate(ctx, "other-rg", clusterName, armkusto.Cluster{Location: to.Ptr("westus"), SKU: sku}, nil)
	if err != nil {
		t.Fatalf("create in westus: %v", err)
	}

	if _, err = p.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll: %v", err)
	}

	var re *azcore.ResponseError

	_, err = clusters.BeginUpdate(ctx, "other-rg", clusterName, armkusto.ClusterUpdate{Location: to.Ptr("eastus")}, nil)
	if !errors.As(err, &re) || re.StatusCode != http.StatusConflict || re.ErrorCode != "InvalidResourceLocation" {
		t.Errorf("PATCH to another location = %v, want 409 InvalidResourceLocation", err)
	}

	_, err = clusters.BeginCreateOrUpdate(ctx, "other-rg", clusterName, armkusto.Cluster{Location: to.Ptr("eastus"), SKU: sku}, nil)
	if !errors.As(err, &re) || re.StatusCode != http.StatusConflict || re.ErrorCode != "InvalidResourceLocation" {
		t.Errorf("PUT to another location = %v, want 409 InvalidResourceLocation", err)
	}

	got, err := clusters.Get(ctx, "other-rg", clusterName, nil)
	if err != nil || *got.Location != "westus" {
		t.Errorf("location after the refused updates = %v, %v, want westus", got.Location, err)
	}

	// The same location, spelled differently, is not a change.
	if _, err = clusters.BeginUpdate(ctx, "other-rg", clusterName, armkusto.ClusterUpdate{Location: to.Ptr("West US")}, nil); err != nil {
		t.Errorf("PATCH with the same location spelled differently = %v, want success", err)
	}
}
