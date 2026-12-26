// Real-SDK round-trip test: the live azure-sdk-for-go
// armresourcegraph client drives the in-memory handler end-to-end.

package resourcegraph_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	aksdriver "github.com/stackshy/cloudemu/v2/services/aks/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type fakeCred struct{}

func (fakeCred) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

func TestSDKResourceGraph(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "audit-logs"))
	require.NoError(t, cloudP.BlobStorage.PutBucketTagging(ctx, "audit-logs",
		map[string]string{"env": "prod", "team": "security"}))

	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "stage-logs"))
	require.NoError(t, cloudP.BlobStorage.PutBucketTagging(ctx, "stage-logs",
		map[string]string{"env": "stage"}))

	require.NoError(t, cloudP.CosmosDB.CreateTable(ctx, dbdriver.TableConfig{Name: "events", PartitionKey: "pk"}))
	require.NoError(t, cloudP.CosmosDB.TagResource(ctx, "events", map[string]string{"env": "prod"}))

	_, err := cloudP.VNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	srv := azureserver.New(azureserver.Drivers{
		BlobStorage:       cloudP.BlobStorage,
		CosmosDB:          cloudP.CosmosDB,
		Network:           cloudP.VNet,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	t.Run("query all resources", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)

		data, ok := out.Data.([]any)
		require.True(t, ok, "expected []any data, got %T", out.Data)
		assert.GreaterOrEqual(t, len(data), 4, "expect 2 buckets + 1 table + 1 vnet")
	})

	t.Run("filter by type", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.storage/storageaccounts'"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 2, "two storage accounts")
	})

	t.Run("filter by type and tag", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.storage/storageaccounts' | where tags['env'] == 'prod'"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 1)

		row := data[0].(map[string]any)
		assert.Equal(t, "audit-logs", row["name"])
		assert.Equal(t, "microsoft.storage/storageaccounts", row["type"])

		tags := row["tags"].(map[string]any)
		assert.Equal(t, "prod", tags["env"])
	})

	t.Run("case-insensitive type match", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type =~ 'Microsoft.Network/VirtualNetworks'"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 1, "the one VNet we seeded")
	})

	t.Run("single-tenant: any scoped subscription sees the estate, rendered under it", func(t *testing.T) {
		// The emulator serves one estate and the management plane accepts any
		// subscription on create (echoing it into the resource id). So a scoped
		// Resource Graph query returns that estate rendered under whichever
		// subscription the caller used: "create under sub X, discover under
		// sub X" stays consistent for a real client that picked its own GUID.
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query:         to.Ptr("Resources"),
			Subscriptions: []*string{to.Ptr("00000000-0000-0000-0000-000000000000")},
		}, nil)
		require.NoError(t, err)
		require.NotZero(t, *out.TotalRecords, "the estate is visible under the requested subscription")

		row := out.Data.([]any)[0].(map[string]any)
		assert.Equal(t, "00000000-0000-0000-0000-000000000000", row["subscriptionId"],
			"resources are stamped with the subscription the query scoped to")
		assert.Contains(t, row["id"].(string), "/subscriptions/00000000-0000-0000-0000-000000000000/",
			"the resource id is rewritten under the requested subscription")
	})

	t.Run("limit clause caps results", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | limit 1"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 1)
	})

	t.Run("$top option caps results", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources"),
			Options: &armresourcegraph.QueryRequestOptions{
				Top: to.Ptr(int32(2)),
			},
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 2)
	})

	t.Run("returned resource IDs are Azure-shaped", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.network/virtualnetworks'"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		require.Len(t, data, 1)

		row := data[0].(map[string]any)
		id := row["id"].(string)
		assert.Contains(t, id, "/subscriptions/123456789012/")
		assert.Contains(t, id, "Microsoft.Network")
		assert.Equal(t, "123456789012", row["subscriptionId"])
	})
}

// TestSDKResourceGraph_ResourceFields pins issue #315: Resource Graph rows must
// carry resource-type-specific fields (VM sku.name; managed-disk rows with
// sku.name, properties.diskSizeGB, and managedBy) so a real discovery + cost
// consumer can price SKU/size-sensitive resources offline.
func TestSDKResourceGraph_ResourceFields(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	insts, err := cloudP.VirtualMachines.RunInstances(ctx,
		computedriver.InstanceConfig{InstanceType: "Standard_D2s_v3"}, 1)
	require.NoError(t, err)
	require.Len(t, insts, 1)

	vol, err := cloudP.VirtualMachines.CreateVolume(ctx,
		computedriver.VolumeConfig{Size: 4, VolumeType: "Premium_LRS"})
	require.NoError(t, err)
	require.NoError(t, cloudP.VirtualMachines.AttachVolume(ctx, vol.ID, insts[0].ID, "/dev/sda"))

	srv := azureserver.New(azureserver.Drivers{
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
		Query: to.Ptr("Resources | where type in~ ('microsoft.compute/virtualmachines'," +
			"'microsoft.compute/disks') | project id,name,type,location,resourceGroup,managedBy,properties,sku,tags,zones"),
	}, nil)
	require.NoError(t, err)

	data := out.Data.([]any)
	require.Len(t, data, 2, "expect the VM and its disk")

	vm := findRowByType(t, data, "microsoft.compute/virtualmachines")
	disk := findRowByType(t, data, "microsoft.compute/disks")

	// VM: sku.name is the VM size; id is an ARM-shaped resource id.
	assert.Equal(t, "Standard_D2s_v3", vm["sku"].(map[string]any)["name"])
	assert.Contains(t, vm["id"], "/providers/Microsoft.Compute/virtualMachines/")
	assert.Equal(t, insts[0].ID, vm["name"], "name is the short resource name")

	// Disk: sku.name = tier, properties.diskSizeGB = provisioned size, managedBy
	// = the owning VM's id (JSON numbers decode as float64).
	assert.Equal(t, "Premium_LRS", disk["sku"].(map[string]any)["name"])
	assert.EqualValues(t, 4, disk["properties"].(map[string]any)["diskSizeGB"])
	assert.Equal(t, vm["id"], disk["managedBy"], "disk managedBy links to the VM id")
}

// TestSDKResourceGraph_FlexServerFields proves the generic attribute mechanism
// is not VM/disk-specific: a PostgreSQL Flexible Server projects its compute
// SKU and HA mode through the same slots, rendered the same way.
func TestSDKResourceGraph_FlexServerFields(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	_, err := cloudP.PostgresFlex.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg-flex-1", InstanceClass: "Standard_D2ds_v5", AllocatedStorage: 128, MultiAZ: true,
	})
	require.NoError(t, err)

	srv := azureserver.New(azureserver.Drivers{
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
		Query: to.Ptr("Resources | where type =~ 'microsoft.dbforpostgresql/flexibleservers'"),
	}, nil)
	require.NoError(t, err)

	data := out.Data.([]any)
	require.Len(t, data, 1)

	row := data[0].(map[string]any)
	assert.Equal(t, "Standard_D2ds_v5", row["sku"].(map[string]any)["name"])

	props := row["properties"].(map[string]any)
	assert.Equal(t, "ZoneRedundant", props["highAvailability"].(map[string]any)["mode"])
	assert.EqualValues(t, 128, props["storage"].(map[string]any)["storageSizeGB"])
}

func findRowByType(t *testing.T, data []any, typ string) map[string]any {
	t.Helper()

	for _, d := range data {
		row := d.(map[string]any)
		if row["type"] == typ {
			return row
		}
	}

	t.Fatalf("no row of type %q in %v", typ, data)

	return nil
}

// TestSDKResourceGraph_DatabricksIndexing pins issue #225: Databricks ARM
// workspaces must appear in Resource Graph results (they are wired as a
// service driver but were not fed into the discovery inventory), and the
// `where type in~ (...)` case-insensitive in-list predicate must actually
// filter instead of returning every row.
func TestSDKResourceGraph_DatabricksIndexing(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	_, err := cloudP.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
		Name: "ws-1", ResourceGroup: "rg-1", Location: "eastus", SKUName: "premium",
		ManagedResourceGroupID: "/subscriptions/123456789012/resourceGroups/databricks-rg-1",
		Tags:                   map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "control-bucket"))

	srv := azureserver.New(azureserver.Drivers{
		Databricks:          cloudP.Databricks,
		DatabricksDataPlane: cloudP.Databricks,
		BlobStorage:         cloudP.BlobStorage,
		ResourceDiscovery:   cloudP.ResourceDiscovery,
		SubscriptionID:      "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	t.Run("workspace appears in bare Resources query", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 2, "control bucket + databricks workspace")
		assert.True(t, rowsHaveType(data, "microsoft.databricks/workspaces"),
			"databricks workspace must be indexed alongside storage")
	})

	t.Run("type in~ filters to just the workspace", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type in~ ('microsoft.databricks/workspaces') | project id, name, type"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		require.Len(t, data, 1, "in~ must narrow to the workspace, not return all rows")

		row := data[0].(map[string]any)
		assert.Equal(t, "ws-1", row["name"])
		assert.Equal(t, "microsoft.databricks/workspaces", row["type"])
	})

	t.Run("type in~ with multiple types returns both", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type in~ ('microsoft.databricks/workspaces', 'microsoft.storage/storageaccounts')"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 2)
	})

	t.Run("type in~ with an unmodeled type matches none, not all", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type in~ ('microsoft.keyvault/vaults')"),
		}, nil)
		require.NoError(t, err)
		assert.EqualValues(t, 0, *out.TotalRecords, "an unmapped type must not widen to the whole inventory")
	})

	t.Run("type == an unmodeled type matches none, not all", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.keyvault/vaults'"),
		}, nil)
		require.NoError(t, err)
		assert.EqualValues(t, 0, *out.TotalRecords)
	})
}

// TestSDKResourceGraph_KubernetesIndexing mirrors the Databricks precedent for
// the AKS types added in this PR: a managed cluster and its agent pool must be
// retrievable through the real Resource Graph query handler, and a
// `type ==`/`in~` predicate on the ARM container-service types must actually
// filter to them rather than return every row (or none).
func TestSDKResourceGraph_KubernetesIndexing(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	_, err := cloudP.AKS.CreateOrUpdateCluster(ctx, aksdriver.ClusterInput{
		ResourceGroup: "rg-1", Name: "prod", Location: "eastus",
		Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	_, err = cloudP.AKS.CreateOrUpdateAgentPool(ctx, "rg-1", "prod", aksdriver.AgentPoolInput{
		Name: "ap-1", Count: to.Ptr[int32](1),
	})
	require.NoError(t, err)

	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "control-bucket"))

	srv := azureserver.New(azureserver.Drivers{
		BlobStorage:       cloudP.BlobStorage,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	t.Run("cluster + agent pool appear in bare Resources query", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.Len(t, data, 3, "control bucket + AKS cluster + agent pool")
		assert.True(t, rowsHaveType(data, "microsoft.containerservice/managedclusters"),
			"AKS cluster must be indexed")
		assert.True(t, rowsHaveType(data, "microsoft.containerservice/managedclusters/agentpools"),
			"AKS agent pool must be indexed")
	})

	t.Run("type == managedclusters narrows to the cluster", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.containerservice/managedclusters' | project id, name, type"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		require.Len(t, data, 1, "must narrow to the one cluster, not all rows")

		row := data[0].(map[string]any)
		assert.Equal(t, "prod", row["name"])
		assert.Equal(t, "microsoft.containerservice/managedclusters", row["type"])
	})

	t.Run("cluster id is ARM-shaped with its own resource group", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.containerservice/managedclusters'"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		require.Len(t, data, 1)

		id := data[0].(map[string]any)["id"].(string)
		assert.Contains(t, id, "/subscriptions/123456789012/")
		assert.Contains(t, id, "resourceGroups/rg-1/")
		assert.Contains(t, id, "Microsoft.ContainerService")
	})

	t.Run("type == an unmodeled type matches none, not all", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.keyvault/vaults'"),
		}, nil)
		require.NoError(t, err)
		assert.EqualValues(t, 0, *out.TotalRecords)
	})
}

func rowsHaveType(data []any, want string) bool {
	for _, d := range data {
		if row, ok := d.(map[string]any); ok && row["type"] == want {
			return true
		}
	}

	return false
}

func newResourceGraphClient(t *testing.T, ts *httptest.Server) *armresourcegraph.Client {
	t.Helper()

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: ts.URL,
				Audience: "https://management.azure.com",
			},
		},
	}

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	cf, err := armresourcegraph.NewClientFactory(fakeCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	return cf.NewClient()
}

// TestSDKResourceGraph_BugFixes pins the three issues called out in the
// PR #197 review so they cannot silently regress.
func TestSDKResourceGraph_BugFixes(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	require.NoError(t, cloudP.BlobStorage.CreateBucket(ctx, "bkt"))
	require.NoError(t, cloudP.BlobStorage.PutBucketTagging(ctx, "bkt",
		map[string]string{"env": "prod"}))

	_, err := cloudP.VNet.CreateVPC(ctx, netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{"env": "prod"},
	})
	require.NoError(t, err)

	t.Run("Bug 1: contradictory type filters return empty (AND, not OR)", func(t *testing.T) {
		srv := azureserver.New(azureserver.Drivers{
			BlobStorage:       cloudP.BlobStorage,
			Network:           cloudP.VNet,
			ResourceDiscovery: cloudP.ResourceDiscovery,
			SubscriptionID:    "123456789012",
		})
		ts := httptest.NewTLSServer(srv)
		t.Cleanup(ts.Close)

		client := newResourceGraphClient(t, ts)
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type == 'microsoft.compute/virtualmachines' | where type == 'microsoft.storage/storageaccounts'"),
		}, nil)
		require.NoError(t, err)
		assert.EqualValues(t, 0, *out.TotalRecords, "AND of two distinct types must yield zero")
	})

	t.Run("Bug 1: conflicting tag values for same key return empty", func(t *testing.T) {
		srv := azureserver.New(azureserver.Drivers{
			BlobStorage:       cloudP.BlobStorage,
			Network:           cloudP.VNet,
			ResourceDiscovery: cloudP.ResourceDiscovery,
			SubscriptionID:    "123456789012",
		})
		ts := httptest.NewTLSServer(srv)
		t.Cleanup(ts.Close)

		client := newResourceGraphClient(t, ts)
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where tags['env'] == 'prod' | where tags['env'] == 'stage'"),
		}, nil)
		require.NoError(t, err)
		assert.EqualValues(t, 0, *out.TotalRecords)
	})

	t.Run("Bug 3: empty SubscriptionID falls back to engine.AccountID", func(t *testing.T) {
		// Wire the server WITHOUT explicit SubscriptionID. Scoped queries
		// for the engine's account ID should still work.
		srv := azureserver.New(azureserver.Drivers{
			BlobStorage:       cloudP.BlobStorage,
			Network:           cloudP.VNet,
			ResourceDiscovery: cloudP.ResourceDiscovery,
			// SubscriptionID intentionally omitted.
		})
		ts := httptest.NewTLSServer(srv)
		t.Cleanup(ts.Close)

		client := newResourceGraphClient(t, ts)
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query:         to.Ptr("Resources"),
			Subscriptions: []*string{to.Ptr(cloudP.ResourceDiscovery.AccountID())},
		}, nil)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, *out.TotalRecords, int64(1),
			"with SubscriptionID omitted, the handler must fall back to engine.AccountID() so scoped queries still match")
	})

	t.Run("Bug 2: /resources prefix does not shadow /resourcesHistory routing", func(t *testing.T) {
		// Smoke-test the shadow case via the real client: ResourcesHistory
		// must route to its own handler (which delegates back to
		// queryResources today, but the dispatch path is distinct).
		srv := azureserver.New(azureserver.Drivers{
			BlobStorage:       cloudP.BlobStorage,
			Network:           cloudP.VNet,
			ResourceDiscovery: cloudP.ResourceDiscovery,
			SubscriptionID:    "123456789012",
		})
		ts := httptest.NewTLSServer(srv)
		t.Cleanup(ts.Close)

		client := newResourceGraphClient(t, ts)
		out, err := client.ResourcesHistory(ctx, armresourcegraph.ResourcesHistoryRequest{
			Query: to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)
		require.NotNil(t, out)
	})
}

func TestSDKResourceGraph_SQLIndexing(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	if _, err := cloudP.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "srv1", MasterUsername: "admin", EngineVersion: "12.0",
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := cloudP.SQL.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{
		Name: "mi1", SubnetID: "/subscriptions/123456789012/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vn/subnets/mi",
	}); err != nil {
		t.Fatalf("CreateManagedInstance: %v", err)
	}

	srv := azureserver.New(azureserver.Drivers{
		SQL:               cloudP.SQL,
		MySQLFlex:         cloudP.MySQLFlex,
		PostgresFlex:      cloudP.PostgresFlex,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	client := newResourceGraphClient(t, ts)

	t.Run("logical server and managed instance are indexed", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		assert.True(t, rowsHaveType(data, "microsoft.sql/servers"), "logical server must be indexed")
		assert.True(t, rowsHaveType(data, "microsoft.sql/managedinstances"), "managed instance must be indexed")
	})

	t.Run("type filter narrows to the managed instance", func(t *testing.T) {
		out, err := client.Resources(ctx, armresourcegraph.QueryRequest{
			Query: to.Ptr("Resources | where type =~ 'microsoft.sql/managedinstances' | project id, name, type"),
		}, nil)
		require.NoError(t, err)

		data := out.Data.([]any)
		require.Len(t, data, 1)

		row := data[0].(map[string]any)
		assert.Equal(t, "mi1", row["name"])
		assert.Equal(t, "microsoft.sql/managedinstances", row["type"])
	})
}
