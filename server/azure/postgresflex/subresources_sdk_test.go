package postgresflex_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func mustCreateServer(t *testing.T, opts *arm.ClientOptions) {
	t.Helper()

	ctx := context.Background()

	servers, err := armpostgresqlflexibleservers.NewServersClient(subID, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewServersClient: %v", err)
	}

	poller, err := servers.BeginCreate(ctx, "rg-1", "srv1", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Create PollUntilDone: %v", err)
	}
}

func TestSDKPostgresFlexDatabases(t *testing.T) {
	opts := newClientOpts(t)
	mustCreateServer(t, opts)

	ctx := context.Background()

	dbs, err := armpostgresqlflexibleservers.NewDatabasesClient(subID, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewDatabasesClient: %v", err)
	}

	poller, err := dbs.BeginCreate(ctx, "rg-1", "srv1", "appdb", armpostgresqlflexibleservers.Database{
		Properties: &armpostgresqlflexibleservers.DatabaseProperties{
			Charset:   to.Ptr("UTF8"),
			Collation: to.Ptr("en_US.utf8"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db create PollUntilDone: %v", err)
	}

	got, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Properties == nil || got.Properties.Charset == nil || *got.Properties.Charset != "UTF8" {
		t.Fatalf("charset: got %v, want UTF8", got.Properties)
	}

	// GET on the default postgres database succeeds on a new server: Azure
	// creates postgres and azure_maintenance with every server.
	pg, err := dbs.Get(ctx, "rg-1", "srv1", "postgres", nil)
	if err != nil {
		t.Fatalf("Get postgres: %v", err)
	}
	if pg.Name == nil || *pg.Name != "postgres" {
		t.Errorf("postgres name: got %v, want postgres", pg.Name)
	}
	if pg.ID == nil || !strings.HasSuffix(*pg.ID, "/databases/postgres") {
		t.Errorf("postgres ID: got %v, want the databases child path", pg.ID)
	}
	if pg.Properties == nil || pg.Properties.Charset == nil || *pg.Properties.Charset != "UTF8" ||
		pg.Properties.Collation == nil || *pg.Properties.Collation != "en_US.utf8" {
		t.Errorf("postgres properties: got %+v, want UTF8 / en_US.utf8", pg.Properties)
	}

	pager := dbs.NewListByServerPager("rg-1", "srv1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	// The list holds appdb plus the two default databases.
	names := make(map[string]bool, len(page.Value))
	for _, db := range page.Value {
		if db.Name != nil {
			names[*db.Name] = true
		}
	}
	for _, want := range []string{"postgres", "azure_maintenance", "appdb"} {
		if !names[want] {
			t.Errorf("database %q missing from list; got %v", want, names)
		}
	}

	delPoller, err := dbs.BeginDelete(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db delete PollUntilDone: %v", err)
	}

	if _, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil); err == nil {
		t.Fatal("expected NotFound after database delete")
	}
}

func TestSDKPostgresFlexFirewallRules(t *testing.T) {
	opts := newClientOpts(t)
	mustCreateServer(t, opts)

	ctx := context.Background()

	fw, err := armpostgresqlflexibleservers.NewFirewallRulesClient(subID, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewFirewallRulesClient: %v", err)
	}

	poller, err := fw.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "office", armpostgresqlflexibleservers.FirewallRule{
		Properties: &armpostgresqlflexibleservers.FirewallRuleProperties{
			StartIPAddress: to.Ptr("10.0.0.1"),
			EndIPAddress:   to.Ptr("10.0.0.255"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("fw create PollUntilDone: %v", err)
	}

	got, err := fw.Get(ctx, "rg-1", "srv1", "office", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Properties == nil || got.Properties.StartIPAddress == nil || *got.Properties.StartIPAddress != "10.0.0.1" {
		t.Fatalf("start ip: got %v, want 10.0.0.1", got.Properties)
	}

	pager := fw.NewListByServerPager("rg-1", "srv1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d rules, want 1", len(page.Value))
	}

	delPoller, err := fw.BeginDelete(ctx, "rg-1", "srv1", "office", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("fw delete PollUntilDone: %v", err)
	}

	if _, err := fw.Get(ctx, "rg-1", "srv1", "office", nil); err == nil {
		t.Fatal("expected NotFound after firewall rule delete")
	}
}

func TestSDKPostgresFlexConfigurations(t *testing.T) {
	opts := newClientOpts(t)
	mustCreateServer(t, opts)

	ctx := context.Background()

	conf, err := armpostgresqlflexibleservers.NewConfigurationsClient(subID, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewConfigurationsClient: %v", err)
	}

	poller, err := conf.BeginUpdate(ctx, "rg-1", "srv1", "max_connections", armpostgresqlflexibleservers.Configuration{
		Properties: &armpostgresqlflexibleservers.ConfigurationProperties{
			Value: to.Ptr("200"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("config update PollUntilDone: %v", err)
	}

	got, err := conf.Get(ctx, "rg-1", "srv1", "max_connections", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Properties == nil || got.Properties.Value == nil || *got.Properties.Value != "200" {
		t.Fatalf("value: got %v, want 200", got.Properties)
	}

	pager := conf.NewListByServerPager("rg-1", "srv1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	// List returns the full parameter catalog with the override applied.
	if len(page.Value) < 1 {
		t.Fatalf("got %d configurations, want the catalog", len(page.Value))
	}

	var sawOverride bool
	for _, c := range page.Value {
		if c.Name != nil && *c.Name == "max_connections" &&
			c.Properties != nil && c.Properties.Value != nil && *c.Properties.Value == "200" {
			sawOverride = true
		}
	}

	if !sawOverride {
		t.Error("max_connections override missing from catalog list")
	}
}
