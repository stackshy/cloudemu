package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"

	"github.com/stackshy/cloudemu/contrib/realengine/internal/rtest"
	"github.com/stackshy/cloudemu/contrib/realengine/postgres"
	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestAzurePostgresFlexReplicaE2E runs a server through read replicas, a taken
// name, password changes, a promotion and deletes, and checks after each step
// what a real Postgres client can still do.
func TestAzurePostgresFlexReplicaE2E(t *testing.T) {
	eng := postgres.New(0)
	t.Cleanup(func() { _ = eng.Close() })

	cloudP := cloudemu.NewAzure(config.WithDatabaseEngine(eng))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{PostgresFlex: cloudP.PostgresFlex}))
	t.Cleanup(ts.Close)

	rtest.CreateResourceGroup(t, ts, "sub-1", "rg-1")
	rtest.CreateResourceGroup(t, ts, "sub-1", "rg-2")

	client, err := armpostgresqlflexibleservers.NewServersClient("sub-1", rtest.AzureFakeCred{}, rtest.ARMOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	create := func(rg, name string, props *armpostgresqlflexibleservers.ServerProperties) error {
		p, err := client.BeginCreate(ctx, rg, name,
			armpostgresqlflexibleservers.Server{Location: to.Ptr("eastus"), Properties: props, SKU: &armpostgresqlflexibleservers.SKU{
				Name: to.Ptr("Standard_D2s_v3"), Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
			}}, nil)
		if err == nil {
			_, err = p.PollUntilDone(ctx, nil)
		}

		return err
	}

	// count connects to the database of the main server on the given server's host.
	count := func(server, password string) (int, error) {
		got, err := client.Get(ctx, "rg-1", server, nil)
		if err != nil {
			return 0, err
		}

		db, err := sql.Open("postgres", fmt.Sprintf("host=%s port=5432 user=pgadmin password=%s dbname=main sslmode=disable",
			*got.Properties.FullyQualifiedDomainName, password))
		if err != nil {
			return 0, err
		}
		defer db.Close()

		if _, err := db.Exec("CREATE TABLE IF NOT EXISTS t AS SELECT 1 AS id"); err != nil {
			return 0, err
		}

		var n int
		err = db.QueryRow("SELECT count(*) FROM t").Scan(&n)

		return n, err
	}

	want := func(when, server, password string) {
		t.Helper()

		if n, err := count(server, password); err != nil || n != 1 {
			t.Errorf("%s: %s has %d rows, %v", when, server, n, err)
		}
	}

	main := &armpostgresqlflexibleservers.ServerProperties{
		AdministratorLogin: to.Ptr("pgadmin"), AdministratorLoginPassword: to.Ptr("0ldPassw0rd"),
	}
	if err := create("rg-1", "main", main); err != nil {
		t.Fatal(err)
	}

	want("created", "main", "0ldPassw0rd")

	replica := &armpostgresqlflexibleservers.ServerProperties{
		CreateMode:             to.Ptr(armpostgresqlflexibleservers.CreateMode("Replica")),
		SourceServerResourceID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/flexibleServers/main"),
	}
	for _, name := range []string{"copy", "copy2"} {
		if err := create("rg-1", name, replica); err != nil {
			t.Fatal(err)
		}
	}

	want("replica", "copy", "0ldPassw0rd")

	if err := create("rg-2", "main", &armpostgresqlflexibleservers.ServerProperties{
		AdministratorLogin: to.Ptr("pgadmin"), AdministratorLoginPassword: to.Ptr("0therPassw0rd"),
	}); err == nil {
		t.Error("a taken name was accepted")
	}

	want("taken name", "main", "0ldPassw0rd")

	remove := func(name string) error {
		p, err := client.BeginDelete(ctx, "rg-1", name, nil)
		if err == nil {
			_, err = p.PollUntilDone(ctx, nil)
		}

		return err
	}
	update := func(name string, props *armpostgresqlflexibleservers.ServerPropertiesForUpdate) error {
		p, err := client.BeginUpdate(ctx, "rg-1", name, armpostgresqlflexibleservers.ServerForUpdate{Properties: props}, nil)
		if err == nil {
			_, err = p.PollUntilDone(ctx, nil)
		}

		return err
	}
	password := func(value string) *armpostgresqlflexibleservers.ServerPropertiesForUpdate {
		return &armpostgresqlflexibleservers.ServerPropertiesForUpdate{AdministratorLoginPassword: to.Ptr(value)}
	}

	if err := update("copy", password("Repl1caPassw0rd")); err == nil {
		t.Error("a password change on a replica was accepted")
	}

	want("password refused on the replica", "main", "0ldPassw0rd")

	if err := remove("main"); err == nil {
		t.Error("a primary with replicas was deleted")
	}

	if err := remove("copy2"); err != nil {
		t.Fatal(err)
	}

	want("replica deleted", "main", "0ldPassw0rd")

	if err := update("main", password("N3wPassw0rd")); err != nil {
		t.Fatal(err)
	}

	want("password changed", "main", "N3wPassw0rd")

	if _, err := count("main", "0ldPassw0rd"); err == nil {
		t.Error("the old password still works")
	}

	if err := cloudP.PostgresFlex.PromoteReplica(ctx, "copy"); err != nil {
		t.Fatal(err)
	}

	if err := remove("main"); err != nil {
		t.Fatal(err)
	}

	want("old source deleted", "copy", "N3wPassw0rd")

	if err := update("copy", password("L4stPassw0rd")); err != nil {
		t.Fatal(err)
	}

	want("password changed after promotion", "copy", "L4stPassw0rd")

	if err := cloudP.PostgresFlex.Purge(ctx, scope.Scope{Subscription: "sub-1", ResourceGroup: "rg-1"}); err != nil {
		t.Fatal(err)
	}

	gone, err := sql.Open("postgres", "host=127.0.0.1 port=5432 user=pgadmin password=L4stPassw0rd dbname=main sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer gone.Close()

	if err := gone.Ping(); err == nil {
		t.Error("the database is still there after the resource group was deleted")
	}
}
