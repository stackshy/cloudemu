package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/internal/rtest"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestAzurePostgresFlexReplicaE2E runs a server through a read replica, a taken
// name, a password change and a resource group delete, and checks after each
// step what a real Postgres client can still do.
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
			armpostgresqlflexibleservers.Server{Location: to.Ptr("eastus"), Properties: props}, nil)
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

	if err := create("rg-1", "copy", &armpostgresqlflexibleservers.ServerProperties{
		CreateMode:             to.Ptr(armpostgresqlflexibleservers.CreateMode("Replica")),
		SourceServerResourceID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/flexibleServers/main"),
	}); err != nil {
		t.Fatal(err)
	}

	want("replica", "copy", "0ldPassw0rd")

	if err := create("rg-2", "main", &armpostgresqlflexibleservers.ServerProperties{
		AdministratorLogin: to.Ptr("pgadmin"), AdministratorLoginPassword: to.Ptr("0therPassw0rd"),
	}); err == nil {
		t.Error("a taken name was accepted")
	}

	want("taken name", "main", "0ldPassw0rd")

	del, err := client.BeginDelete(ctx, "rg-1", "copy", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := del.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	want("replica deleted", "main", "0ldPassw0rd")

	upd, err := client.BeginUpdate(ctx, "rg-1", "main", armpostgresqlflexibleservers.ServerForUpdate{
		Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{AdministratorLoginPassword: to.Ptr("N3wPassw0rd")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := upd.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	want("password changed", "main", "N3wPassw0rd")

	if _, err := count("main", "0ldPassw0rd"); err == nil {
		t.Error("the old password still works")
	}

	if err := cloudP.PostgresFlex.PurgeResourceGroup(ctx, "sub-1", "rg-1"); err != nil {
		t.Fatal(err)
	}

	gone, err := sql.Open("postgres", "host=127.0.0.1 port=5432 user=pgadmin password=N3wPassw0rd dbname=main sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer gone.Close()

	if err := gone.Ping(); err == nil {
		t.Error("the database is still there after the resource group was deleted")
	}
}
