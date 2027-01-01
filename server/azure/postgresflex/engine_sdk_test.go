package postgresflex_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	pgv4 "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers/v4"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

type passwordEngine struct{ passwords []string }

//nolint:gocritic // req is passed by value to satisfy the config.DatabaseEngine interface.
func (e *passwordEngine) Provision(_ context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	e.passwords = append(e.passwords, req.Password)

	return config.ProvisionResult{Host: "127.0.0.1", Port: 5432}, nil
}

func (*passwordEngine) Deprovision(context.Context, string) error { return nil }

// A new administrator password in an update reaches the real database.
func TestSDKPasswordUpdateReachesEngine(t *testing.T) {
	ctx := context.Background()
	eng := &passwordEngine{}

	cf, err := pgv4.NewClientFactory(subID, sdkconfig.AzureCredential(), newClientOpts(t, config.WithDatabaseEngine(eng)))
	if err != nil {
		t.Fatal(err)
	}

	putServer(t, cf, "rg-1", "main")

	p, err := cf.NewServersClient().BeginUpdate(ctx, "rg-1", "main", pgv4.ServerForUpdate{
		Properties: &pgv4.ServerPropertiesForUpdate{AdministratorLoginPassword: to.Ptr("N3wPassw0rd!")},
	}, nil)
	done(t, p, err)

	if len(eng.passwords) != 2 || eng.passwords[1] != "N3wPassw0rd!" {
		t.Errorf("passwords given to the engine = %q", eng.passwords)
	}
}
