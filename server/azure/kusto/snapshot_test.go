package kusto_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-kusto-go/kusto"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func serverFor(t *testing.T, p *azureprovider.Provider) *httptest.Server {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	return ts
}

// TestSDKKustoTablesSurviveProviderRestore creates a table with the real
// client and lists it from a server over a restored provider.
func TestSDKKustoTablesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))

	it, err := newDataClient(t, serverFor(t, src)).Mgmt(ctx, dataDB, kusto.NewStmt(".create table Events (id:long, name:string)"))
	collectRows(t, it, err)

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, from, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	assertTableListed(t, newDataClient(t, serverFor(t, dst)), ctx, "Events")
}
