package sql_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKAzureSQLServerEchoesLocation asserts the submitted region round-trips
// instead of leaking an AWS-style default region.
func TestSDKAzureSQLServerEchoesLocation(t *testing.T) {
	servers, _ := newSDKClients(t)
	ctx := context.Background()

	poller, err := servers.BeginCreateOrUpdate(ctx, "rg-1", "loc1", armsql.Server{
		Location: to.Ptr("westus2"),
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "loc1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Server.Location == nil || *got.Server.Location != "westus2" {
		t.Fatalf("server location = %v, want westus2", got.Server.Location)
	}
}

// TestSDKAzureSQLDatabaseEchoesLocationAndTags asserts a database round-trips
// its submitted location and tags.
func TestSDKAzureSQLDatabaseEchoesLocationAndTags(t *testing.T) {
	servers, dbs := newSDKClients(t)
	ctx := context.Background()

	srvPoller, err := servers.BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
		Location: to.Ptr("westus2"),
	}, nil)
	if err != nil {
		t.Fatalf("Server BeginCreateOrUpdate: %v", err)
	}

	if _, err := srvPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Server PollUntilDone: %v", err)
	}

	dbPoller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("westus2"),
		Tags:     map[string]*string{"team": to.Ptr("data")},
		SKU:      &armsql.SKU{Name: to.Ptr("S0")},
	}, nil)
	if err != nil {
		t.Fatalf("DB BeginCreateOrUpdate: %v", err)
	}

	if _, err := dbPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("DB PollUntilDone: %v", err)
	}

	got, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Database.Location == nil || *got.Database.Location != "westus2" {
		t.Fatalf("database location = %v, want westus2", got.Database.Location)
	}

	tag, ok := got.Database.Tags["team"]
	if !ok || tag == nil || *tag != "data" {
		t.Fatalf("database tag team = %v, want data", got.Database.Tags)
	}
}

// TestSDKAzureSQLDatabaseUnderMissingServer asserts a database PUT under a
// never-created server fails with 404 ParentResourceNotFound.
func TestSDKAzureSQLDatabaseUnderMissingServer(t *testing.T) {
	_, dbs := newSDKClients(t)
	ctx := context.Background()

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "ghostsrv", "db1", armsql.Database{
		Location: to.Ptr("westus2"),
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("expected an azcore.ResponseError, got %T: %v", err, err)
	}

	if respErr.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", respErr.StatusCode)
	}

	if respErr.ErrorCode != "ParentResourceNotFound" {
		t.Fatalf("error code = %q, want ParentResourceNotFound", respErr.ErrorCode)
	}
}

func assertSDKTags(t *testing.T, label string, got map[string]*string, want map[string]string) {
	t.Helper()

	actual := make(map[string]string, len(got))
	for k, v := range got {
		if v != nil {
			actual[k] = *v
		}
	}

	if !maps.Equal(actual, want) {
		t.Fatalf("%s tags = %v, want %v", label, actual, want)
	}
}

// TestSDKAzureSQLElasticPoolTags verifies create, get, list, and PATCH tag
// semantics on an elastic pool.
func TestSDKAzureSQLElasticPoolTags(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	ep := cf.NewElasticPoolsClient()

	p, err := ep.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "p1", armsql.ElasticPool{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5"), Capacity: to.Ptr(int32(2))},
		Tags:     map[string]*string{"p": to.Ptr("1"), "keep": to.Ptr("yes")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	created, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	assertSDKTags(t, "create", created.Tags, map[string]string{"p": "1", "keep": "yes"})

	got, err := ep.Get(ctx, "rg-1", "srv1", "p1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertSDKTags(t, "get", got.Tags, map[string]string{"p": "1", "keep": "yes"})

	page, err := ep.NewListByServerPager("rg-1", "srv1", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Fatalf("List: len=%d err=%v", len(page.Value), err)
	}

	assertSDKTags(t, "list", page.Value[0].Tags, map[string]string{"p": "1", "keep": "yes"})

	// PATCH with omitted tags keeps existing tags.
	up, err := ep.BeginUpdate(ctx, "rg-1", "srv1", "p1", armsql.ElasticPoolUpdate{
		Properties: &armsql.ElasticPoolUpdateProperties{MaxSizeBytes: to.Ptr(int64(214748364800))},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate omitted: %v", err)
	}

	res, err := up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone omitted: %v", err)
	}

	assertSDKTags(t, "patch omitted", res.Tags, map[string]string{"p": "1", "keep": "yes"})

	// PATCH with new tags replaces existing tags.
	up, err = ep.BeginUpdate(ctx, "rg-1", "srv1", "p1", armsql.ElasticPoolUpdate{
		Tags: map[string]*string{"p": to.Ptr("2")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate replace: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone replace: %v", err)
	}

	assertSDKTags(t, "patch replace", res.Tags, map[string]string{"p": "2"})

	// PATCH with explicit empty tags clears them.
	up, err = ep.BeginUpdate(ctx, "rg-1", "srv1", "p1", armsql.ElasticPoolUpdate{
		Tags: map[string]*string{},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate clear: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone clear: %v", err)
	}

	assertSDKTags(t, "patch clear", res.Tags, map[string]string{})
}

// TestSDKAzureSQLFailoverGroupTags verifies create, get, list, and PATCH tag
// semantics on a failover group.
func TestSDKAzureSQLFailoverGroupTags(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)

	ctx := context.Background()
	fg := cf.NewFailoverGroupsClient()

	p, err := fg.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "fg1", armsql.FailoverGroup{
		Tags: map[string]*string{"f": to.Ptr("1"), "keep": to.Ptr("yes")},
		Properties: &armsql.FailoverGroupProperties{
			ReadWriteEndpoint: &armsql.FailoverGroupReadWriteEndpoint{
				FailoverPolicy: to.Ptr(armsql.ReadWriteEndpointFailoverPolicyManual),
			},
			PartnerServers: []*armsql.PartnerInfo{{
				ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/servers/srv2"),
			}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	created, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	assertSDKTags(t, "create", created.Tags, map[string]string{"f": "1", "keep": "yes"})

	got, err := fg.Get(ctx, "rg-1", "srv1", "fg1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertSDKTags(t, "get", got.Tags, map[string]string{"f": "1", "keep": "yes"})

	page, err := fg.NewListByServerPager("rg-1", "srv1", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Fatalf("List: len=%d err=%v", len(page.Value), err)
	}

	assertSDKTags(t, "list", page.Value[0].Tags, map[string]string{"f": "1", "keep": "yes"})

	// PATCH with omitted tags keeps existing tags.
	up, err := fg.BeginUpdate(ctx, "rg-1", "srv1", "fg1", armsql.FailoverGroupUpdate{
		Properties: &armsql.FailoverGroupUpdateProperties{
			ReadWriteEndpoint: &armsql.FailoverGroupReadWriteEndpoint{
				FailoverPolicy:                         to.Ptr(armsql.ReadWriteEndpointFailoverPolicyAutomatic),
				FailoverWithDataLossGracePeriodMinutes: to.Ptr(int32(60)),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate omitted: %v", err)
	}

	res, err := up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone omitted: %v", err)
	}

	assertSDKTags(t, "patch omitted", res.Tags, map[string]string{"f": "1", "keep": "yes"})

	// PATCH with new tags replaces existing tags.
	up, err = fg.BeginUpdate(ctx, "rg-1", "srv1", "fg1", armsql.FailoverGroupUpdate{
		Tags: map[string]*string{"f": to.Ptr("2")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate replace: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone replace: %v", err)
	}

	assertSDKTags(t, "patch replace", res.Tags, map[string]string{"f": "2"})

	// PATCH with explicit empty tags clears them.
	up, err = fg.BeginUpdate(ctx, "rg-1", "srv1", "fg1", armsql.FailoverGroupUpdate{
		Tags: map[string]*string{},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate clear: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone clear: %v", err)
	}

	assertSDKTags(t, "patch clear", res.Tags, map[string]string{})
}

func mustCreateManagedInstance(t *testing.T, cf *armsql.ClientFactory) {
	t.Helper()

	ctx := context.Background()

	p, err := cf.NewManagedInstancesClient().BeginCreateOrUpdate(ctx, "rg-1", "mi1", armsql.ManagedInstance{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5"), Tier: to.Ptr("GeneralPurpose")},
		Properties: &armsql.ManagedInstanceProperties{
			AdministratorLogin: to.Ptr("miadmin"),
			VCores:             to.Ptr(int32(4)),
			StorageSizeInGB:    to.Ptr(int32(32)),
			SubnetID:           to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vn/subnets/mi"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("MI BeginCreateOrUpdate: %v", err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("MI PollUntilDone: %v", err)
	}
}

// TestSDKAzureSQLManagedDatabaseTagsAndPatch verifies create, get, list, and
// PATCH (including tag semantics) on a managed database.
func TestSDKAzureSQLManagedDatabaseTagsAndPatch(t *testing.T) {
	cf := newFactory(t)
	mustCreateManagedInstance(t, cf)

	ctx := context.Background()
	mdc := cf.NewManagedDatabasesClient()

	p, err := mdc.BeginCreateOrUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabase{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"a": to.Ptr("b"), "keep": to.Ptr("yes")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	created, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	assertSDKTags(t, "create", created.Tags, map[string]string{"a": "b", "keep": "yes"})

	got, err := mdc.Get(ctx, "rg-1", "mi1", "md1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertSDKTags(t, "get", got.Tags, map[string]string{"a": "b", "keep": "yes"})

	page, err := mdc.NewListByInstancePager("rg-1", "mi1", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Fatalf("List: len=%d err=%v", len(page.Value), err)
	}

	assertSDKTags(t, "list", page.Value[0].Tags, map[string]string{"a": "b", "keep": "yes"})

	// PATCH with omitted tags keeps existing tags.
	up, err := mdc.BeginUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabaseUpdate{}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate omitted: %v", err)
	}

	res, err := up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone omitted: %v", err)
	}

	assertSDKTags(t, "patch omitted", res.Tags, map[string]string{"a": "b", "keep": "yes"})

	// PATCH with new tags replaces existing tags.
	up, err = mdc.BeginUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabaseUpdate{
		Tags: map[string]*string{"c": to.Ptr("d")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate replace: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone replace: %v", err)
	}

	assertSDKTags(t, "patch replace", res.Tags, map[string]string{"c": "d"})

	// PATCH with explicit empty tags clears them.
	up, err = mdc.BeginUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabaseUpdate{
		Tags: map[string]*string{},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate clear: %v", err)
	}

	res, err = up.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone clear: %v", err)
	}

	assertSDKTags(t, "patch clear", res.Tags, map[string]string{})
}

func newSQLAndTagsClients(t *testing.T) (*armsql.ClientFactory, *armresources.TagsClient) {
	t.Helper()

	cloudP := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))
	srv := azureserver.New(azureserver.DriversFrom(cloudP))

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	cf, err := armsql.NewClientFactory("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("sql factory: %v", err)
	}

	tc, err := armresources.NewTagsClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("tags client: %v", err)
	}

	return cf, tc
}

// TestSDKAzureSQLSubresourceGenericTagsAPI exercises Microsoft.Resources/tags/default
// (get, merge, delete key, replace, delete all) on elastic pools, failover
// groups, and managed databases.
func TestSDKAzureSQLSubresourceGenericTagsAPI(t *testing.T) {
	cf, tc := newSQLAndTagsClients(t)
	mustCreateSQLServer(t, cf)
	mustCreateManagedInstance(t, cf)

	ctx := context.Background()

	epPoller, err := cf.NewElasticPoolsClient().BeginCreateOrUpdate(ctx, "rg-1", "srv1", "p1", armsql.ElasticPool{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5")},
		Tags:     map[string]*string{"k1": to.Ptr("v1"), "k2": to.Ptr("v2")},
	}, nil)
	if err != nil {
		t.Fatalf("create pool: %v", err)
	}

	epRes, err := epPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("create pool poll: %v", err)
	}

	fgPoller, err := cf.NewFailoverGroupsClient().BeginCreateOrUpdate(ctx, "rg-1", "srv1", "fg1", armsql.FailoverGroup{
		Tags: map[string]*string{"k1": to.Ptr("v1"), "k2": to.Ptr("v2")},
		Properties: &armsql.FailoverGroupProperties{
			ReadWriteEndpoint: &armsql.FailoverGroupReadWriteEndpoint{
				FailoverPolicy: to.Ptr(armsql.ReadWriteEndpointFailoverPolicyManual),
			},
			PartnerServers: []*armsql.PartnerInfo{{
				ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/servers/srv2"),
			}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create fg: %v", err)
	}

	fgRes, err := fgPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("create fg poll: %v", err)
	}

	mdPoller, err := cf.NewManagedDatabasesClient().BeginCreateOrUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabase{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"k1": to.Ptr("v1"), "k2": to.Ptr("v2")},
	}, nil)
	if err != nil {
		t.Fatalf("create md: %v", err)
	}

	mdRes, err := mdPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("create md poll: %v", err)
	}

	for name, scope := range map[string]string{
		"elasticPool":     *epRes.ID,
		"failoverGroup":   *fgRes.ID,
		"managedDatabase": *mdRes.ID,
	} {
		t.Run(name, func(t *testing.T) {
			verifyGenericTagsAtScope(t, tc, scope)
		})
	}
}

func verifyGenericTagsAtScope(t *testing.T, tc *armresources.TagsClient, scope string) {
	t.Helper()

	ctx := context.Background()

	got, err := tc.GetAtScope(ctx, scope, nil)
	if err != nil {
		t.Fatalf("GetAtScope: %v", err)
	}

	assertSDKTags(t, "initial", got.Properties.Tags, map[string]string{"k1": "v1", "k2": "v2"})

	merged, err := tc.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationMerge),
		Properties: &armresources.Tags{Tags: map[string]*string{"k3": to.Ptr("v3")}},
	}, nil)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}

	assertSDKTags(t, "merge", merged.Properties.Tags, map[string]string{"k1": "v1", "k2": "v2", "k3": "v3"})

	deleted, err := tc.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationDelete),
		Properties: &armresources.Tags{Tags: map[string]*string{"k2": to.Ptr("")}},
	}, nil)
	if err != nil {
		t.Fatalf("Delete key: %v", err)
	}

	assertSDKTags(t, "delete key", deleted.Properties.Tags, map[string]string{"k1": "v1", "k3": "v3"})

	replaced, err := tc.UpdateAtScope(ctx, scope, armresources.TagsPatchResource{
		Operation:  to.Ptr(armresources.TagsPatchOperationReplace),
		Properties: &armresources.Tags{Tags: map[string]*string{"only": to.Ptr("one")}},
	}, nil)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}

	assertSDKTags(t, "replace", replaced.Properties.Tags, map[string]string{"only": "one"})

	if _, err := tc.DeleteAtScope(ctx, scope, nil); err != nil {
		t.Fatalf("DeleteAtScope: %v", err)
	}

	after, err := tc.GetAtScope(ctx, scope, nil)
	if err != nil {
		t.Fatalf("GetAtScope after delete: %v", err)
	}

	assertSDKTags(t, "after delete", after.Properties.Tags, map[string]string{})
}

// A request to a child of a managed database that is not served fails, and does
// not touch the database.
func TestSDKAzureSQLManagedDatabaseChildIsNotTheDatabase(t *testing.T) {
	cf := newFactory(t)
	mustCreateManagedInstance(t, cf)

	ctx := context.Background()
	mdc := cf.NewManagedDatabasesClient()

	p, err := mdc.BeginCreateOrUpdate(ctx, "rg-1", "mi1", "md1", armsql.ManagedDatabase{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"keep": to.Ptr("yes")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	policies := cf.NewManagedBackupShortTermRetentionPoliciesClient()
	policy := armsql.ManagedBackupShortTermRetentionPolicy{
		Properties: &armsql.ManagedBackupShortTermRetentionPolicyProperties{RetentionDays: to.Ptr[int32](7)},
	}

	if _, err := policies.BeginCreateOrUpdate(ctx, "rg-1", "mi1", "md1",
		armsql.ManagedShortTermRetentionPolicyNameDefault, policy, nil); err == nil {
		t.Error("PUT of a retention policy succeeded, want an error")
	}

	if _, err := policies.BeginUpdate(ctx, "rg-1", "mi1", "md1",
		armsql.ManagedShortTermRetentionPolicyNameDefault, policy, nil); err == nil {
		t.Error("PATCH of a retention policy succeeded, want an error")
	}

	got, err := mdc.Get(ctx, "rg-1", "mi1", "md1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertSDKTags(t, "after child requests", got.Tags, map[string]string{"keep": "yes"})
}
