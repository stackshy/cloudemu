package sql_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

func requireNotFoundCode(t *testing.T, err error, code string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound || re.ErrorCode != code {
		t.Fatalf("got %v, want 404 %s", err, code)
	}
}

func TestSDKAzureSQLPatchMissingDatabase(t *testing.T) {
	ctx := context.Background()
	servers, dbs := newSDKClients(t)

	poller, err := servers.BeginCreateOrUpdate(ctx, "rg-1", "srv-miss", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			AdministratorLogin:         to.Ptr("admin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	patch := armsql.DatabaseUpdate{Tags: map[string]*string{"env": to.Ptr("dev")}}

	_, err = dbs.BeginUpdate(ctx, "rg-1", "srv-miss", "ghost", patch, nil)
	requireNotFoundCode(t, err, "ResourceNotFound")

	_, err = dbs.Get(ctx, "rg-1", "srv-miss", "ghost", nil)
	requireNotFoundCode(t, err, "ResourceNotFound")

	_, err = dbs.BeginUpdate(ctx, "rg-1", "no-such-server", "ghost", patch, nil)
	requireNotFoundCode(t, err, "ParentResourceNotFound")

	_, err = dbs.NewListByServerPager("rg-1", "no-such-server", nil).NextPage(ctx)
	requireNotFoundCode(t, err, "ParentResourceNotFound")

	page, err := dbs.NewListByServerPager("rg-1", "srv-miss", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 ||
		page.Value[0].Name == nil || *page.Value[0].Name != "master" {
		t.Fatalf("list of a new server: %v, len=%d", err, len(page.Value))
	}
}
