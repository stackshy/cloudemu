package sql_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// newTwoGroupFactory serves Azure SQL with the resource groups rg-1 and rg-2.
func newTwoGroupFactory(t *testing.T) *armsql.ClientFactory {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{SQL: cloudP.SQL}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")
	ensureRG(t, ts, "sub-1", "rg-2")

	cf, err := armsql.NewClientFactory("sub-1", sdkconfig.AzureCredential(), &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}})
	if err != nil {
		t.Fatal(err)
	}

	return cf
}

func wantARMError(t *testing.T, what string, err error, status int, code string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != status || re.ErrorCode != code {
		t.Errorf("%s = %v, want %d %s", what, err, status, code)
	}
}

func mustPutServer(t *testing.T, cf *armsql.ClientFactory, rg, name string) {
	t.Helper()

	p, err := cf.NewServersClient().BeginCreateOrUpdate(context.Background(), rg, name, armsql.Server{
		Location: to.Ptr("eastus"), Properties: &armsql.ServerProperties{AdministratorLogin: to.Ptr("sa1")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

// TestSDKServerNameIsGlobal covers a server name another resource group owns:
// a create fails, and nothing of the owner's server is reachable or changed.
func TestSDKServerNameIsGlobal(t *testing.T) {
	ctx := context.Background()
	cf := newTwoGroupFactory(t)
	servers := cf.NewServersClient()

	mustPutServer(t, cf, "rg-1", "srv")

	_, err := servers.BeginCreateOrUpdate(ctx, "rg-2", "srv", armsql.Server{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"owner": to.Ptr("rg-2")},
	}, nil)
	wantARMError(t, "create in rg-2", err, http.StatusBadRequest, "NameAlreadyExists")

	if err != nil && !strings.Contains(err.Error(), "The name 'srv.database.windows.net' already exists. Choose a different name.") {
		t.Errorf("message = %v", err)
	}

	_, err = servers.Get(ctx, "rg-2", "srv", nil)
	wantARMError(t, "get in rg-2", err, http.StatusNotFound, "ResourceNotFound")

	_, err = servers.BeginUpdate(ctx, "rg-2", "srv", armsql.ServerUpdate{Tags: map[string]*string{"x": to.Ptr("y")}}, nil)
	wantARMError(t, "update in rg-2", err, http.StatusNotFound, "ResourceNotFound")

	_, err = cf.NewFirewallRulesClient().CreateOrUpdate(ctx, "rg-2", "srv", "all", armsql.FirewallRule{
		Properties: &armsql.ServerFirewallRuleProperties{StartIPAddress: to.Ptr("0.0.0.0"), EndIPAddress: to.Ptr("0.0.0.0")},
	}, nil)
	wantARMError(t, "firewall rule in rg-2", err, http.StatusNotFound, "ParentResourceNotFound")

	_, err = cf.NewDatabasesClient().NewListByServerPager("rg-2", "srv", nil).NextPage(ctx)
	wantARMError(t, "databases in rg-2", err, http.StatusNotFound, "ParentResourceNotFound")

	// A delete of something absent succeeds and leaves the owner's server.
	del, err := servers.BeginDelete(ctx, "rg-2", "srv", nil)
	if err != nil {
		t.Fatalf("delete in rg-2: %v", err)
	}

	if _, err := del.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("delete in rg-2: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "srv", nil)
	if err != nil {
		t.Fatalf("owner's server after rg-2 requests: %v", err)
	}

	if len(got.Tags) != 0 {
		t.Errorf("owner's server was changed: tags %v", got.Tags)
	}
}

func TestSDKManagedInstanceListNamesItsOwnGroup(t *testing.T) {
	ctx := context.Background()
	cf := newTwoGroupFactory(t)
	mis := cf.NewManagedInstancesClient()

	p, err := mis.BeginCreateOrUpdate(ctx, "rg-1", "mi", armsql.ManagedInstance{
		Location:   to.Ptr("eastus"),
		Properties: &armsql.ManagedInstanceProperties{SubnetID: to.Ptr("/subscriptions/sub-1/resourceGroups/net/subnets/mi")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	_, err = mis.Get(ctx, "rg-2", "mi", nil)
	wantARMError(t, "get in rg-2", err, http.StatusNotFound, "ResourceNotFound")

	page, err := mis.NewListByResourceGroupPager("rg-2", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 0 {
		t.Errorf("rg-2 lists %d instances, %v", len(page.Value), err)
	}

	all, err := mis.NewListPager(nil).NextPage(ctx)
	if err != nil || len(all.Value) != 1 {
		t.Fatalf("subscription lists %d instances, %v", len(all.Value), err)
	}

	want := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Sql/managedInstances/mi"
	if *all.Value[0].ID != want {
		t.Errorf("id = %s, want %s", *all.Value[0].ID, want)
	}
}

func TestSDKCheckServerName(t *testing.T) {
	ctx := context.Background()
	cf := newTwoGroupFactory(t)
	mustPutServer(t, cf, "rg-1", "srv")

	for name, want := range map[string]string{"free": "", "srv": "AlreadyExists", "Bad_Name": "Invalid"} {
		res, err := cf.NewServersClient().CheckNameAvailability(ctx, armsql.CheckNameAvailabilityRequest{
			Name: to.Ptr(name), Type: to.Ptr("Microsoft.Sql/servers"),
		}, nil)
		if err != nil {
			t.Fatal(err)
		}

		reason := ""
		if res.Reason != nil {
			reason = string(*res.Reason)
		}

		if *res.Available != (want == "") || reason != want {
			t.Errorf("%s: available=%v reason=%q, want reason %q", name, *res.Available, reason, want)
		}
	}
}

// TestSDKConcurrentRetentionUpdates sends two PATCH requests that each set one
// field. Both must take effect.
func TestSDKConcurrentRetentionUpdates(t *testing.T) {
	ctx := context.Background()
	cf := newTwoGroupFactory(t)
	mustPutServer(t, cf, "rg-1", "srv")

	db, err := cf.NewDatabasesClient().BeginCreateOrUpdate(ctx, "rg-1", "srv", "db", armsql.Database{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	str := cf.NewBackupShortTermRetentionPoliciesClient()

	put := func(days int32, hours armsql.DiffBackupIntervalInHours) {
		_, err := str.BeginCreateOrUpdate(ctx, "rg-1", "srv", "db", armsql.ShortTermRetentionPolicyNameDefault,
			armsql.BackupShortTermRetentionPolicy{Properties: &armsql.BackupShortTermRetentionPolicyProperties{
				RetentionDays: &days, DiffBackupIntervalInHours: &hours}}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}

	patch := func(p *armsql.BackupShortTermRetentionPolicyProperties) {
		_, err := str.BeginUpdate(ctx, "rg-1", "srv", "db", armsql.ShortTermRetentionPolicyNameDefault,
			armsql.BackupShortTermRetentionPolicy{Properties: p}, nil)
		if err != nil {
			t.Error(err)
		}
	}

	for range 300 {
		put(7, armsql.DiffBackupIntervalInHoursTwelve)

		var wg sync.WaitGroup

		wg.Go(func() { patch(&armsql.BackupShortTermRetentionPolicyProperties{RetentionDays: to.Ptr[int32](21)}) })
		wg.Go(func() {
			patch(&armsql.BackupShortTermRetentionPolicyProperties{
				DiffBackupIntervalInHours: to.Ptr(armsql.DiffBackupIntervalInHoursTwentyFour)})
		})
		wg.Wait()

		got, err := str.Get(ctx, "rg-1", "srv", "db", armsql.ShortTermRetentionPolicyNameDefault, nil)
		if err != nil {
			t.Fatal(err)
		}

		if d, h := *got.Properties.RetentionDays, *got.Properties.DiffBackupIntervalInHours; d != 21 || h != 24 {
			t.Fatalf("after both patches = %d days, %d hours, want 21 and 24", d, h)
		}
	}
}

func TestSDKRetentionErrors(t *testing.T) {
	ctx := context.Background()
	cf := newTwoGroupFactory(t)
	mustPutServer(t, cf, "rg-1", "srv")

	db, err := cf.NewDatabasesClient().BeginCreateOrUpdate(ctx, "rg-1", "srv", "db", armsql.Database{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	ltr := cf.NewLongTermRetentionPoliciesClient()

	for _, tc := range []struct {
		props armsql.BaseLongTermRetentionPolicyProperties
		code  string
	}{
		{armsql.BaseLongTermRetentionPolicyProperties{WeeklyRetention: to.Ptr("soon")}, "LongTermRetentionPolicyInvalid"},
		{armsql.BaseLongTermRetentionPolicyProperties{YearlyRetention: to.Ptr("P1Y")}, "LongTermRetentionMissingWeekOfYear"},
	} {
		_, err := ltr.BeginCreateOrUpdate(ctx, "rg-1", "srv", "db", armsql.LongTermRetentionPolicyNameDefault,
			armsql.LongTermRetentionPolicy{Properties: &tc.props}, nil)
		wantARMError(t, tc.code, err, http.StatusBadRequest, tc.code)
	}

	_, err = cf.NewFirewallRulesClient().CreateOrUpdate(ctx, "rg-1", "srv", "r", armsql.FirewallRule{
		Properties: &armsql.ServerFirewallRuleProperties{StartIPAddress: to.Ptr("10.0.0.9"), EndIPAddress: to.Ptr("10.0.0.1")},
	}, nil)
	wantARMError(t, "reversed range", err, http.StatusBadRequest, "FirewallRuleInvalidRange")
}
